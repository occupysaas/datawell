package server

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/runner"
)

type queueSite struct {
	*site
	p              *pretendRunner
	ada, mei, noam *client
	service        *compute.Service
}

// newQueueSite has room for so many clusters.
func newQueueSite(t *testing.T, room int) queueSite {
	t.Helper()
	s, p, ada, mei, noam := newComputeSite(t)
	p.room = room
	return queueSite{s, p, ada, mei, noam, &compute.Service{DB: s.db, Runner: p, Limits: compute.Limits{IdleMinutes: 60}}}
}

func (q queueSite) set(id, what string) {
	q.t.Helper()
	if _, err := q.db.Exec(q.t.Context(), "UPDATE clusters SET "+what+" WHERE cluster_id = $1", id); err != nil {
		q.t.Fatal(err)
	}
}

func (q queueSite) tidy() {
	q.t.Helper()
	if err := q.service.Tidy(q.t.Context()); err != nil {
		q.t.Fatal(err)
	}
}

// states says how clusters are doing, such as "RUNNING PENDING".
func (q queueSite) states(ids ...string) string {
	q.t.Helper()
	var all []string
	for _, id := range ids {
		state := fmt.Sprint(q.mei.state(id))
		if q.p.runs(id) != (state == "RUNNING") {
			q.t.Errorf("%s, but the runner says %v", state, q.p.runs(id))
		}
		all = append(all, state)
	}
	return strings.Join(all, " ")
}

func (q queueSite) want(want string, ids ...string) {
	q.t.Helper()
	if got := q.states(ids...); got != want {
		q.t.Errorf("the clusters are %s, not %s", got, want)
	}
}

func (q queueSite) ended(id, want string) {
	q.t.Helper()
	got := q.mei.want(200, "GET", clusterPath+"get?cluster_id="+id, "")
	if got.at("state") != "TERMINATED" || got.at("termination_reason", "code") != want || got.at("state_message") == "" || q.p.runs(id) {
		q.t.Errorf("cluster = %v", got.body)
	}
}

func TestWhoComesFirstIsServedFirst(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 1)
	a, b, c, d := q.mei.cluster(""), q.mei.cluster(`,"node_type_id":"large"`), q.mei.cluster(""), q.mei.cluster("")
	q.want("RUNNING PENDING PENDING PENDING", a, b, c, d)
	if got := q.mei.want(200, "GET", clusterPath+"get?cluster_id="+b, "").at("state_message"); !strings.Contains(fmt.Sprint(got), "room") {
		t.Errorf("it says %v", got)
	}
	q.mei.want(400, "POST", clusterPath+"start", body(b)) // it waits already
	// Starting again while it waits doesn't cost the place, nor give a better one.
	q.mei.want(200, "POST", clusterPath+"restart", body(b))
	q.mei.want(200, "POST", clusterPath+"restart", body(d))
	q.tidy()
	q.want("RUNNING PENDING PENDING PENDING", a, b, c, d)
	q.mei.stopped(a)
	q.tidy() // from another server, and the queue is in the database
	q.want("TERMINATED RUNNING PENDING PENDING", a, b, c, d)
	q.mei.want(200, "POST", clusterPath+"start", body(a)) // behind the others now
	q.mei.stopped(c)
	q.mei.want(200, "POST", clusterPath+"permanent-delete", body(b))
	q.tidy()
	q.want("PENDING TERMINATED RUNNING", a, c, d)
	// One that has room keeps it when it starts again.
	q.mei.want(200, "POST", clusterPath+"restart", body(d))
	q.mei.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+d+`",`+version+`,"node_type_id":"medium"}`)
	q.want("PENDING RUNNING", a, d)
}

func TestAnIdleClusterStops(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 0)
	usual, short, never, busy := q.mei.cluster(""), q.mei.cluster(`,"autotermination_minutes":10`), q.mei.cluster(`,"autotermination_minutes":0`), q.mei.cluster("")
	for _, id := range []string{usual, short, never} {
		q.set(id, "used_at = now() - interval '30 minutes'")
	}
	q.tidy()
	q.want("RUNNING TERMINATED RUNNING RUNNING", usual, short, never, busy)
	q.ended(short, "INACTIVITY")
	for _, id := range []string{usual, never} {
		q.set(id, "used_at = now() - interval '61 minutes'")
	}
	q.tidy()
	q.want("TERMINATED TERMINATED RUNNING RUNNING", usual, short, never, busy)
	q.mei.want(200, "POST", clusterPath+"start", body(usual))
	q.tidy()
	q.want("RUNNING", usual)

	minutes := func(id string) any {
		return q.mei.want(200, "GET", clusterPath+"get?cluster_id="+id, "").at("autotermination_minutes")
	}
	if minutes(short) != 10.0 || minutes(never) != 0.0 {
		t.Errorf("minutes = %v, %v", minutes(short), minutes(never))
	}
	// A change of something else keeps 0, and an edit without it takes it away.
	q.mei.want(200, "POST", clusterPath+"update", `{"cluster_id":"`+never+`","update_mask":"cluster_name","cluster":{"cluster_name":"x"}}`)
	q.tidy()
	q.want("RUNNING", never)
	q.mei.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+never+`",`+version+`}`)
	q.tidy()
	q.want("TERMINATED", never)
}

func TestIdleClustersMakeRoom(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 3)
	never, longest, idle := q.mei.cluster(`,"autotermination_minutes":0`), q.mei.cluster(""), q.mei.cluster("")
	q.set(never, "used_at = now() - interval '50 minutes'")
	q.set(longest, "used_at = now() - interval '9 minutes'")
	q.set(idle, "used_at = now() - interval '8 minutes'")
	next := q.mei.cluster("")
	q.want("RUNNING RUNNING RUNNING PENDING", never, longest, idle, next)
	q.set(longest, "used_at = now() - interval '12 minutes'")
	q.set(idle, "used_at = now() - interval '11 minutes'")
	q.tidy()
	q.want("RUNNING TERMINATED RUNNING RUNNING", never, longest, idle, next)
	q.ended(longest, "INACTIVITY")
}

func TestWaitsThatEnd(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 1)
	runs, long, short := q.mei.cluster(""), q.mei.cluster(""), q.mei.cluster("")
	q.set(long, "waiting_since = now() - interval '31 minutes'")
	q.set(short, "waiting_since = now() - interval '29 minutes'")
	q.tidy()
	q.want("RUNNING TERMINATED PENDING", runs, long, short)
	q.ended(long, "CLUSTER_OPERATION_TIMEOUT")

	// Their account is turned off, or they lose their right, just before there is room.
	account := q.mei.cluster("")
	q.ada.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+account+`",`+version+`,"single_user_name":"noam@example.com"}`)
	q.set(account, "waiting_since = now() - interval '28 minutes'")
	if _, err := q.db.Exec(t.Context(), "UPDATE users SET active = false WHERE email = 'noam@example.com'"); err != nil {
		t.Fatal(err)
	}
	q.ada.want(200, "PUT", "/api/2.0/permissions/clusters/"+short, `{"access_control_list":[{"user_name":"ada@example.com","permission_level":"CAN_MANAGE"}]}`)
	q.mei.stopped(runs)
	q.p.asked = nil
	q.mei.cluster("") // which lets the others start, before Tidy looks at them
	if got := strings.Join(q.p.asked, ", "); got != "start small" {
		t.Errorf("asked for %s", got)
	}
	for _, id := range []string{account, short} {
		if state := q.ada.state(id); state != "TERMINATED" || q.p.runs(id) {
			t.Errorf("someone without a right got room: %v", state)
		}
	}
}

func TestSizesThatNeverFit(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 0)
	id := q.mei.cluster("")
	q.p.fits = []string{"small"}
	q.mei.want(400, "POST", clusterPath+"create", `{`+version+`,"node_type_id":"large"}`)
	q.mei.want(400, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"node_type_id":"large"}`)
	q.want("RUNNING", id)
	q.mei.stopped(id)
	q.mei.want(400, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"node_type_id":"large"}`)
	q.mei.want(200, "POST", clusterPath+"start", body(id))
}

func TestARunnerThatFailsWhileSomeoneWaits(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 1)
	runs, waits := q.mei.cluster(""), q.mei.cluster("")
	q.mei.stopped(runs)
	q.p.set(errors.New("away"))
	q.tidy()
	if state := q.mei.state(waits); state != "PENDING" {
		t.Errorf("one that waits is %v while the runner is away", state)
	}
	q.p.set(nil)
	q.tidy()
	q.want("TERMINATED RUNNING", runs, waits)
}

func TestTwoServersNeverStartMoreThanFit(t *testing.T) {
	t.Parallel()
	q := newQueueSite(t, 2)
	other := &compute.Service{DB: q.db, Runner: q.p, Limits: q.service.Limits}
	var ids []string
	for range 6 {
		ids = append(ids, q.mei.cluster(""))
	}
	q.p.asked = nil
	for at := 0; at < 6; at += 2 {
		var all sync.WaitGroup
		for _, s := range []*compute.Service{q.service, other, q.service, other} {
			all.Go(func() {
				if err := s.Tidy(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		for i, id := range ids {
			if q.p.runs(id) != (i == at || i == at+1) {
				t.Errorf("in round %d, cluster %d runs: %v", at, i, q.p.runs(id))
			}
		}
		q.mei.stopped(ids[at])
		q.mei.stopped(ids[at+1])
	}
	if got := strings.Count(strings.Join(q.p.asked, " "), "start"); got != 4 {
		t.Errorf("%d were started, not 4", got)
	}
}

var _ compute.Runner = runner.Client{}

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/runner"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

// pretendRunner remembers what runs, and what it was asked for.
type pretendRunner struct {
	hanging chan struct{}

	mu    sync.Mutex
	env   map[string]runner.Environment
	asked []string
	err   error
	fails error         // only for starting
	slow  time.Duration // to make changes overlap
	room  int           // how many fit, or 0 for any number
	fits  []string      // sizes, or nil for all
}

func (p *pretendRunner) Sizes(context.Context) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fits != nil {
		return p.fits, p.err
	}
	return []string{"small", "medium", "large"}, p.err
}

func (p *pretendRunner) List(context.Context) (all []runner.Environment, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.env {
		all = append(all, e)
	}
	return all, p.err
}

func (p *pretendRunner) Start(_ context.Context, id, size string) (runner.Environment, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	time.Sleep(p.slow)
	if p.err != nil {
		return runner.Environment{}, p.err
	}
	if e, ok := p.env[id]; ok {
		return e, nil // as the real one does
	}
	if p.fails != nil {
		return runner.Environment{}, p.fails
	}
	if p.room > 0 && len(p.env) >= p.room {
		return runner.Environment{}, runner.ErrFull
	}
	p.asked = append(p.asked, "start "+size)
	p.env[id] = runner.Environment{ID: id, Size: size, State: "running"}
	return p.env[id], nil
}

func (p *pretendRunner) Stop(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.asked = append(p.asked, "stop")
	if _, ok := p.env[id]; !ok {
		return runner.ErrMissing
	}
	delete(p.env, id)
	return nil
}

func (p *pretendRunner) set(err error) { p.mu.Lock(); p.err = err; p.mu.Unlock() }

func (p *pretendRunner) runs(id string) bool { return p.of(id) != "" }

// of lists the environments of a cluster.
func (p *pretendRunner) of(id string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var found []string
	for name := range p.env {
		if strings.HasPrefix(name, id) {
			found = append(found, strings.TrimPrefix(name, id+"-"))
		}
	}
	slices.Sort(found)
	return strings.Join(found, ", ")
}

const (
	clusterPath = "/api/2.1/clusters/"
	version     = `"spark_version":"4.3.x-scala2.13"`
)

func newComputeSite(t *testing.T) (s *site, p *pretendRunner, ada, mei, noam *client) {
	t.Helper()
	db := storetest.New(t)
	p = &pretendRunner{env: map[string]runner.Environment{}}
	handler, err := New(Config{App: fstest.MapFS{}, DB: db, Runner: p})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s = &site{t: t, url: srv.URL, db: db}
	s.ada = s.addUser("ada@example.com", "Ada Bello", true)
	s.mei = s.addUser("mei@example.com", "Mei Tanaka", false)
	s.addUser("noam@example.com", "Noam Levy", false)
	ada, mei, noam = s.signIn("ada@example.com"), s.signIn("mei@example.com"), s.signIn("noam@example.com")
	ada.want(200, "PATCH", scimPath+"Users/"+s.mei, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"add","path":"entitlements","value":[{"value":"allow-cluster-create"}]}]}`)
	return s, p, ada, mei, noam
}

func (c *client) cluster(extra string) string {
	c.site.t.Helper()
	made := c.want(200, "POST", clusterPath+"create", `{`+version+extra+`}`)
	strict[compatible.ComputeCreateClusterResponse](made)
	return made.at("cluster_id").(string)
}

func (c *client) state(id string) any {
	c.site.t.Helper()
	got := c.want(200, "GET", clusterPath+"get?cluster_id="+id, "")
	strict[compatible.ComputeClusterDetails](got)
	return got.at("state")
}

func (c *client) stopped(id string) string {
	c.site.t.Helper()
	c.want(200, "POST", clusterPath+"delete", body(id))
	return id
}

func body(id string) string { return fmt.Sprintf(`{"cluster_id":%q}`, id) }

func TestAClusterFromStartToEnd(t *testing.T) {
	t.Parallel()
	_, p, _, mei, _ := newComputeSite(t)
	id := mei.cluster(`,"cluster_name":"Sales","node_type_id":"medium","num_workers":0,"is_single_node":true,"custom_tags":{"team":"sales"},"spark_conf":{"spark.master":"local[*]"}`)
	got := mei.want(200, "GET", clusterPath+"get?cluster_id="+id, "")
	strict[compatible.ComputeClusterDetails](got)
	if got.at("cluster_name") != "Sales" || got.at("single_user_name") != "mei@example.com" || got.at("state") != "RUNNING" || got.at("custom_tags", "team") != "sales" {
		t.Errorf("cluster = %v", got.body)
	}
	mei.want(400, "POST", clusterPath+"start", body(id))
	mei.want(200, "POST", clusterPath+"restart", body(id))
	mei.want(200, "POST", clusterPath+"delete", body(id))
	mei.want(200, "POST", clusterPath+"delete", body(id)) // again is fine
	if state := mei.state(id); state != "TERMINATED" || p.runs(id) {
		t.Errorf("state = %v, runs %v", state, p.runs(id))
	}
	mei.want(400, "POST", clusterPath+"restart", body(id))
	mei.want(200, "POST", clusterPath+"start", body(id))
	mei.want(200, "POST", clusterPath+"update", `{"cluster_id":"`+id+`","update_mask":"cluster_name","cluster":{"cluster_name":"Sales 2","node_type_id":"large"}}`)
	if want := "start medium, stop, start medium, stop, start medium"; strings.Join(p.asked, ", ") != want {
		t.Errorf("a new name asked the runner for %v", p.asked)
	}
	mei.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"node_type_id":"large"}`)
	if got := mei.want(200, "GET", clusterPath+"get?cluster_id="+id, ""); got.at("node_type_id") != "large" || got.at("cluster_name") != "Sales 2" || got.at("state") != "RUNNING" {
		t.Errorf("after the edit = %v", got.body)
	}
	if last := p.asked[len(p.asked)-1]; last != "start large" {
		t.Errorf("a new size asked for %s", last)
	}
	events := mei.want(200, "POST", clusterPath+"events", `{"cluster_id":"`+id+`","order":"ASC","limit":4}`)
	strict[compatible.ComputeGetEventsResponse](events)
	if got := events.texts(events.at("events"), "type"); got != "CREATING, RESTARTING, TERMINATING, STARTING" || events.at("total_count") != 6.0 || events.at("next_page", "offset") != 4.0 {
		t.Errorf("events = %v", events.body)
	}
	mei.want(200, "POST", clusterPath+"permanent-delete", body(id))
	mei.want(404, "GET", clusterPath+"get?cluster_id="+id, "")
	if p.runs(id) {
		t.Error("a deleted cluster still runs")
	}
}

func TestWhoMayUseACluster(t *testing.T) {
	t.Parallel()
	_, p, ada, mei, noam := newComputeSite(t)
	noam.want(403, "POST", clusterPath+"create", `{`+version+`}`)
	mei.want(403, "POST", clusterPath+"create", `{`+version+`,"single_user_name":"ada@example.com"}`)
	mei.want(403, "POST", clusterPath+"create", `{`+version+`,"single_user_name":"nobody@example.com"}`)
	if len(p.asked) != 0 {
		t.Errorf("a refused request reached the runner: %v", p.asked)
	}
	id := mei.cluster("")
	seen := func(c *client) int {
		return len(c.want(200, "GET", clusterPath+"list", "").at("clusters").([]any))
	}
	if seen(noam) != 0 || seen(mei) != 1 || seen(ada) != 1 {
		t.Error("the list shows the wrong clusters")
	}
	try := func(want map[string]int) {
		t.Helper()
		noam.want(want["get"], "GET", clusterPath+"get?cluster_id="+id, "")
		noam.want(want["get"], "POST", clusterPath+"events", body(id))
		noam.want(want["restart"], "POST", clusterPath+"restart", body(id))
		noam.want(want["edit"], "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`}`)
		noam.want(want["edit"], "POST", clusterPath+"update", `{"cluster_id":"`+id+`","update_mask":"cluster_name","cluster":{"cluster_name":"x"}}`)
	}
	share := func(level string) {
		t.Helper()
		mei.want(200, "PUT", "/api/2.0/permissions/clusters/"+id, `{"access_control_list":[{"user_name":"mei@example.com","permission_level":"CAN_MANAGE"},{"user_name":"noam@example.com","permission_level":"`+level+`"}]}`)
	}
	try(map[string]int{"get": 404, "restart": 404, "edit": 404})
	noam.want(404, "POST", clusterPath+"delete", body(id))
	noam.want(404, "POST", clusterPath+"permanent-delete", body(id))
	share("CAN_ATTACH_TO")
	try(map[string]int{"get": 200, "restart": 403, "edit": 403})
	share("CAN_RESTART")
	try(map[string]int{"get": 200, "restart": 200, "edit": 403})
	noam.want(403, "POST", clusterPath+"permanent-delete", body(id))
	share("CAN_MANAGE")
	try(map[string]int{"get": 200, "restart": 200, "edit": 200})
	noam.want(200, "POST", clusterPath+"start", body(mei.stopped(id)))
	// Whoever manages it can't give it to someone else, but can take it over.
	noam.want(403, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"single_user_name":"ada@example.com"}`)
	if got := noam.want(200, "GET", clusterPath+"get?cluster_id="+id, "").at("single_user_name"); got != "mei@example.com" {
		t.Errorf("it now belongs to %v", got)
	}
	before := p.of(id)
	noam.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"single_user_name":"noam@example.com"}`)
	if p.of(id) == before {
		t.Error("Noam got the environment that Mei's code ran in")
	}
}

func TestAnotherPersonGetsANewEnvironment(t *testing.T) {
	t.Parallel()
	_, p, ada, mei, noam := newComputeSite(t)
	id := mei.cluster("")
	p.asked = nil
	ada.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"single_user_name":"noam@example.com"}`)
	if got := strings.Join(p.asked, ", "); got != "stop, start small" {
		t.Errorf("asked for %s", got)
	}
	noam.want(200, "POST", clusterPath+"restart", body(id)) // it is theirs now
	// A stop that didn't get through leaves an environment in which Noam's code ran.
	p.set(errors.New("away"))
	noam.want(503, "POST", clusterPath+"delete", body(id))
	p.set(nil)
	ada.want(200, "POST", clusterPath+"edit", `{"cluster_id":"`+id+`",`+version+`,"single_user_name":"mei@example.com"}`)
	p.asked = nil
	mei.want(200, "POST", clusterPath+"start", body(id))
	if got := strings.Join(p.asked, ", "); got != "stop, start small" {
		t.Errorf("after a failed stop, asked for %s", got)
	}
}

// The server ended after it had noted the new person, and before it asked the runner.
func TestACrashWhileAnotherPersonTakesOver(t *testing.T) {
	t.Parallel()
	s, p, _, mei, noam := newComputeSite(t)
	id := mei.cluster("")
	if _, err := s.db.Exec(t.Context(), `WITH new AS (SELECT user_id FROM users WHERE email = 'noam@example.com'),
		granted AS (INSERT INTO object_grants (kind, id, level, user_id) SELECT 'clusters', $1, 'CAN_MANAGE', user_id FROM new)
		UPDATE clusters SET run = run + 1, person = (SELECT user_id FROM new), started_at = now() WHERE cluster_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if state := noam.state(id); state != "PENDING" {
		t.Errorf("with Mei's environment, Noam's cluster is %v", state)
	}
	if err := (&compute.Service{DB: s.db, Runner: p}).Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := p.of(id); left != "" {
		t.Errorf("Mei's environment is left: %s", left)
	}
}

func TestLosingARightWhileAChangeWaits(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	id := mei.cluster("")
	tx, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	// What the permissions API does.
	for _, sql := range []string{"SELECT FROM objects WHERE id = $1 FOR UPDATE", "DELETE FROM object_grants WHERE id = $1"} {
		if _, err := tx.Exec(t.Context(), sql, id); err != nil {
			t.Fatal(err)
		}
	}
	answered := make(chan int, 1)
	go func() {
		status := 0
		if r, err := http.NewRequest("POST", s.url+clusterPath+"delete", strings.NewReader(body(id))); err == nil {
			if reply, err := mei.http.Do(r); err == nil {
				status = reply.StatusCode
				_ = reply.Body.Close()
			}
		}
		answered <- status
	}()
	for waits := false; !waits && len(answered) == 0; time.Sleep(time.Millisecond) {
		if err := s.db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := <-answered; status != 404 || !p.runs(id) {
		t.Errorf("it gave %d, still runs: %v", status, p.runs(id))
	}
}

func TestWhatDataWellCantDoIsRefused(t *testing.T) {
	t.Parallel()
	_, p, _, mei, _ := newComputeSite(t)
	for _, extra := range []string{
		`"num_workers":2`, `"autoscale":{"min_workers":1,"max_workers":3}`, `"autotermination_minutes":9`, `"autotermination_minutes":43201`, `"autotermination_minutes":"30"`, `"autotermination_minutes":-1`, `"node_type_id":"i3.xlarge"`,
		`"driver_node_type_id":"large","node_type_id":"small"`, `"docker_image":{"url":"example.com/x"}`, `"init_scripts":[{"workspace":{"destination":"/x"}}]`,
		`"spark_env_vars":{"A":"b"}`, `"spark_env_vars":{"A":"{{secrets/s/k}}"}`, `"spark_conf":{"spark.a":"{{secrets/s/k}}"}`, `"spark_conf":{"spark.driver.extraJavaOptions":"-Dx"}`, `"spark_conf":{"spark.master":"spark://other:7077"}`,
		`"data_security_mode":"USER_ISOLATION"`, `"ssh_public_keys":["ssh-ed25519 AAAA"]`, `"cluster_name":7`, `"made_up":true`, `"single_user_name":["mei@example.com"]`,
	} {
		mei.want(400, "POST", clusterPath+"create", `{`+version+`,`+extra+`}`)
	}
	mei.want(400, "POST", clusterPath+"create", `{"spark_version":"15.4.x-scala2.12"}`)
	mei.want(400, "POST", clusterPath+"create", `{}`)
	if len(p.asked) != 0 {
		t.Errorf("the runner was asked for %v", p.asked)
	}
	for _, path := range []string{"list-node-types", "spark-versions"} {
		mei.want(200, "GET", clusterPath+path, "")
	}
	strict[compatible.ComputeListNodeTypesResponse](mei.want(200, "GET", clusterPath+"list-node-types", ""))
}

func TestWhenTheRunnerFails(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	p.fails = errors.New("secret detail")
	if got := fmt.Sprint(mei.want(503, "POST", clusterPath+"create", `{`+version+`}`).body); strings.Contains(got, "secret") {
		t.Errorf("it says %s", got)
	}
	if got := mei.want(200, "GET", clusterPath+"list", "").at("clusters").([]any); len(got) != 0 {
		t.Errorf("clusters that never started are listed: %v", got)
	}
	p.fails = nil
	id := mei.cluster("")
	p.fails = errors.New("secret detail")
	mei.want(503, "POST", clusterPath+"restart", body(id))
	if state := mei.state(id); state != "TERMINATED" || p.runs(id) {
		t.Errorf("one that couldn't start again is %v", state)
	}
	p.fails = nil
	mei.want(200, "POST", clusterPath+"start", body(id))
	p.set(errors.New("away"))
	if state := mei.state(id); state != "UNKNOWN" {
		t.Errorf("state = %v", state)
	}
	mei.want(503, "POST", clusterPath+"delete", body(id))
	p.set(nil)
	if !p.runs(id) {
		t.Fatal("it should still run")
	}
	if err := (&compute.Service{DB: s.db, Runner: p}).Tidy(t.Context()); err != nil || p.runs(id) {
		t.Errorf("it wasn't stopped later: %v", err)
	}
}

func TestACodeOfSomeoneWhoLeftStops(t *testing.T) {
	t.Parallel()
	s, p, ada, mei, noam := newComputeSite(t)
	gone, stays := mei.cluster(""), ada.cluster("")
	_ = noam
	p.env["unknown"] = runner.Environment{ID: "unknown", State: "running"}
	ada.want(200, "PATCH", scimPath+"Users/"+s.mei, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}`)
	if err := (&compute.Service{DB: s.db, Runner: p}).Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p.runs(gone) || p.runs("unknown") || !p.runs(stays) {
		t.Errorf("still running: %v", p.env)
	}
	if state := ada.state(gone); state != "TERMINATED" {
		t.Errorf("state = %v", state)
	}
	ada.want(400, "POST", clusterPath+"start", body(gone))
}

func TestListingClusters(t *testing.T) {
	t.Parallel()
	_, _, ada, mei, _ := newComputeSite(t)
	for _, name := range []string{"b", "a", "c"} {
		mei.cluster(`,"cluster_name":"` + name + `"`)
	}
	names := func(query string) string {
		t.Helper()
		got := ada.want(200, "GET", clusterPath+"list?"+query, "")
		strict[compatible.ComputeListClustersResponse](got)
		return got.texts(got.at("clusters"), "cluster_name")
	}
	for query, want := range map[string]string{
		"": "c, a, b", "sort_by.field=CLUSTER_NAME": "a, b, c", "sort_by.field=CLUSTER_NAME&sort_by.direction=DESC": "c, b, a",
		"page_size=2": "c, a", "page_size=2&page_token=2": "b", "page_token=99": "",
		"filter_by.cluster_states=TERMINATED": "", "filter_by.cluster_states=TERMINATED&filter_by.cluster_states=RUNNING": "c, a, b",
		"filter_by.cluster_sources=JOB": "", "filter_by.is_pinned=true": "",
	} {
		if got := names(query); got != want {
			t.Errorf("%q lists %q, not %q", query, got, want)
		}
	}
	for _, query := range []string{"page_token=x", "page_size=-1", "sort_by.field=made_up"} {
		ada.want(400, "GET", clusterPath+"list?"+query, "")
	}
}

func TestWithoutARunner(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	ada := s.signIn("ada@example.com")
	ada.want(400, "POST", clusterPath+"create", `{`+version+`}`)
	ada.want(200, "GET", clusterPath+"list", "")
}

func TestManyChangesAtOnce(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	p.slow = 2 * time.Millisecond
	service := &compute.Service{DB: s.db, Runner: p}
	ids := []string{mei.cluster(""), mei.cluster("")}
	var all sync.WaitGroup
	for n := range 24 {
		id := ids[n%2]
		do := []string{"start", "delete", "restart"}[n%3]
		all.Go(func() {
			r, err := http.NewRequest("POST", s.url+clusterPath+do, strings.NewReader(body(id)))
			if err != nil {
				t.Error(err)
				return
			}
			reply, err := mei.http.Do(r)
			if err != nil {
				t.Error(err)
				return
			}
			_ = reply.Body.Close()
			if reply.StatusCode != 200 && reply.StatusCode != 400 { // 400: it runs already, or doesn't
				t.Errorf("%s gave %d", do, reply.StatusCode)
			}
		})
		all.Go(func() {
			if err := service.Tidy(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	for _, id := range ids {
		var wanted bool
		if err := s.db.QueryRow(t.Context(), "SELECT wanted FROM clusters WHERE cluster_id = $1", id).Scan(&wanted); err != nil {
			t.Fatal(err)
		}
		if wanted != p.runs(id) {
			t.Errorf("the database says %v, the runner %v", wanted, p.runs(id))
		}
	}
}

func TestClustersThatEndedByThemselves(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	service := &compute.Service{DB: s.db, Runner: p}
	stopped, never, fresh := mei.cluster(""), mei.cluster(""), mei.cluster("")
	p.env[stopped+"-1"] = runner.Environment{ID: stopped + "-1", Size: "small", State: "stopped"}
	delete(p.env, never+"-1")
	delete(p.env, fresh+"-1") // still being made
	if _, err := s.db.Exec(t.Context(), "UPDATE clusters SET started_at = now() - interval '1 hour' WHERE cluster_id = $1", never); err != nil {
		t.Fatal(err)
	}
	if err := service.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{stopped, never} {
		got := mei.want(200, "GET", clusterPath+"get?cluster_id="+id, "")
		strict[compatible.ComputeClusterDetails](got)
		if got.at("state") != "TERMINATED" || got.at("termination_reason", "code") != "DRIVER_UNREACHABLE" || got.at("terminated_time") == nil {
			t.Errorf("cluster = %v", got.body)
		}
	}
	if state := mei.state(fresh); state != "PENDING" {
		t.Errorf("one that is being made is %v", state)
	}
	if p.runs(stopped) {
		t.Error("an ended environment still takes a place")
	}
	mei.want(200, "POST", clusterPath+"start", body(never))
	if state := mei.state(never); state != "RUNNING" {
		t.Errorf("after starting it again: %v", state)
	}
}

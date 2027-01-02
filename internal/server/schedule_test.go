package server

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/jobs"
	"github.com/occupysaas/datawell/internal/notebooks"
)

const nightly = `"schedule":{"quartz_cron_expression":"0 0 2 * * ?","timezone_id":"Europe/Berlin"}`

func (s *site) due() {
	s.t.Helper()
	if err := jobs.Due(s.t.Context(), s.db); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) runs(job string) string {
	return s.one("SELECT count(*)::text FROM job_runs WHERE job_id=$1", job)
}

// Who may see, change and pause it, and what else changes it.
func TestScheduleRights(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	job := mei.job(`{` + nightly + `,` + steps(path) + `}`)
	url := "/datawell/1/jobs/" + job + "/schedule"
	change := func(settings string) string { return `{"job_id":` + job + `,"new_settings":` + settings + `}` }
	pause := change(strings.Replace(`{`+nightly+`}`, `"timezone_id"`, `"pause_status":"PAUSED","timezone_id"`, 1))
	resume := change(`{` + nightly + `}`)
	at := func() string { return s.one("SELECT coalesce(next_at::text,'never') FROM jobs WHERE job_id=$1", job) }

	got := mei.want(200, "GET", url, "")
	strict[api.JobTimes](got)
	times := got.at("next").([]any)
	equal(t, "times", len(times), 5)
	for _, v := range times {
		when, err := time.Parse(time.RFC3339, v.(string))
		if err != nil || when.Format("15:04:05") != "02:00:00" && when.Format("15:04:05") != "03:00:00" {
			t.Errorf("starts at %v, %v", v, err)
		}
	}
	equal(t, "pause_status", mei.setting(job).at("settings", "schedule", "pause_status"), "UNPAUSED")

	for _, c := range []struct {
		level      string
		look, save int
	}{{"", 404, 404}, {"CAN_VIEW", 200, 403}, {"CAN_MANAGE_RUN", 200, 403}, {"CAN_MANAGE", 200, 200}} {
		if c.level != "" {
			mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, fmt.Sprintf(`{"access_control_list":[{"user_name":"noam@example.com","permission_level":%q}]}`, c.level))
		}
		noam.want(c.look, "GET", url, "")
		noam.want(c.save, "POST", jobPath+"update", pause)
		equal(t, c.level+" paused it", at() == "never", c.save == 200)
	}
	noam.want(403, "POST", jobPath+"update", change(`{"timeout_seconds":7}`)) // what it does is still not for others
	equal(t, "paused", mei.want(200, "GET", url, "").at("paused"), true)
	equal(t, "times while paused", len(mei.want(200, "GET", url, "").at("next").([]any)), 0)
	ada.want(200, "POST", jobPath+"update", resume)
	if at() == "never" {
		t.Error("it didn't go on")
	}
	mei.want(404, "GET", "/datawell/1/jobs/999999/schedule", "")
	mei.want(404, "GET", "/datawell/1/jobs/x/schedule", "")

	// A service account's job, for which the manager doesn't decide either
	robot := fmt.Sprint(ada.want(201, "POST", scimPath+"ServicePrincipals", `{"displayName":"Night load"}`).at("applicationId"))
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE application_id::text = $1", robot)
	mei.want(200, "PATCH", "/api/2.0/permissions/notebooks/"+s.one("SELECT object_id::text FROM job_sources WHERE job_id=$1", job), `{"access_control_list":[{"service_principal_name":"`+robot+`","permission_level":"CAN_RUN"}]}`)
	ada.want(200, "POST", jobPath+"reset", change(`{"run_as":{"service_principal_name":"`+robot+`"},`+nightly+`,`+steps(path)+`}`))
	noam.want(200, "POST", jobPath+"update", pause)
	noam.want(200, "POST", jobPath+"update", resume)
	noam.want(403, "POST", jobPath+"update", change(`{"timeout_seconds":7}`))

	// Other changes don't move it, and taking the job over keeps it.
	s.exec("UPDATE jobs SET next_at='2100-01-01' WHERE job_id=$1", job)
	kept := at()
	ada.want(200, "POST", jobPath+"update", change(`{"name":"other","timeout_seconds":9}`))
	mei.want(200, "POST", jobPath+"reset", change(`{"run_as":{"user_name":"mei@example.com"},`+nightly+`,`+steps(path)+`}`))
	equal(t, "next time after other changes", at(), kept)
	mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"fields_to_remove":["schedule"]}`)
	equal(t, "without a schedule", at(), "never")

	mei.want(400, "POST", jobPath+"create", `{"schedule":{"quartz_cron_expression":"0 0 2 * * ? 2020","timezone_id":"UTC"},`+steps(path)+`}`)
	mei.want(400, "POST", jobPath+"create", `{"schedule":{"quartz_cron_expression":"0 0 2 30 2 ?","timezone_id":"UTC","pause_status":"PAUSED"},`+steps(path)+`}`)
	mei.want(400, "POST", jobPath+"runs/submit", `{`+nightly+`,`+steps(path)+`}`)
}

func TestDue(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	const often = `"trigger":{"periodic":{"interval":7,"unit":"HOURS"}}`
	off := func(job, ago string) { s.exec("UPDATE jobs SET next_at=now()-$2::interval WHERE job_id=$1", job, ago) }

	for _, settings := range []string{nightly, often} {
		for _, ago := range []string{"1 minute", "1 day", "1 month"} { // that the server was off
			job := mei.job(`{` + settings + `,` + steps(path) + `}`)
			s.due()
			equal(t, "runs too early", s.runs(job), "0")
			off(job, ago)
			// The answer has the run that is missing once, and then later ones.
			asked := s.one("SELECT now()::text")
			next := mei.want(200, "GET", "/datawell/1/jobs/"+job+"/schedule", "").at("next").([]any)
			equal(t, "times", len(next), 5)
			for i, v := range next {
				equal(t, fmt.Sprintf("time %d is later", i), s.one("SELECT ($1::timestamptz>$2::timestamptz)::text", v.(string), asked), strconv.FormatBool(i > 0))
			}
			was := s.one("SELECT next_at::text FROM jobs WHERE job_id=$1", job)
			s.due()
			s.due()
			equal(t, "runs after "+ago, s.runs(job), "1")
			equal(t, "due", s.one("SELECT due_at::text FROM job_runs WHERE job_id=$1", job), was)
			equal(t, "next is later", s.one("SELECT (next_at>now() AND next_at<=now()+interval '25 hours')::text FROM jobs WHERE job_id=$1", job), "true")
			run := mei.want(200, "GET", "/api/2.1/jobs/runs/list?job_id="+job, "").at("runs", 0).(map[string]any)
			equal(t, "trigger", run["trigger"], "PERIODIC")
			equal(t, "has a schedule", run["schedule"] != nil, settings == nightly)
			if settings == often {
				equal(t, "keeps its rhythm", s.one("SELECT (extract(epoch FROM next_at-$2::timestamptz)::bigint % (7*3600))::text FROM jobs WHERE job_id=$1", job, was), "0")
				equal(t, "next_run_time", number(mei.setting(job).at("trigger_details", 0, "state", "periodic", "next_run_time")),
					s.one("SELECT floor(extract(epoch FROM next_at)*1000)::bigint::text FROM jobs WHERE job_id=$1", job))
			}
			// What would have run during a pause isn't made up for.
			off(job, ago)
			value := strings.Replace(settings, `{`, `{"pause_status":"PAUSED",`, 1)
			mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{`+value+`}}`)
			s.due()
			mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{`+settings+`}}`)
			s.due()
			equal(t, "runs after a pause", s.runs(job), "1")
			by := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
			equal(t, "trigger by hand", mei.want(200, "GET", jobPath+"runs/get?run_id="+by, "").at("trigger"), "ONE_TIME")
		}
	}
}

func TestDueAtOnce(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	var ids []string
	for range 6 {
		ids = append(ids, mei.job(`{`+nightly+`,`+steps(path)+`}`))
	}
	s.exec("UPDATE jobs SET next_at=now()-interval '1 hour'")
	var wg sync.WaitGroup
	for range 4 { // servers
		wg.Go(func() {
			if err := jobs.Due(t.Context(), s.db); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, id := range ids {
		equal(t, "runs", s.runs(id), "1")
	}

	// Nothing is lost if making a run fails, and the other jobs start.
	s.exec("UPDATE jobs SET next_at=now()-interval '1 hour'")
	s.exec(`CREATE FUNCTION fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'on purpose'; END $$`)
	s.exec(`CREATE TRIGGER fail BEFORE INSERT ON job_runs FOR EACH ROW WHEN (NEW.job_id=` + ids[0] + `) EXECUTE FUNCTION fail()`)
	// A schedule that doesn't work any more starts a last time, and says so.
	s.exec(`UPDATE jobs SET settings=replace(settings::text,'Europe/Berlin','Europe/Atlantis')::json WHERE job_id=$1`, ids[1])
	s.due()
	equal(t, "runs of the one that fails", s.runs(ids[0]), "1")
	for _, id := range ids[1:] {
		equal(t, "runs of the others", s.runs(id), "2")
	}
	if got := fmt.Sprint(mei.want(200, "GET", "/datawell/1/jobs/"+ids[1]+"/schedule", "").at("problem")); !strings.Contains(got, "Europe/Atlantis") {
		t.Errorf("the problem is %q", got)
	}
	s.exec("DROP TRIGGER fail ON job_runs")
	s.due()
	equal(t, "runs once it works", s.runs(ids[0]), "2")
}

// Jobs that hang or can't start don't keep others from their turn.
func TestDueBesideOthers(t *testing.T) {
	t.Parallel()
	s, _, _, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	noam.notebook("/Users/noam@example.com/load")
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE email='noam@example.com'")
	stuck, job := noam.job(`{`+nightly+`,`+steps("/Users/noam@example.com/load")+`}`), mei.job(`{`+nightly+`,`+steps(path)+`}`)
	// These have no place among the objects, so they never start.
	s.exec("INSERT INTO jobs(name,settings,run_as,creator,next_at) SELECT 'broken',settings,run_as,creator,now()-interval '1 day' FROM jobs, generate_series(1,150) WHERE job_id=$1", job)
	s.exec("UPDATE jobs SET next_at=now()-interval '2 days' WHERE job_id=$1", stuck)
	s.exec("UPDATE jobs SET next_at=now()-interval '1 hour' WHERE job_id=$1", job)
	hold, err := s.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Rollback(t.Context())
	if _, err := hold.Exec(t.Context(), "SELECT FROM users WHERE email='noam@example.com' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- jobs.Due(t.Context(), s.db) }()
	for s.runs(job) != "1" { // until the limit for all tests, if it never starts
		time.Sleep(10 * time.Millisecond)
	}
	equal(t, "runs of the one that hangs", s.runs(stuck), "0")
	if err := hold.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.due()
	equal(t, "runs of the one that hung", s.runs(stuck), "1")
}

func TestSlowerThanItsSchedule(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	for queue, want := range map[string]string{"false": "QUEUED,SKIPPED,SKIPPED,SKIPPED", "true": "QUEUED,WAITING,SKIPPED,WAITING"} {
		job := mei.job(`{"queue":{"enabled":` + queue + `},"email_notifications":{"on_failure":["mei@example.com"]},` + nightly + `,` + steps(path) + `}`)
		for range 3 {
			s.exec("UPDATE jobs SET next_at=now() WHERE job_id=$1", job)
			s.due()
		}
		mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`) // by hand as before
		equal(t, "phases", s.one("SELECT string_agg(phase,',' ORDER BY id) FROM job_runs WHERE job_id=$1", job), want)
		equal(t, "messages", s.one("SELECT count(*)::text FROM notifications WHERE job_id=$1", job), strconv.Itoa(strings.Count(want, "SKIPPED")))
	}

	// An account that was turned off
	job := mei.job(`{"email_notifications":{"on_failure":["ada@example.com"]},` + nightly + `,` + steps(path) + `}`)
	s.exec("UPDATE users SET active=false WHERE email='mei@example.com'")
	s.exec("UPDATE jobs SET next_at=now() WHERE job_id=$1", job)
	s.due()
	run, _ := strconv.ParseInt(s.one("SELECT id::text FROM job_runs WHERE job_id=$1", job), 10, 64)
	if err := jobs.Hold(t.Context(), &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}, run); err != nil {
		t.Fatal(err)
	}
	equal(t, "result", s.one("SELECT result FROM job_runs WHERE id=$1", run), "FAILED")
	equal(t, "messages", s.one("SELECT count(*)::text FROM notifications WHERE run_id=$1", run), "1")
}

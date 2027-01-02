package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/jobs"
	"github.com/occupysaas/datawell/internal/notebooks"
)

const ownJobs = "/datawell/1/jobs"

func TestJobPageRights(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	job := mei.job(`{"name":"Nightly","parameters":[{"name":"day","default":"today"}],` + nightly + `,` + steps(path) + `}`)
	run := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`,"job_parameters":{"day":"monday"}}`).at("run_id"))
	step := s.one("INSERT INTO job_steps(run_id,key,object_id,version,language,content,phase,result,message,started,ended) VALUES ($1,'first','x',1,'PYTHON','','TERMINATED','FAILED','no such table',now(),now()) RETURNING id::text", run)
	s.exec(`INSERT INTO job_results(step,cell,data) SELECT $1,n,json_build_array(json_build_object('kind','text','text',repeat('x',CASE WHEN n IN (1,2) THEN 3000000 ELSE 1 END))) FROM generate_series(0,4) n`, step)
	s.exec("UPDATE job_runs SET ended=now(),phase='TERMINATED',result='FAILED',message='first failed' WHERE id=$1", run)
	outputs := ownJobs + "/runs/" + run + "/steps/" + step + "/outputs"
	page := func(c *client) reply {
		got := c.want(200, "GET", ownJobs+"/"+job, "")
		strict[api.JobDetails](got)
		return got
	}
	look := func(c *client, level string, decides bool, save int) {
		t.Helper()
		read := 200
		if level == "" {
			read = 404
		}
		for _, url := range []string{"/" + job, "/" + job + "/runs", "/runs/" + run + "/details"} {
			c.want(read, "GET", ownJobs+url, "")
		}
		c.want(read, "GET", outputs, "")
		list := c.want(200, "GET", ownJobs, "")
		strict[api.JobList](list)
		equal(t, level+" jobs", number(list.at("total")) == "1", read == 200)
		state := "unknown"
		if read == 200 {
			got := page(c)
			state = got.at("state").(string)
			equal(t, "level", got.at("level"), level)
			equal(t, level+" decides", got.at("decides"), decides)
			equal(t, "level in the list", list.at("jobs", 0, "level"), level)
		}
		c.want(save, "PUT", ownJobs+"/"+job, `{"state":"`+state+`","set":{"description":"by `+level+`"}}`)
	}
	look(noam, "", false, 404)
	for _, c := range []struct {
		level string
		save  int
	}{{"CAN_VIEW", 403}, {"CAN_MANAGE_RUN", 403}, {"CAN_MANAGE", 200}} {
		mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, fmt.Sprintf(`{"access_control_list":[{"user_name":"noam@example.com","permission_level":%q}]}`, c.level))
		look(noam, c.level, false, c.save)
	}
	look(ada, "IS_OWNER", false, 200) // as administrators have it everywhere
	look(mei, "IS_OWNER", true, 200)

	runs := mei.want(200, "GET", ownJobs+"/"+job+"/runs", "")
	strict[api.JobRunList](runs)
	equal(t, "what failed", runs.at("runs", 0, "failed"), "first")
	details := mei.want(200, "GET", ownJobs+"/runs/"+run+"/details", "")
	strict[api.JobRunDetails](details)
	equal(t, "parameter", details.at("parameters", 0, "value"), "monday")
	equal(t, "why", details.at("steps", 0, "tries", 0, "message"), "no such table")
	// 4 MiB at most, but at least one cell, and every cell once
	var cells []string
	for after := ""; ; {
		got := mei.want(200, "GET", outputs+after, "")
		strict[api.StepOutputs](got)
		for _, c := range got.at("cells").([]any) {
			cells = append(cells, number(c.(map[string]any)["cell"]))
		}
		if got.at("more") != true {
			break
		}
		cells = append(cells, "|")
		after = "?after=" + cells[len(cells)-2]
	}
	equal(t, "cells", strings.Join(cells, " "), "0 1 | 2 3 4")
	// A step belongs to its run.
	other := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
	mei.want(404, "GET", ownJobs+"/runs/"+other+"/steps/"+step+"/outputs", "")
	for _, url := range []string{"/0", "/x", "/999999", "/x/runs", "/runs/x/details"} {
		mei.want(404, "GET", ownJobs+url, "")
	}
	equal(t, "searched", number(mei.want(200, "GET", ownJobs+"?name=GHTL", "").at("total")), "1")
	equal(t, "not found", number(mei.want(200, "GET", ownJobs+"?name=%25", "").at("total")), "0")

	got := noam.want(200, "POST", ownJobs+"/times", `{`+nightly+`}`)
	strict[api.JobTimes](got)
	equal(t, "times", len(got.at("next").([]any)), 5)
	noam.want(400, "POST", ownJobs+"/times", `{"schedule":{"quartz_cron_expression":"nightly","timezone_id":"UTC"}}`)
	equal(t, "no times", len(noam.want(200, "POST", ownJobs+"/times", `{}`).at("next").([]any)), 0)
}

// Saving never loses a setting, never overwrites someone, and never confirms by the way.
func TestJobPageSaves(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam := newComputeSite(t)
	const path, second = "/Users/mei@example.com/load", "/Users/mei@example.com/other"
	mei.notebook(path)
	mei.notebook(second)
	job := mei.job(`{"name":"Nightly","description":"d","tags":{"a":"b"},"timeout_seconds":7,"max_concurrent_runs":3,"queue":{"enabled":true},"parameters":[{"name":"p","default":"v"}],
		"notification_settings":{"no_alert_for_skipped_runs":true},"email_notifications":{"on_failure":["mei@example.com"]},
		"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":9}]},` + nightly + `,` + strings.Replace(steps(path), `"task_key"`, `"max_retries":2,"min_retry_interval_millis":5,"libraries":[],"task_key"`, 1) + `}`)
	url := ownJobs + "/" + job
	page := func(c *client) reply { return c.want(200, "GET", url, "") }
	save := func(c *client, status int, state any, rest string) reply {
		t.Helper()
		return c.want(status, "PUT", url, fmt.Sprintf(`{"state":%q,%s}`, state, rest))
	}
	settings := func() map[string]any {
		var out map[string]any
		if err := json.Unmarshal([]byte(s.one("SELECT settings::text FROM jobs WHERE job_id=$1", job)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	attention := func(want string) {
		t.Helper()
		equal(t, "attention", mei.want(200, "GET", ownJobs, "").at("jobs", 0, "attention"), want)
	}
	before, state := settings(), page(mei).at("state")
	save(mei, 200, state, `"set":{"name":"Renamed"}`)
	after := settings()
	before["name"] = "Renamed"
	equal(t, "settings", fmt.Sprint(after), fmt.Sprint(before))
	save(mei, 409, state, `"set":{"name":"Lost"}`)
	save(mei, 400, page(mei).at("state"), `"set":{"continuous":{}}`)
	save(mei, 400, page(mei).at("state"), `"remove":["run_as"]`)

	// Noam may manage the job and edit its notebook, but not decide what it runs.
	mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	id := s.one("SELECT object_id FROM job_sources WHERE job_id=$1", job)
	mei.want(200, "PATCH", "/api/2.0/permissions/notebooks/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	attention("")
	edit := func(c *client, text string) {
		c.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "# Databricks notebook source\n"+text, true))
	}
	edit(noam, "print(2)")
	attention("changed")
	equal(t, "problem", page(mei).at("sources", 0, "problem"), "changed")
	equal(t, "by", page(mei).at("sources", 0, "by"), "noam@example.com")
	kept := s.confirmed(job, "first")
	save(noam, 200, page(noam).at("state"), `"set":{"description":"by noam"}`)
	save(mei, 200, page(mei).at("state"), `"set":{"description":"by mei","timeout_seconds":8}`)
	equal(t, "confirmed by the way", s.confirmed(job, "first"), kept)
	// A new step is confirmed as it is saved, and the old one still isn't.
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[{"task_key":"second","notebook_task":{"notebook_path":"`+second+`"}}]}`)
	equal(t, "confirmed by the way", s.confirmed(job, "first"), kept)
	equal(t, "problem of the new step", page(mei).at("sources", 1, "problem"), "")

	confirm := func(c *client, status int, version string) {
		t.Helper()
		c.want(status, "POST", url+"/confirm", `{"task_key":"first","object_id":"`+id+`","version":`+version+`}`)
	}
	seen := number(page(mei).at("sources", 0, "version"))
	confirm(noam, 403, seen)
	confirm(ada, 403, seen)
	edit(noam, "print(3)")
	confirm(mei, 409, seen)
	confirm(mei, 200, number(page(mei).at("sources", 0, "version")))
	attention("")
	edit(mei, "print(4)") // her own changes are fine
	attention("")

	// Nor by giving the step another name, or swapping two.
	edit(noam, "print(5)")
	whole := func(task string) string {
		return s.one("SELECT coalesce(max(object_id||' '||version), 'none') FROM job_sources WHERE job_id=$1 AND task_key=$2", job, task)
	}
	kept, others := whole("first"), whole("second")
	task := func(name, path string) string {
		return `{"task_key":"` + name + `","notebook_task":{"notebook_path":"` + path + `"}}`
	}
	save(mei, 200, page(mei).at("state"), `"remove":["tasks/first"],"set":{"tasks":[`+task("renamed", path)+`]}`)
	equal(t, "confirmed by another name", whole("renamed"), kept)
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[`+task("renamed", second)+`,`+task("second", path)+`]}`)
	equal(t, "confirmed by swapping", whole("second"), kept)
	equal(t, "the other one", whole("renamed"), others)
	attention("changed")
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[`+task("second", second)+`,`+task("first", path)+`]},"remove":["tasks/renamed"]`)
	equal(t, "confirmed by swapping back", whole("first"), kept)
	equal(t, "the other one", whole("second"), others)
	// Nor by another way to write its path, or beside another step that was confirmed since.
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[`+task("first", "/Workspace"+path)+`]}`)
	equal(t, "confirmed by another path", whole("first"), kept)
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[`+task("first", path)+`,`+task("twin", path)+`]}`)
	equal(t, "confirmed by a twin", whole("twin"), kept)
	confirm(mei, 200, number(page(mei).at("sources", 1, "version")))
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[`+task("other", path)+`]},"remove":["tasks/twin"]`)
	equal(t, "confirmed like the newer one", whole("other"), kept)
	s.exec("DELETE FROM job_sources WHERE job_id=$1 AND task_key='other'", job)
	save(mei, 200, page(mei).at("state"), `"set":{"tasks":[`+task("another", path)+`]},"remove":["tasks/other"]`)
	equal(t, "confirmed for the first time", whole("another"), "none")
	save(mei, 200, page(mei).at("state"), `"remove":["tasks/another"]`)
	for _, broken := range []string{`{"task_key":"x"}`, `{"task_key":"x","sql_task":{}}`} {
		save(mei, 400, page(mei).at("state"), `"set":{"tasks":[`+broken+`]}`)
	}
	s.exec("DELETE FROM job_sources WHERE job_id=$1 AND task_key='first'", job)
	attention("changed")
	confirm(mei, 200, number(page(mei).at("sources", 1, "version")))
	attention("")

	// Who saves the same as before still changed it in between.
	state = page(noam).at("state")
	save(mei, 200, page(mei).at("state"), `"set":{"description":"x"}`)
	save(mei, 200, page(mei).at("state"), `"set":{"description":"by mei"}`)
	save(noam, 409, state, `"set":{"name":"Lost"}`)

	// Taking it over needs the rights, and what one saw. It works after the account lost its
	// own, which is when someone has to.
	seenBy := func(c *client) any { return c.want(200, "GET", url+"?take_over=true", "").at("sources_state") }
	state, sources := page(noam).at("state"), seenBy(noam)
	ada.want(400, "GET", url+"?service=nobody", "")
	noam.want(403, "GET", url+"?service=nobody", "")
	save(noam, 400, state, `"take_over":true,"sources_state":"`+sources.(string)+`"`) // may not run code yet
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE email='noam@example.com'")
	other := s.one("SELECT object_id FROM job_sources WHERE job_id=$1 AND task_key='second'", job)
	mei.want(200, "PATCH", "/api/2.0/permissions/notebooks/"+other, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_RUN"}]}`)
	edit(mei, "print(6)")
	save(noam, 409, state, `"take_over":true,"sources_state":"`+sources.(string)+`"`)
	equal(t, "account", page(noam).at("account"), "mei@example.com")
	s.exec("UPDATE users SET active=false WHERE email='mei@example.com'")
	s.exec("DELETE FROM object_grants WHERE kind='notebooks' AND user_id=(SELECT user_id FROM users WHERE email='mei@example.com')")
	got := save(noam, 200, state, `"take_over":true,"sources_state":"`+seenBy(noam).(string)+`"`)
	s.exec("UPDATE users SET active=true WHERE email='mei@example.com'")
	equal(t, "account", got.at("account"), "noam@example.com")
	equal(t, "decides", got.at("decides"), true)
	equal(t, "mei decides", page(mei).at("decides"), false)

	s.exec("UPDATE jobs SET next_at=NULL WHERE job_id=$1", job)
	attention("schedule")
	s.exec("UPDATE users SET active=false WHERE email='noam@example.com'")
	attention("account")
	equal(t, "account_active", page(mei).at("account_active"), false)
	mei.want(200, "POST", wsCompat+"delete", `{"path":"`+second+`"}`)
	equal(t, "deleted", page(mei).at("sources", 0, "problem"), "missing")
}

// A query that comes back from the trash at the worst moment isn't confirmed by the way.
func TestJobPageTiming(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, _, warehouse := newSQLSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	query := mei.want(200, "POST", queryPath, `{"query":{"display_name":"q","query_text":"SELECT 1","warehouse_id":"`+warehouse+`"}}`).at("id").(string)
	ada.want(200, "PATCH", "/api/2.0/permissions/queries/"+query, `{"access_control_list":[{"user_name":"ada@example.com","permission_level":"CAN_RUN"}]}`)
	task := func(name string) string {
		return `{"task_key":"` + name + `","sql_task":{"warehouse_id":"` + warehouse + `","query":{"query_id":"` + query + `"}}}`
	}
	job := mei.job(`{"name":"Nightly","tasks":[` + task("first") + `]}`)
	url := ownJobs + "/" + job
	trash := func() { s.exec("UPDATE queries SET trashed_at=now() WHERE query_id=$1", query) }
	s.exec(`CREATE FUNCTION untrash() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN UPDATE queries SET trashed_at=NULL; RETURN NULL; END'`)
	s.exec(`CREATE FUNCTION trash() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN UPDATE queries SET trashed_at=now(); RETURN NULL; END'`)

	trash()
	s.exec("DELETE FROM job_sources WHERE job_id=$1", job)
	s.exec("CREATE TRIGGER back AFTER INSERT ON job_sources EXECUTE FUNCTION untrash()")
	mei.want(200, "PUT", url, fmt.Sprintf(`{"state":%q,"remove":["tasks/first"],"set":{"tasks":[{"task_key":"new","notebook_task":{"notebook_path":"%s"}},%s]}}`,
		mei.want(200, "GET", url, "").at("state"), path, task("renamed")))
	equal(t, "confirmed the new one", s.confirmed(job, "new"), "1")
	equal(t, "confirmed the query", s.confirmed(job, "renamed"), "0")
	s.exec("DROP TRIGGER back ON job_sources")

	// Two steps with the query, of which only one was confirmed.
	job = mei.job(`{"name":"Two","tasks":[` + task("first") + `,` + task("second") + `]}`)
	url = ownJobs + "/" + job
	trash()
	s.exec("DELETE FROM job_sources WHERE job_id=$1 AND task_key='second'", job)
	s.exec("CREATE TRIGGER back AFTER INSERT ON job_sources EXECUTE FUNCTION untrash()")
	mei.want(200, "PUT", url, fmt.Sprintf(`{"state":%q,"remove":["tasks/first","tasks/second"],"set":{"tasks":[{"task_key":"new","notebook_task":{"notebook_path":"%s"}},%s]}}`,
		mei.want(200, "GET", url, "").at("state"), path, task("renamed")))
	equal(t, "confirmed the query for both", s.confirmed(job, "renamed"), "0")
	s.exec("DROP TRIGGER back ON job_sources")

	// A notebook that was in another language for a moment, by another way to write its path.
	old := `"notebook_task":{"notebook_path":"/Users/mei@example.com/old"}}`
	mei.notebook("/Users/mei@example.com/old")
	job = mei.job(`{"name":"Notebook","tasks":[{"task_key":"first",` + old + `]}`)
	url = ownJobs + "/" + job
	id := s.one("SELECT object_id FROM job_sources WHERE job_id=$1", job)
	s.exec("DELETE FROM job_sources WHERE job_id=$1", job)
	s.exec("UPDATE workspace_versions SET language='SCALA' WHERE object_id=$1", id)
	s.exec(`CREATE FUNCTION python() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN UPDATE workspace_versions SET language=''PYTHON''; RETURN NULL; END'`)
	s.exec("CREATE TRIGGER back AFTER INSERT ON job_sources EXECUTE FUNCTION python()")
	mei.want(200, "PUT", url, fmt.Sprintf(`{"state":%q,"remove":["tasks/first"],"set":{"tasks":[{"task_key":"new","notebook_task":{"notebook_path":"%s"}},{"task_key":"renamed",%s]}}`,
		mei.want(200, "GET", url, "").at("state"), path, strings.Replace(old, "/Users", "/Workspace/Users", 1)))
	equal(t, "confirmed by another path", s.confirmed(job, "renamed"), "0")
	s.exec("DROP TRIGGER back ON job_sources")

	// A slash at the end of a file's path changes nothing.
	mei.want(200, "POST", wsCompat+"import", importJSON("/Users/mei@example.com/run.py", "AUTO", "", "print(1)", true))
	file := func(end string) string {
		return `{"task_key":"first","spark_python_task":{"python_file":"/Users/mei@example.com/run.py` + end + `"}}`
	}
	job = mei.job(`{"name":"File","tasks":[` + file("") + `]}`)
	url = ownJobs + "/" + job
	got := mei.want(200, "PUT", url, fmt.Sprintf(`{"state":%q,"set":{"tasks":[%s]}}`, mei.want(200, "GET", url, "").at("state"), file("/")))
	equal(t, "problem", got.at("sources", 0, "problem"), "")
	equal(t, "version", number(got.at("sources", 0, "version")), "1")

	job = mei.job(`{"name":"Other","tasks":[` + task("first") + `]}`)
	url = ownJobs + "/" + job
	trash()
	seen := ada.want(200, "GET", url+"?take_over=true", "")
	s.exec("CREATE TRIGGER back AFTER UPDATE ON jobs EXECUTE FUNCTION untrash()")
	s.exec("CREATE TRIGGER away AFTER INSERT OR UPDATE ON job_sources EXECUTE FUNCTION trash()")
	ada.want(409, "PUT", url, fmt.Sprintf(`{"state":%q,"take_over":true,"sources_state":%q}`, seen.at("state"), seen.at("sources_state")))
	equal(t, "account", mei.want(200, "GET", url, "").at("account"), "mei@example.com")
}

func TestKeepRuns(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, _ := newComputeSite(t)
	const url = "/datawell/1/job-settings"
	mei.want(403, "GET", url, "")
	mei.want(403, "PUT", url, `{"keepDays":30,"before":60}`)
	got := ada.want(200, "GET", url, "")
	strict[api.JobSettings](got)
	equal(t, "days", number(got.at("keepDays")), "60")
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	job := mei.job(`{"name":"Nightly",` + steps(path) + `}`)
	for _, age := range []int{5, 29, 31, 59, 61, 364, 366} {
		run := number(mei.want(200, "POST", jobPath+"run-now", fmt.Sprintf(`{"job_id":%s,"idempotency_token":"%d"}`, job, age)).at("run_id"))
		s.exec("UPDATE job_runs SET ended=now()-$2*interval '1 day',phase='TERMINATED',result='SUCCESS' WHERE id=$1", run, age)
		s.exec("UPDATE job_tokens SET ended=now()-$2*interval '1 day' WHERE run_id=$1", run, age)
	}
	tidy := func(runs, tokens string) {
		t.Helper()
		if err := jobs.Tidy(t.Context(), &notebooks.Service{DB: s.db}); err != nil {
			t.Fatal(err)
		}
		equal(t, "runs", s.one("SELECT count(*)::text FROM job_runs"), runs)
		equal(t, "tokens", s.one("SELECT count(*)::text FROM job_tokens"), tokens)
	}
	change := func(status, days, before int) {
		t.Helper()
		ada.want(status, "PUT", url, fmt.Sprintf(`{"keepDays":%d,"before":%d}`, days, before))
	}
	change(400, 6, 60)
	change(400, 366, 60)
	change(204, 365, 60)
	tidy("6", "6")
	change(409, 7, 60) // she saw another number
	change(204, 60, 365)
	tidy("4", "4")
	change(204, 30, 60)
	tidy("2", "4") // a token stays for 60 days at least, so that nobody starts a run twice
	equal(t, "history", s.one("SELECT count(*)::text FROM audit_entries WHERE object_type='job_settings'"), "3")
}

func TestFindRunnable(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam := newComputeSite(t)
	const url, home = "/datawell/1/workspace/find", "/Users/mei@example.com/"
	mei.notebook(home + "Sales load")
	mei.notebook(home + "sales_50%")
	mei.want(200, "POST", wsCompat+"import", importJSON(home+"sales.py", "AUTO", "", "print(1)", true))
	mei.want(200, "POST", wsCompat+"import", importJSON(home+"sales.sql", "AUTO", "", "SELECT 1", true))
	found := func(c *client, query string) string {
		t.Helper()
		got := c.want(200, "GET", url+query, "")
		strict[api.WorkspaceFound](got)
		return strings.ReplaceAll(fmt.Sprint(got.at("paths")), home, "")
	}
	equal(t, "notebooks", found(mei, "?kind=notebook&name=SALES"), "[sales_50% Sales load]")
	equal(t, "a sign", found(mei, "?kind=notebook&name=%25"), "[sales_50%]")
	equal(t, "Python", found(mei, "?kind=python&name=sales"), "[sales.py]")
	equal(t, "SQL", found(mei, "?kind=sql"), "[sales.sql]")
	equal(t, "an administrator", found(ada, "?kind=sql"), "[sales.sql]")
	equal(t, "a stranger", found(noam, "?kind=notebook"), "[]")
	id := s.one("SELECT object_id FROM workspace_objects WHERE name='Sales load'")
	for level, want := range map[string]string{"CAN_READ": "[]", "CAN_RUN": "[Sales load]"} {
		mei.want(200, "PUT", "/api/2.0/permissions/notebooks/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"`+level+`"}]}`)
		equal(t, level, found(noam, "?kind=notebook"), want)
	}
	s.exec("UPDATE workspace_versions SET language='SCALA' WHERE object_id=$1", id)
	equal(t, "Scala", found(mei, "?kind=notebook&name=load"), "[]")
	mei.want(400, "GET", url+"?kind=folder", "")
	for i := range 21 {
		mei.notebook(fmt.Sprintf("%smany %d", home, i))
	}
	got := mei.want(200, "GET", url+"?kind=notebook&name=many", "")
	equal(t, "more", got.at("more"), true)
	equal(t, "at most", len(got.at("paths").([]any)), 20)
}

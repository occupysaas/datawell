package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/occupysaas/datawell/internal/api/compatible"
)

const jobPath = "/api/2.2/jobs/"

func (c *client) notebook(path string) {
	c.site.t.Helper()
	c.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "# Databricks notebook source\nprint(1)", true))
}

// job makes a job and returns its ID.
func (c *client) job(settings string) string {
	c.site.t.Helper()
	made := c.want(200, "POST", jobPath+"create", settings)
	strict[compatible.JobsCreateResponse](made)
	return number(made.at("job_id"))
}

func (c *client) setting(id string) reply {
	c.site.t.Helper()
	got := c.want(200, "GET", jobPath+"get?job_id="+id, "")
	strict[compatible.JobsJob](got)
	return got
}

func steps(path string) string {
	return `"tasks":[{"task_key":"first","notebook_task":{"notebook_path":"` + path + `"}}]`
}

// confirmed is the version of a task's notebook, file or query that may run.
func (s *site) confirmed(job, task string) string {
	s.t.Helper()
	return s.one("SELECT coalesce(max(version), 0)::text FROM job_sources WHERE job_id = $1 AND task_key = $2", job, task)
}

func TestJobs(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _, warehouse := newSQLSite(t)
	const home = "/Users/mei@example.com"
	mei.notebook(home + "/load")
	mei.want(200, "POST", wsCompat+"import", importJSON(home+"/load.py", "RAW", "", "print(1)", false))
	mei.want(200, "POST", wsCompat+"import", importJSON(home+"/sum.sql", "RAW", "", "SELECT 1", false))
	query := mei.saved("Sales", "SELECT 1")
	id := mei.job(`{"name":" Nightly ","tags":{"team":"shop"},"parameters":[{"name":"day","default":"Monday"}],"email_notifications":{"on_failure":["mei@example.com"]},
		"job_clusters":[{"job_cluster_key":"main","new_cluster":{` + version + `,"num_workers":0}}],"tasks":[
		{"task_key":"load","job_cluster_key":"main","max_retries":1,"libraries":[{"pypi":{"package":"humanize==4.9.0"}}],"notebook_task":{"notebook_path":"/Workspace` + home + `/load","base_parameters":{"day":"{{job.parameters.day}}"}}},
		{"task_key":"clean","depends_on":[{"task_key":"load"}],"spark_python_task":{"python_file":"` + home + `/load.py","parameters":["-x"]}},
		{"task_key":"sum","depends_on":[{"task_key":"clean"}],"run_if":"ALL_DONE","sql_task":{"warehouse_id":"` + warehouse + `","query":{"query_id":"` + query + `"}}},
		{"task_key":"more","sql_task":{"warehouse_id":"` + warehouse + `","file":{"path":"` + home + `/sum.sql"},"parameters":{"a":"b"}}}]}`)
	got := mei.setting(id)
	for field, want := range map[string]any{"name": "Nightly", "max_concurrent_runs": 1.0, "format": "MULTI_TASK"} {
		equal(t, field, got.at("settings", field), want)
	}
	equal(t, "the account", got.at("run_as_user_name"), "mei@example.com")
	equal(t, "the tasks", got.texts(got.at("settings", "tasks"), "task_key"), "load, clean, sum, more")
	equal(t, "confirmed", s.one("SELECT string_agg(kind, ', ' ORDER BY task_key) FROM job_sources WHERE job_id = $1", id), "files, notebooks, files, queries")
	if old := mei.want(200, "GET", "/api/2.1/jobs/get?job_id="+id, ""); fmt.Sprint(old.body) != fmt.Sprint(got.body) {
		t.Errorf("version 2.1 gives %v", old.body)
	}

	mei.want(200, "POST", jobPath+"update", `{"job_id":`+id+`,"new_settings":{"name":"Night"},"fields_to_remove":["tags","tasks/more"]}`)
	got = mei.setting(id)
	equal(t, "the name", got.at("settings", "name"), "Night")
	equal(t, "the tags", got.at("settings", "tags"), nil)
	equal(t, "the tasks", got.texts(got.at("settings", "tasks"), "task_key"), "load, clean, sum")
	equal(t, "confirmed", s.confirmed(id, "more"), "0")

	// What the account can't do, or what isn't there, is refused when it is saved.
	task := func(rest string) string { return `{"tasks":[{"task_key":"a",` + rest + `}]}` }
	for _, wrong := range []string{
		`{` + steps(home+"/nothing") + `}`, `{` + steps(home+"/load.py") + `}`, `{` + steps(home) + `}`,
		task(`"spark_python_task":{"python_file":"` + home + `/load"}`), task(`"spark_python_task":{"python_file":"` + home + `/sum.sql"}`),
		task(`"sql_task":{"warehouse_id":"nowhere","query":{"query_id":"` + query + `"}}`), task(`"sql_task":{"warehouse_id":"` + warehouse + `","query":{"query_id":"nothing"}}`),
		task(`"existing_cluster_id":"nothing","notebook_task":{"notebook_path":"` + home + `/load"}`),
		task(`"libraries":[{"pypi":{"package":"not a name!"}}],"notebook_task":{"notebook_path":"` + home + `/load"}`),
		`{"email_notifications":{"on_failure":["nobody"]},` + steps(home+"/load") + `}`, `{"schedule":{},` + steps(home+"/load") + `}`,
	} {
		mei.want(400, "POST", jobPath+"create", wrong)
	}
	equal(t, "jobs", s.count("SELECT count(*) FROM jobs"), 1)
	equal(t, "objects", s.count("SELECT count(*) FROM objects WHERE kind = 'jobs'"), 1)

	// Lists have pages, and the tasks only if someone asks.
	second := mei.job(`{"name":"Other",` + steps(home+"/load") + `}`)
	page := mei.want(200, "GET", jobPath+"list?limit=1", "")
	strict[compatible.JobsListJobsResponse](page)
	equal(t, "the first page", number(page.at("jobs", 0, "job_id")), second)
	equal(t, "its tasks", page.at("jobs", 0, "settings", "tasks"), nil)
	page = mei.want(200, "GET", jobPath+"list?limit=1&expand_tasks=true&page_token="+page.at("next_page_token").(string), "")
	equal(t, "the second page", number(page.at("jobs", 0, "job_id")), id)
	equal(t, "its end", page.at("has_more"), false)
	equal(t, "its tasks", len(page.at("jobs", 0, "settings", "tasks").([]any)), 3)
	equal(t, "by name", len(mei.want(200, "GET", jobPath+"list?name=oTHER", "").at("jobs").([]any)), 1)
	mei.want(400, "GET", jobPath+"list?limit=-1", "")

	mei.want(400, "POST", jobPath+"delete", `{"job_id":`+second+`,"job_id":`+id+`}`)
	mei.want(200, "POST", jobPath+"delete", `{"job_id":`+id+`}`)
	mei.want(404, "GET", jobPath+"get?job_id="+id, "")
	equal(t, "what is left", s.count("SELECT (SELECT count(*) FROM objects WHERE kind = 'jobs') + (SELECT count(*) FROM object_grants WHERE kind = 'jobs')"), 2)
	if s.count("SELECT count(*) FROM audit_entries WHERE object_type = 'jobs'") != 4 || s.count("SELECT count(*) FROM audit_entries WHERE object_type = 'jobs' AND changes::text LIKE '%load%'") != 0 {
		t.Error("the history is wrong")
	}
}

func TestWhoMayUseAJob(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam, _ := newSQLSite(t)
	mei.notebook("/Users/mei@example.com/load")
	id := mei.job(`{` + steps("/Users/mei@example.com/load") + `}`)
	robot, _, application := s.robot(ada)
	count := func(c *client) int { return len(c.want(200, "GET", jobPath+"list", "").at("jobs").([]any)) }
	give := func(field, who, level string) {
		t.Helper()
		mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+id, fmt.Sprintf(`{"access_control_list":[{%q:%q,"permission_level":%q}]}`, field, who, level))
	}
	try := func(c *client, read, manage int) {
		t.Helper()
		c.want(read, "GET", jobPath+"get?job_id="+id, "")
		c.want(manage, "POST", jobPath+"update", `{"job_id":`+id+`,"new_settings":{"description":"x"}}`)
		c.want(manage, "GET", "/api/2.0/permissions/jobs/"+id, "")
		if manage != 200 {
			c.want(manage, "POST", jobPath+"reset", `{"job_id":`+id+`,"new_settings":{`+steps("/Users/mei@example.com/load")+`}}`)
			c.want(manage, "POST", jobPath+"delete", `{"job_id":`+id+`}`)
		}
	}
	for _, one := range []struct {
		c          *client
		field, who string
	}{{noam, "user_name", "noam@example.com"}, {robot, "service_principal_name", application}} {
		try(one.c, 404, 404)
		equal(t, "a stranger's list", count(one.c), 0)
		give(one.field, one.who, "CAN_VIEW")
		try(one.c, 200, 403)
		equal(t, "the list", count(one.c), 1)
		give(one.field, one.who, "CAN_MANAGE_RUN")
		try(one.c, 200, 403)
		give(one.field, one.who, "CAN_MANAGE")
		try(one.c, 200, 200)
	}
	try(ada, 200, 200)
	mei.want(400, "PATCH", "/api/2.0/permissions/jobs/"+id, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_EDIT"}]}`)
	s.deactivate(s.mei)
	mei.want(401, "GET", jobPath+"get?job_id="+id, "")

	// Someone may hear of a job and share it from the start, but not make one without the right to run code.
	noam.notebook("/Users/noam@example.com/a")
	noam.want(400, "POST", jobPath+"create", `{`+steps("/Users/noam@example.com/a")+`}`)
	shared := ada.want(200, "POST", jobPath+"create", `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_VIEW"}],`+steps("/Users/noam@example.com/a")+`}`)
	noam.setting(number(shared.at("job_id")))
}

// Nobody gets work done with someone else's rights.
func TestWhoseRightsAJobHas(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam, _ := newSQLSite(t)
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE email = 'noam@example.com'")
	robot, _, application := s.robot(ada)
	const load = "/Shared/load"
	ada.notebook(load)
	ada.notebook("/Shared/other")
	folder := ada.want(200, "GET", wsCompat+"get-status?path=/Shared", "").at("object_id")
	ada.want(200, "PATCH", "/api/2.0/permissions/directories/"+number(folder), `{"access_control_list":[{"group_name":"users","permission_level":"CAN_EDIT"}]}`)
	id := mei.job(`{"name":"n","access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}],` + steps(load) + `}`)
	post := func(c *client, code int, operation, settings, more string) {
		t.Helper()
		c.want(code, "POST", jobPath+operation, `{"job_id":`+id+`,"new_settings":`+settings+more+`}`)
	}
	account := func() any { return ada.setting(id).at("run_as_user_name") }

	// Whoever may manage it changes what is around the work, also by sending back what they got.
	whole, _ := json.Marshal(noam.setting(id).at("settings"))
	post(noam, 200, "reset", strings.Replace(string(whole), `"name":"n"`, `"name":"m"`, 1), "")
	post(noam, 200, "update", `{"description":"d"}`, "")
	// But not the work itself, administrators included.
	for _, c := range []*client{noam, ada} {
		post(c, 403, "update", `{`+steps("/Shared/other")+`}`, "")
		post(c, 403, "reset", `{`+steps("/Shared/other")+`}`, "")
		post(c, 403, "update", `{"parameters":[{"name":"a","default":"b"}]}`, "")
		post(c, 403, "update", `{"timeout_seconds":5}`, "")
		post(c, 400, "update", `{}`, `,"fields_to_remove":["run_as"]`)
		post(c, 400, "update", `{"Run_As":{"user_name":"mei@example.com"}}`, "")
	}
	equal(t, "the account", account(), "mei@example.com")

	// A change that someone else makes to the notebook isn't confirmed by their saving the job.
	before := s.confirmed(id, "first")
	noam.want(200, "POST", wsCompat+"import", importJSON(load, "SOURCE", "PYTHON", "# Databricks notebook source\nprint(2)", true))
	post(noam, 200, "update", `{"description":"e"}`, "")
	equal(t, "confirmed by someone else", s.confirmed(id, "first"), before)
	post(mei, 200, "update", `{"description":"f"}`, "")
	if s.confirmed(id, "first") == before {
		t.Error("its account didn't confirm it")
	}

	// Nobody makes it run as another person, and only administrators as a service account.
	as := func(field, who string) string {
		return `{"run_as":{"` + field + `":"` + who + `"},` + steps(load) + `}`
	}
	for _, who := range []string{"mei@example.com", "nobody@example.com"} {
		noam.want(403, "POST", jobPath+"create", as("user_name", who))
		ada.want(403, "POST", jobPath+"create", as("user_name", who))
	}
	noam.want(403, "POST", jobPath+"create", as("service_principal_name", application))
	noam.want(403, "POST", jobPath+"create", as("service_principal_name", "nothing"))
	ada.want(400, "POST", jobPath+"create", as("service_principal_name", "nothing"))
	post(ada, 403, "reset", as("user_name", "noam@example.com"), "")

	// Taking it over needs all of it, and then it has the rights of whoever did.
	post(noam, 400, "update", `{"run_as":{"user_name":"noam@example.com"}}`, "")
	post(noam, 200, "reset", as("user_name", "noam@example.com"), "")
	equal(t, "the account", account(), "noam@example.com")
	post(mei, 403, "update", `{`+steps("/Shared/other")+`}`, "")
	// Another owner changes nothing about the account.
	noam.want(200, "PATCH", "/api/2.0/permissions/jobs/"+id, `{"access_control_list":[{"user_name":"ada@example.com","permission_level":"IS_OWNER"}]}`)
	equal(t, "the account", account(), "noam@example.com")

	// A service account needs the rights itself. Then administrators and the account decide.
	post(ada, 400, "reset", as("service_principal_name", application), "")
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE application_id::text = $1", application)
	post(ada, 200, "reset", as("service_principal_name", application), "")
	equal(t, "the account", account(), application)
	post(noam, 403, "update", `{`+steps("/Shared/other")+`}`, "")
	post(ada, 200, "update", `{`+steps("/Shared/other")+`}`, "")
	ada.want(200, "PATCH", "/api/2.0/permissions/jobs/"+id, fmt.Sprintf(`{"access_control_list":[{"service_principal_name":%q,"permission_level":"CAN_MANAGE"}]}`, application))
	// Whoever holds its token isn't an administrator.
	post(robot, 403, "update", `{`+steps(load)+`}`, "")
	robot.want(403, "POST", jobPath+"create", `{`+steps(load)+`}`)
	robot.want(403, "POST", jobPath+"create", as("service_principal_name", application))
	s.exec("UPDATE users SET administrator = false WHERE user_id = $1", s.ada)
	post(ada, 403, "update", `{`+steps(load)+`}`, "")
}

// When a job's account leaves, it stays as it is until someone takes it over.
func TestTakingOverAJobFromSomeoneWhoLeft(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam, _ := newSQLSite(t)
	s.exec("INSERT INTO entitlements (name, user_id) SELECT 'allow-cluster-create', user_id FROM users WHERE email = 'noam@example.com'")
	const load = "/Shared/load"
	ada.notebook(load)
	folder := ada.want(200, "GET", wsCompat+"get-status?path=/Shared", "").at("object_id")
	ada.want(200, "PATCH", "/api/2.0/permissions/directories/"+number(folder), `{"access_control_list":[{"group_name":"users","permission_level":"CAN_EDIT"}]}`)
	id := mei.job(`{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}],` + steps(load) + `}`)
	before := s.confirmed(id, "first")
	s.deactivate(s.mei)
	noam.notebook(load)
	noam.want(200, "POST", wsCompat+"import", importJSON(load, "SOURCE", "PYTHON", "# Databricks notebook source\nprint(3)", true))
	// Who hears of it is for everyone who manages it, and confirms nothing.
	noam.want(200, "POST", jobPath+"update", `{"job_id":`+id+`,"new_settings":{"email_notifications":{"on_failure":["noam@example.com"]}}}`)
	noam.want(200, "PATCH", "/api/2.0/permissions/jobs/"+id, `{"access_control_list":[{"group_name":"users","permission_level":"CAN_VIEW"}]}`)
	equal(t, "the account", ada.setting(id).at("run_as_user_name"), "mei@example.com")
	equal(t, "confirmed", s.confirmed(id, "first"), before)
	// Two at once: one after the other, and the notebook is confirmed for whoever came last.
	results := make(chan int, 2)
	for _, c := range []*client{noam, ada} {
		who := map[*client]string{noam: "noam@example.com", ada: "ada@example.com"}[c]
		go func() {
			status, _ := c.send("POST", jobPath+"reset", `{"job_id":`+id+`,"new_settings":{"run_as":{"user_name":"`+who+`"},`+steps(load)+`}}`)
			results <- status
		}()
	}
	for range 2 {
		equal(t, "taking over", <-results, 200)
	}
	if who := ada.setting(id).at("run_as_user_name"); who == "mei@example.com" || s.confirmed(id, "first") == before {
		t.Errorf("it is still %v's", who)
	}
	noam.want(200, "POST", jobPath+"delete", `{"job_id":`+id+`}`)
}

// SQL needs its warehouse and nothing else.
func TestAJobWithOnlySQL(t *testing.T) {
	t.Parallel()
	s, _, _, _, noam, warehouse := newSQLSite(t)
	settings := `{"tasks":[{"task_key":"a","sql_task":{"warehouse_id":"` + warehouse + `","query":{"query_id":"` + noam.saved("a", "SELECT 1") + `"}}}]}`
	noam.job(settings)
	s.exec("DELETE FROM object_grants WHERE kind = 'warehouses'")
	noam.want(400, "POST", jobPath+"create", settings)
}

// A notebook that is gone doesn't keep its account from changing the rest.
func TestAJobWithoutItsNotebook(t *testing.T) {
	t.Parallel()
	s, _, _, mei, _, _ := newSQLSite(t)
	const load = "/Users/mei@example.com/load"
	mei.notebook(load)
	id := mei.job(`{` + steps(load) + `}`)
	mei.want(200, "POST", wsCompat+"delete", `{"path":"`+load+`"}`)
	mei.want(200, "POST", jobPath+"update", `{"job_id":`+id+`,"new_settings":{"name":"x"}}`)
	equal(t, "confirmed", s.confirmed(id, "first"), "0")
	mei.want(400, "POST", jobPath+"update", `{"job_id":`+id+`,"new_settings":{"timeout_seconds":5}}`)
}

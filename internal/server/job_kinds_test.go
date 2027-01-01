package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/jobs"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/notebooks"
)

func TestJobSources(t *testing.T) {
	for _, kind := range []string{"python", "sql", "query"} {
		cases := []string{"success", "fail", "retry", "no answer", "cancel", "changed", "replacement", "before", "during", "own edit"}
		if kind != "python" {
			cases = append(cases, "warehouse before", "warehouse during", "lost holder")
		} else {
			cases = append(cases, "install failed")
		}
		for _, scenario := range cases {
			t.Run(kind+"/"+scenario, func(t *testing.T) { t.Parallel(); jobSource(t, kind, scenario) })
		}
	}
}

func jobSource(t *testing.T, kind, scenario string) {
	s, p, ada, mei, _, warehouse := newSQLSite(t)
	began := make(chan struct{}, 2)
	p.hanging = began
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}, DialSQL: p.Dial}
	code := "rows 2"
	switch scenario {
	case "fail", "retry":
		code = "fail"
	case "no answer":
		code = "vanish"
	case "cancel", "during", "warehouse during", "lost holder":
		code = "hang"
	}
	var source, def string
	owner := mei
	home := "/Users/mei@example.com/"
	if scenario == "before" || scenario == "during" {
		owner = ada
		home = "/Users/ada@example.com/"
	}
	path := home + "load.sql"
	switch kind {
	case "python":
		path = home + "load.py"
		pkg := "lamp==1"
		if scenario == "install failed" {
			pkg = "bad==1"
		}
		cells.Libraries = &libraries.Service{DB: s.db, Fetcher: &pretendFetcher{target: "python 3.13", given: map[string][]string{}}}
		def = `"spark_python_task":{"python_file":"` + path + `","parameters":["{{task.name}}","{{job.run_id}}"]},"libraries":[{"pypi":{"package":"` + pkg + `"}}]`
		cells.Dial = func(ctx context.Context, environment, folder string) (net.Conn, error) {
			if folder != "lamp 1" {
				t.Errorf("packages %q", folder)
			}
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				read, write := json.NewDecoder(b), json.NewEncoder(b)
				var order notebooks.Cell
				if read.Decode(&order) != nil {
					return
				}
				write.Encode(map[string]string{"kind": "ready"})
				if read.Decode(&order) != nil {
					return
				}
				began <- struct{}{}
				if len(order.Argv) != 3 || order.Argv[0] != "load.py" || order.Argv[1] != "first" || order.Argv[2] == "" {
					t.Errorf("argv %q", order.Argv)
				}
				if order.Text == "vanish" {
					return
				}
				if order.Text == "hang" {
					read.Decode(&order)
					return
				}
				state := "ok"
				if order.Text == "fail" {
					state = "failed"
				}
				write.Encode(map[string]any{"id": order.ID, "kind": "text", "text": "hello"})
				write.Encode(map[string]any{"id": order.ID, "kind": "done", "state": state})
				read.Decode(&order)
			}()
			return a, nil
		}
	case "sql":
		code = "rows 1;" + code
		if scenario == "fail" {
			code += ";rows 3"
		}
		def = `"sql_task":{"warehouse_id":"` + warehouse + `","file":{"path":"` + path + `"}}`
	case "query":
		source = owner.saved("Sales", code)
		def = `"sql_task":{"warehouse_id":"` + warehouse + `","query":{"query_id":"` + source + `"}}`
	}
	put := func(c *client, text string) {
		c.want(200, "POST", wsCompat+"import", importJSON(path, "RAW", "", text, true))
	}
	if kind != "query" {
		put(owner, code)
	}
	var shared string
	if owner != mei {
		if kind == "query" {
			shared = "queries/" + source
		} else {
			shared = "files/" + number(owner.want(200, "GET", wsCompat+"get-status?path="+path, "").at("object_id"))
		}
		owner.want(200, "PATCH", "/api/2.0/permissions/"+shared, `{"access_control_list":[{"user_name":"mei@example.com","permission_level":"CAN_RUN"}]}`)
	}
	if scenario == "retry" || scenario == "no answer" || scenario == "during" || scenario == "warehouse during" || scenario == "lost holder" || scenario == "cancel" {
		def = `"max_retries":1,` + def
	}
	job := mei.job(`{"tasks":[{"task_key":"first",` + def + `}]}`)
	id := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
	run, _ := strconv.ParseInt(id, 10, 64)
	revoke := func() {
		switch {
		case strings.HasPrefix(scenario, "warehouse"):
			s.exec("DELETE FROM object_grants WHERE kind='warehouses'")
		case shared != "":
			owner.want(204, "DELETE", "/datawell/1/sharing/"+shared+"?userName=mei@example.com", "")
		default:
			mei.want(200, "POST", wsCompat+"delete", `{"path":"`+path+`"}`)
		}
	}
	want := "FAILED"
	switch scenario {
	case "success":
		want = "SUCCESS"
	case "before", "warehouse before":
		revoke()
	case "changed", "own edit":
		editor := ada
		if scenario == "own edit" {
			editor = mei
			want = "SUCCESS"
		}
		if kind == "query" {
			editor.want(200, "PUT", ownQueryPath+"/"+source, change(1, "rows 3"))
		} else {
			put(editor, "rows 3")
		}
	case "replacement":
		if kind == "query" {
			// Queries have stable IDs. Simulate a definition whose confirmation names another query.
			s.exec("UPDATE job_sources SET object_id=$1 WHERE job_id=$2", mei.saved("Other", "rows 1"), job)
		} else {
			revoke()
			put(mei, code)
		}
	}
	done := make(chan error, 1)
	go func() { done <- jobs.Hold(t.Context(), cells, run) }()
	var other string
	if strings.Contains(code, "hang") {
		select {
		case <-began:
		case err := <-done:
			t.Fatalf("ended before executing: %v", err)
		}
		switch scenario {
		case "cancel":
			want = "CANCELED"
			if kind != "python" {
				other = mei.sql(200, warehouse, "hang", `,"wait_timeout":"0s"`).at("statement_id").(string)
				<-began
			}
			mei.want(200, "POST", jobPath+"runs/cancel", `{"run_id":`+id+`}`)
		case "lost holder":
			s.exec("UPDATE job_runs SET holder='other',heartbeat=now()-interval '2 minutes' WHERE id=$1", run)
			<-done
			equal(t, "stale finish", s.one("SELECT phase FROM job_steps WHERE run_id=$1", run), "RUNNING")
			go func() { done <- jobs.Hold(t.Context(), cells, run) }()
		default:
			revoke()
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := mei.want(200, "GET", jobPath+"runs/get?run_id="+id, "")
	equal(t, scenario, got.at("state", "result_state"), want)
	if scenario == "replacement" || scenario == "changed" || strings.HasSuffix(scenario, "before") {
		equal(t, "nothing ran", s.count("SELECT count(*) FROM job_steps"), 0)
		return
	}
	if kind != "python" {
		if other != "" {
			equal(t, "other statement", mei.want(200, "GET", sqlPath+"statements/"+other, "").at("status", "state"), "RUNNING")
			mei.want(200, "POST", sqlPath+"statements/"+other+"/cancel", "{}")
			equal(t, "only the editor statement", s.count("SELECT count(*) FROM statements WHERE NOT job"), 1)
		} else {
			equal(t, "private statement", s.count("SELECT count(*) FROM statements WHERE NOT job"), 0)
		}
		equal(t, "a job's statement goes on", s.count("SELECT count(*) FROM statements WHERE job AND finished_at IS NULL"), 0)
		if hidden := s.one("SELECT coalesce(min(statement_id),'') FROM statements WHERE job"); hidden != "" {
			mei.want(404, "GET", sqlPath+"statements/"+hidden, "")
			mei.want(404, "POST", sqlPath+"statements/"+hidden+"/cancel", "{}")
		}
		equal(t, "no job environment", s.count("SELECT count(*) FROM clusters WHERE job_run IS NOT NULL"), 0)
	}
	if scenario == "lost holder" {
		equal(t, "not restarted", len(began), 0)
		equal(t, "uncertain", s.count("SELECT count(*) FROM job_steps WHERE uncertain"), 1)
	}
	if scenario == "no answer" {
		equal(t, "nobody knows", s.count("SELECT count(*) FROM job_steps WHERE uncertain"), 1)
		if said := fmt.Sprint(got.at("tasks", 0, "state", "state_message")); !strings.Contains(said, "wasn't tried again") {
			t.Error(said)
		}
	}
	if scenario == "install failed" {
		if len(began) > 0 || got.at("tasks", 0, "state", "state_message") == "" {
			t.Fatal("installation failure", got.body)
		}
	}
	if kind == "sql" && scenario == "fail" {
		equal(t, "stopped at failure", s.count("SELECT count(*) FROM job_results"), 1)
	}
	if scenario == "retry" {
		equal(t, "two attempts", s.count("SELECT count(*) FROM job_steps"), 2)
		equal(t, "last attempt", number(got.at("tasks", 0, "attempt_number")), "1")
		old := number(got.at("repair_history", 0, "task_run_ids", 0))
		output := mei.want(200, "GET", jobPath+"runs/get-output?run_id="+old, "")
		equal(t, "original attempt", number(output.at("metadata", "attempt_number")), "0")
	} else {
		equal(t, "one attempt", s.count("SELECT count(*) FROM job_steps"), 1)
	}
	if scenario != "success" {
		return
	}
	out := mei.want(200, "GET", jobPath+"runs/get-output?run_id="+number(got.at("tasks", 0, "run_id")), "")
	switch kind {
	case "python":
		equal(t, "logs", out.at("logs"), "hello")
		equal(t, "complete", out.at("logs_truncated"), false)
	case "sql":
		equal(t, "first row", out.at("sql_output", "file_output", "query_result", "rows", 0, "values", 0, "string_value"), "0")
		equal(t, "last result", out.at("sql_output", "file_output", "query_result", "rows", 1, "values", 0, "string_value"), "1")
	case "query":
		equal(t, "snapshot", out.at("sql_output", "query_output", "query_text"), code)
	}
}

func TestSubmittedRun(t *testing.T) {
	t.Parallel()
	s, p, ada, mei, noam := newComputeSite(t)
	s.addUser("lee@example.com", "Lee Lane", false)
	named := s.signIn("lee@example.com")
	const path = "/Users/mei@example.com/show"
	const unsafe = "<img src=x></script>"
	mei.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "# Databricks notebook source\nprint('"+unsafe+"')", true))
	req := `{"run_name":"once","email_notifications":{"on_success":["team@example.com"]},"idempotency_token":"once","access_control_list":[{"user_name":"lee@example.com","permission_level":"CAN_VIEW"}],` + steps(path) + `}`
	submit := func() string { return number(mei.want(200, "POST", jobPath+"runs/submit", req).at("run_id")) }
	id := submit()
	equal(t, "same token", submit(), id)
	job := s.one("SELECT job_id::text FROM jobs WHERE submitted")
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	cells.Dial = func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			read, write := json.NewDecoder(b), json.NewEncoder(b)
			var order notebooks.Cell
			if read.Decode(&order) != nil {
				return
			}
			write.Encode(map[string]string{"kind": "ready"})
			if read.Decode(&order) != nil {
				return
			}
			write.Encode(map[string]any{"id": order.ID, "kind": "html", "html": unsafe})
			write.Encode(map[string]any{"id": order.ID, "kind": "done", "state": "ok"})
			read.Decode(&order)
		}()
		return a, nil
	}
	run, _ := strconv.ParseInt(id, 10, 64)
	if err := jobs.Hold(t.Context(), cells, run); err != nil {
		t.Fatal(err)
	}
	equal(t, "submitted recipient", s.one("SELECT address FROM notifications WHERE event='jobs.on_success'"), "team@example.com")
	task := s.one("SELECT id::text FROM job_steps")
	body := `{"run_id":` + id + `}`
	for _, c := range []*client{noam, named, mei, ada} {
		read, change := 200, 200
		if c == noam {
			read, change = 404, 404
		} else if c == named {
			change = 403
		}
		got := c.want(read, "GET", jobPath+"runs/get?run_id="+id, "")
		list := c.want(200, "GET", jobPath+"runs/list?run_type=SUBMIT_RUN", "")
		equal(t, "visibility", len(list.at("runs").([]any)) > 0, read == 200)
		c.want(read, "GET", jobPath+"runs/get-output?run_id="+task, "")
		export := jobPath + "runs/export?run_id=" + task
		view := c.want(read, "GET", export+"&view_to_export=CODE", "")
		if read == 200 {
			equal(t, "type", got.at("run_type"), "SUBMIT_RUN")
			html := view.at("views", 0, "content").(string)
			if strings.Contains(html, "<img") || strings.Contains(html, "</script>") || strings.Count(html, "&lt;/script&gt;") != 2 {
				t.Fatal(html)
			}
			equal(t, "all", c.want(200, "GET", export+"&view_to_export=ALL", "").at("views", 0, "content"), html)
			c.want(400, "GET", export+"&view_to_export=DASHBOARDS", "")
		}
		c.want(change, "POST", jobPath+"runs/cancel", body)
		if change != 200 {
			c.want(change, "POST", jobPath+"runs/delete", body)
		}
		equal(t, "jobs", len(c.want(200, "GET", jobPath+"list", "").at("jobs").([]any)), 0)
		c.want(404, "GET", jobPath+"get?job_id="+job, "")
		for _, op := range []string{"delete", "run-now", "runs/cancel-all", "reset", "update"} {
			extra := ""
			if op == "reset" || op == "update" {
				extra = `,"new_settings":{` + steps(path) + `}`
			}
			c.want(404, "POST", jobPath+op, `{"job_id":`+job+extra+`}`)
		}
		acl := "/api/2.0/permissions/jobs/" + job
		c.want(404, "GET", acl, "")
		c.want(404, "GET", acl+"/permissionLevels", "")
		for _, method := range []string{"PUT", "PATCH"} {
			c.want(404, method, acl, `{"access_control_list":[]}`)
		}
		c.want(404, "DELETE", "/datawell/1/sharing/jobs/"+job+"?userName=lee@example.com", "")
	}
	mei.want(200, "POST", jobPath+"runs/repair", `{"run_id":`+id+`,"rerun_tasks":["first"]}`)
	if err := jobs.Hold(t.Context(), cells, run); err != nil {
		t.Fatal(err)
	}
	equal(t, "same submitted run", submit(), id)
	equal(t, "two tries", s.count("SELECT count(*) FROM job_steps"), 2)
	// A step waits while SQL of an earlier try may still be at work.
	s.exec(`INSERT INTO statements(statement_id,person,warehouse_id,sql,job,state,loose,finished_at) VALUES('before',$1,'w','',true,'CANCELED',true,now())`, s.mei)
	s.exec("UPDATE job_steps SET statement='before' WHERE run_id=$1", run)
	mei.want(200, "POST", jobPath+"runs/repair", `{"run_id":`+id+`,"rerun_tasks":["first"],"latest_repair_id":1}`)
	held := make(chan error, 1)
	go func() { held <- jobs.Hold(t.Context(), cells, run) }()
	for s.count("SELECT count(*) FROM job_runs WHERE phase='RUNNING'") == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond) // it looks every second
	equal(t, "waits for the statement", s.count("SELECT count(*) FROM job_steps WHERE phase='PENDING'"), 1)
	s.exec("UPDATE statements SET loose=false WHERE statement_id='before'")
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	equal(t, "three tries", s.count("SELECT count(*) FROM job_steps WHERE result='SUCCESS'"), 3)
	mei.want(200, "POST", jobPath+"runs/delete", body)
	if err := jobs.Tidy(t.Context(), cells); err != nil {
		t.Fatal(err)
	}
	equal(t, "token after deletion", submit(), id)
	equal(t, "no hidden job", s.count("SELECT count(*) FROM jobs"), 0)
	mei.want(404, "GET", jobPath+"runs/get?run_id="+id, "")

	// The administrator can delete another submission, and an untouched one expires.
	for _, token := range []string{"admin", "expires"} {
		req = strings.ReplaceAll(req, "once", token)
		id = submit()
		run, _ = strconv.ParseInt(id, 10, 64)
		if err := jobs.Hold(t.Context(), cells, run); err != nil {
			t.Fatal(err)
		}
		if token == "admin" {
			ada.want(200, "POST", jobPath+"runs/delete", `{"run_id":`+id+`}`)
		} else {
			s.exec("UPDATE job_runs SET ended=now()-interval '61 days' WHERE id=$1", run)
			s.exec("UPDATE job_tokens SET ended=now()-interval '61 days' WHERE run_id=$1", run)
		}
	}
	if err := jobs.Tidy(t.Context(), cells); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"jobs", "job_runs", "job_steps", "job_results", "job_sources"} {
		equal(t, table, s.count("SELECT count(*) FROM "+table), 0)
	}
	equal(t, "grants", s.count("SELECT count(*) FROM objects WHERE kind='jobs'"), 0)
	equal(t, "expired token", s.count("SELECT count(*) FROM job_tokens WHERE token='expires'"), 0)
}

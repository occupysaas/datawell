package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/jobs"
	"github.com/occupysaas/datawell/internal/notebooks"
)

func TestRunRights(t *testing.T) {
	t.Parallel()
	s, _, ada, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	job := mei.job(`{"max_concurrent_runs":0,` + steps(path) + `}`)
	request := `{"job_id":` + job + `}`
	give := func(level string) {
		mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, fmt.Sprintf(`{"access_control_list":[{"user_name":"noam@example.com","permission_level":%q}]}`, level))
	}
	try := func(c *client, read, start, manage int) {
		t.Helper()
		id := number(mei.want(200, "POST", jobPath+"run-now", request).at("run_id"))
		body := `{"run_id":` + id + `}`
		c.want(read, "GET", "/datawell/1/jobs/runs/"+id+"/messages", "")
		c.want(read, "GET", jobPath+"runs/get?run_id="+id, "")
		list := c.want(200, "GET", "/api/2.1/jobs/runs/list?job_id="+job, "")
		strict[compatible.JobsListRunsResponse](list)
		equal(t, "visible", len(list.at("runs").([]any)) > 0, read == 200)
		c.want(start, "POST", jobPath+"run-now", request)
		c.want(start, "POST", jobPath+"runs/cancel", body)
		repair := start
		if repair == 200 {
			repair = 400
		}
		c.want(repair, "POST", jobPath+"runs/repair", `{"run_id":`+id+`,"rerun_all_failed_tasks":true}`)
		c.want(start, "POST", jobPath+"runs/cancel-all", request)
		c.want(manage, "POST", jobPath+"runs/delete", body)
	}
	try(noam, 404, 404, 404)
	give("CAN_VIEW")
	try(noam, 200, 403, 403)
	give("CAN_MANAGE_RUN")
	try(noam, 200, 200, 403)
	give("CAN_MANAGE")
	try(noam, 200, 200, 200)
	try(ada, 200, 200, 200)
	token := `{"job_id":` + job + `,"idempotency_token":"twice"}`
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if status, err := mei.send("POST", jobPath+"run-now", token); err != nil || status != 200 {
				t.Errorf("%d %v", status, err)
			}
		})
	}
	wg.Wait()
	id := s.one("SELECT run_id::text FROM job_tokens WHERE token='twice'")
	mei.want(200, "POST", jobPath+"runs/delete", `{"run_id":`+id+`}`)
	equal(t, "token after deletion", number(mei.want(200, "POST", jobPath+"run-now", token).at("run_id")), id)
}

func TestNotebookJob(t *testing.T) {
	for _, scenario := range []string{"success", "late success", "run limit", "step limit", "retry timeout", "last attempt", "deleted source", "lost holder", "cancel", "inactive", "inactive before", "inactive between", "waiting", "starting", "lost answer"} {
		t.Run(scenario, func(t *testing.T) { t.Parallel(); notebookJob(t, scenario) })
	}
}

func notebookJob(t *testing.T, scenario string) {
	s, p, ada, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	last := scenario == "last attempt"
	if last {
		scenario = "retry timeout"
	}
	definition := strings.Replace(steps(path), `"task_key"`, `"max_retries":1,"task_key"`, 1)
	if scenario == "retry timeout" {
		definition = strings.Replace(definition, `"task_key"`, `"retry_on_timeout":true,"task_key"`, 1)
	}
	if scenario == "step limit" || scenario == "retry timeout" {
		definition = strings.Replace(definition, `"task_key"`, `"timeout_seconds":3600,"task_key"`, 1)
	}
	if scenario == "waiting" {
		definition = `"max_concurrent_runs":0,"queue":{"enabled":true},` + definition
	}
	if scenario == "inactive between" || scenario == "lost answer" {
		definition = definition[:len(definition)-1] + `,{"task_key":"next","depends_on":[{"task_key":"first"}],"notebook_task":{"notebook_path":"` + path + `"}}]`
	}
	const alerts = `"email_notifications":{"on_start":["old@example.com"],"on_success":["old@example.com"],"on_failure":["old@example.com"]},`
	definition = alerts + strings.Replace(definition, `"task_key"`, alerts+`"task_key"`, 1)
	if last {
		definition = strings.Replace(definition, `"task_key"`, `"notification_settings":{"alert_on_last_attempt":true},"task_key"`, 1)
	}
	job := mei.job(`{` + definition + `}`)
	start := func() string {
		return number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
	}
	id := start()
	run, _ := strconv.ParseInt(id, 10, 64)
	began, release := make(chan struct{}, 2), make(chan struct{})
	var tried atomic.Int32
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	cells.Dial = func(ctx context.Context, environment, folder string) (net.Conn, error) {
		if scenario == "starting" {
			began <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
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
			if scenario == "inactive" || scenario == "cancel" || scenario == "deleted source" || strings.HasSuffix(scenario, " limit") || scenario == "retry timeout" && tried.Add(1) == 1 {
				read.Decode(&order)
				return
			}
			select {
			case <-release:
			case <-t.Context().Done():
				return
			}
			write.Encode(map[string]any{"id": order.ID, "kind": "exit", "text": "done"})
			write.Encode(map[string]any{"id": order.ID, "kind": "done", "state": "ok"})
			read.Decode(&order)
		}()
		return a, nil
	}
	result := func() any { return ada.want(200, "GET", jobPath+"runs/get?run_id="+id, "").at("state", "result_state") }
	cancel := func() { ada.want(200, "POST", jobPath+"runs/cancel", `{"run_id":`+id+`}`) }
	if scenario == "waiting" || scenario == "inactive before" {
		want := "FAILED"
		if scenario == "waiting" {
			cancel()
			want = "CANCELED"
		} else {
			s.deactivate(s.mei)
		}
		if err := jobs.Hold(t.Context(), cells, run); err != nil {
			t.Fatal(err)
		}
		equal(t, "ended before start", s.count("SELECT count(*) FROM notifications WHERE event='jobs.on_failure'"), 1)
		equal(t, "never started", s.count("SELECT count(*) FROM notifications"), 1)
		equal(t, scenario, result(), want)
		return
	}
	done := make(chan error, 1)
	go func() { done <- jobs.Hold(t.Context(), cells, run) }()
	select {
	case <-began:
	case err := <-done:
		t.Fatalf("ended before Python: %v, %v", err, mei.want(200, "GET", jobPath+"runs/get?run_id="+id, "").body)
	}
	switch scenario {
	case "late success":
		// Both limits pass in the moment when the step ends well.
		mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{"timeout_seconds":3600}}`)
		s.exec(`CREATE FUNCTION late() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 UPDATE job_runs SET active_since=now()-interval '2 hours' WHERE id=NEW.run_id; RETURN NEW; END $$`)
		s.exec(`CREATE TRIGGER late AFTER UPDATE ON job_steps FOR EACH ROW WHEN (NEW.result='SUCCESS') EXECUTE FUNCTION late()`)
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		equal(t, scenario, result(), "SUCCESS")
		return
	case "deleted source":
		mei.want(200, "POST", wsCompat+"delete", `{"path":"`+path+`"}`)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		equal(t, scenario, result(), "FAILED")
		equal(t, "no retry", s.count("SELECT count(*) FROM job_steps"), 1)
		return
	case "run limit", "step limit", "retry timeout":
		if scenario == "run limit" {
			mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{"timeout_seconds":3600}}`)
			s.exec("UPDATE job_runs SET active_since=now()-interval '2 hours' WHERE id=$1", run)
		} else {
			s.exec("UPDATE job_steps SET started=now()-interval '2 hours' WHERE run_id=$1", run)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		want := "TIMEDOUT"
		if scenario == "retry timeout" {
			want = "SUCCESS"
			count := 6
			if last {
				count = 4
			}
			equal(t, "run and two tries", s.count("SELECT count(*) FROM notifications"), count)
			equal(t, "retry", s.count("SELECT count(*) FROM job_steps WHERE attempt=1 AND result='SUCCESS'"), 1)
		}
		equal(t, scenario, result(), want)
		equal(t, "one timeout", s.count("SELECT count(*) FROM job_steps WHERE result='TIMEDOUT'"), 1)
		return
	case "lost holder":
		s.exec("UPDATE job_runs SET holder='other',heartbeat=now()-interval '2 minutes' WHERE id=$1", run)
		close(release)
		<-done
		equal(t, "stale output", s.count("SELECT count(*) FROM job_results"), 0)
		equal(t, "stale finish", s.one("SELECT phase FROM job_steps WHERE run_id=$1", run), "RUNNING")
		if err := jobs.Hold(t.Context(), cells, run); err != nil {
			t.Fatal(err)
		}
		equal(t, "one start and one failure each", s.count("SELECT count(*) FROM notifications"), 4)
		equal(t, "unknown outcome", result(), "FAILED")
		return
	case "lost answer": // the step was marked, but the holder never heard of it
		s.exec("UPDATE job_steps SET phase='STARTING' WHERE run_id=$1 AND key='next'", run)
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		equal(t, scenario, result(), "SUCCESS")
		return
	case "inactive", "inactive between", "cancel", "starting":
		want := "FAILED"
		if scenario == "inactive" || scenario == "inactive between" {
			s.deactivate(s.mei)
		} else {
			cancel()
			want = "CANCELED"
		}
		if scenario == "inactive between" {
			close(release)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		equal(t, scenario, result(), want)
		return
	}
	if err := jobs.Hold(t.Context(), cells, run); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	cluster := s.one("SELECT cluster_id FROM clusters WHERE job_run=$1", id)
	for _, c := range []*client{ada, mei} {
		c.want(404, "GET", clusterPath+"get?cluster_id="+cluster, "")
		c.want(404, "POST", clusterPath+"edit", `{"cluster_id":"`+cluster+`",`+version+`}`)
		c.want(404, "POST", clusterPath+"update", `{"cluster_id":"`+cluster+`","update_mask":"cluster_name","cluster":{"cluster_name":"x"}}`)
		c.want(404, "GET", libraryPath+"cluster-status?cluster_id="+cluster, "")
		nb := "/datawell/1/notebooks/" + s.one("SELECT object_id FROM job_steps WHERE run_id=$1", run)
		c.want(404, "POST", nb+"/runs", `{"cluster_id":"`+cluster+`","cells":[{"cell":"a","language":"PYTHON","text":"1"}]}`)
		c.want(404, "POST", nb+"/restart", body(cluster))
		if list := c.want(200, "GET", clusterPath+"list", ""); strings.Contains(fmt.Sprint(list.body), cluster) {
			t.Error("the run's environment is in the list of clusters")
		}
		c.want(404, "GET", "/api/2.0/permissions/clusters/"+cluster, "")
		for _, op := range []string{"events", "start", "restart", "delete", "permanent-delete"} {
			c.want(404, "POST", clusterPath+op, body(cluster))
		}
	}
	mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{`+strings.ReplaceAll(definition, "old@example.com", "new@example.com")+`}}`)
	ada.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "# Databricks notebook source\nprint(2)", true))
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := mei.want(200, "GET", jobPath+"runs/get?run_id="+id, "")
	strict[compatible.JobsRun](got)
	equal(t, "both starts", s.count("SELECT count(*) FROM notifications WHERE address='old@example.com' AND event='jobs.on_start'"), 2)
	equal(t, "both ends", s.count("SELECT count(*) FROM notifications WHERE address='new@example.com' AND event='jobs.on_success'"), 2)
	equal(t, "snapshot", got.at("state", "result_state"), "SUCCESS")
	output := jobPath + "runs/get-output?run_id=" + number(got.at("tasks", 0, "run_id"))
	noam.want(404, "GET", output, "")
	for _, level := range []string{"CAN_VIEW", "CAN_MANAGE_RUN", "CAN_MANAGE"} {
		mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, fmt.Sprintf(`{"access_control_list":[{"user_name":"noam@example.com","permission_level":%q}]}`, level))
		out := noam.want(200, "GET", output, "")
		strict[compatible.JobsRunOutput](out)
		equal(t, "exit", out.at("notebook_output", "result"), "done")
	}
	ada.want(200, "GET", output, "")
	mei.want(200, "PUT", "/api/2.0/permissions/jobs/"+job, `{"access_control_list":[]}`)
	noam.want(404, "GET", output, "")
	next := start()
	n, _ := strconv.ParseInt(next, 10, 64)
	if err := jobs.Hold(t.Context(), cells, n); err != nil {
		t.Fatal(err)
	}
	equal(t, "changed notebook", mei.want(200, "GET", jobPath+"runs/get?run_id="+next, "").at("state", "result_state"), "FAILED")
}

// Leave exactly the rows that survive each point of a crash.
func TestRecoverJobStep(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	id := mei.job(`{` + steps(path) + `}`)
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	starts := 0
	cells.Dial = func(context.Context, string, string) (net.Conn, error) {
		starts++
		return nil, errors.New("no Python")
	}
	for _, c := range []struct {
		phase, result string
		output        bool
		want          string
		starts        int
	}{
		{"PENDING", "", false, "FAILED", 1},
		{"STARTING", "", false, "FAILED", 1},
		{"RUNNING", "", false, "FAILED", 0},
		{"RUNNING", "", true, "FAILED", 0},
		{"TERMINATED", "SUCCESS", true, "SUCCESS", 0},
	} {
		starts = 0
		run := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+id+`}`).at("run_id"))
		s.exec(`UPDATE job_runs r SET phase='RUNNING',holder='lost',heartbeat=now()-interval '2 minutes',settings=j.settings FROM jobs j WHERE r.job_id=j.job_id AND r.id=$1`, run)
		s.exec(`INSERT INTO job_steps(run_id,key,object_id,version,language,content,phase,result,ended)
 SELECT $1,task_key,object_id,version,'PYTHON',convert_to('{"cells":[{"cell_type":"code","source":["1"]}]}','UTF8'),$3,$4,CASE WHEN $4::text<>'' THEN now() END
 FROM job_sources WHERE job_id=$2`, run, id, c.phase, c.result)
		if c.output {
			s.exec(`INSERT INTO job_results(step,cell,data) SELECT id,0,'[]' FROM job_steps WHERE run_id=$1`, run)
		}
		n, _ := strconv.ParseInt(run, 10, 64)
		if err := jobs.Hold(t.Context(), cells, n); err != nil {
			t.Fatal(err)
		}
		equal(t, c.phase+" starts", starts, c.starts)
		equal(t, c.phase+" result", s.one("SELECT result FROM job_runs WHERE id=$1", run), c.want)
		equal(t, c.phase+" uncertain", s.one("SELECT uncertain::text FROM job_steps WHERE run_id=$1", run), strconv.FormatBool(c.phase == "RUNNING"))
	}
}

// A step before may have broken the environment, for example with too much memory.
func TestBrokenEnvironment(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	job := mei.job(`{` + steps(path) + `}`)
	run, _ := strconv.ParseInt(number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id")), 10, 64)
	s.exec("UPDATE job_runs SET holder='me' WHERE id=$1", run)
	c := &compute.Service{DB: s.db, Runner: p}
	person, _ := strconv.ParseInt(s.mei, 10, 64)
	get := func() string {
		t.Helper()
		id, err := c.JobCluster(t.Context(), person, run, "me", "", "small")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := get()
	equal(t, "the same one", get(), first)
	p.mu.Lock()
	for id, e := range p.env {
		e.State = "stopped"
		p.env[id] = e
	}
	p.mu.Unlock()
	next := get()
	if next == first || p.runs(first) || !p.runs(next) {
		t.Errorf("%s after %s", next, first)
	}
	if err := c.EndJob(t.Context(), run, "other"); err != nil || !p.runs(next) {
		t.Errorf("another holder ended it: %v", err)
	}
	if err := c.EndJob(t.Context(), run, "me"); err != nil || p.runs(next) {
		t.Errorf("it still runs: %v", err)
	}
	last := get()
	if err := c.Tidy(t.Context()); err != nil || !p.runs(last) {
		t.Errorf("tidying ended what is needed: %v", err)
	}
	mei.want(200, "POST", jobPath+"delete", `{"job_id":`+job+`}`)
	if err := c.Tidy(t.Context()); err != nil || p.runs(last) {
		t.Errorf("it outlived its job: %v", err)
	}
}

func TestRunsThatWait(t *testing.T) {
	t.Parallel()
	s, p, _, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	job := mei.job(`{"queue":{"enabled":true},` + steps(path) + `}`)
	var ids []string
	for range 3 {
		ids = append(ids, number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id")))
	}
	s.exec("UPDATE job_runs SET ended=now(),phase='TERMINATED',result='SUCCESS' WHERE id=$1", ids[0])
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	cells.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no Python") }
	hold := func(i int) {
		t.Helper()
		id, _ := strconv.ParseInt(ids[i], 10, 64)
		if err := jobs.Hold(t.Context(), cells, id); err != nil {
			t.Fatal(err)
		}
	}
	state := func(i int) any {
		got := mei.want(200, "GET", jobPath+"runs/get?run_id="+ids[i], "")
		strict[compatible.JobsRun](got)
		return got.at("status", "state")
	}
	hold(2)
	equal(t, "the last one waits for the one before it", state(2), "QUEUED")
	hold(1)
	equal(t, "the first one that waited", state(1), "TERMINATED")
	hold(2)
	equal(t, "then the last", state(2), "TERMINATED")

	// Nobody learns which runs exist.
	hidden := noam.want(404, "POST", jobPath+"runs/cancel", `{"run_id":`+ids[0]+`}`)
	none := noam.want(404, "POST", jobPath+"runs/cancel", `{"run_id":999999}`)
	equal(t, "the same answer", hidden.at("message"), none.at("message"))
	for _, v := range []string{"{{job.secret}}", "{{job.parameters.none}}"} {
		mei.want(400, "POST", jobPath+"run-now", `{"job_id":`+job+`,"notebook_params":{"a":"`+v+`"}}`)
	}
}

// What someone wrote for another purpose must not run because of where it is now.
func TestWhichNotebookRuns(t *testing.T) {
	t.Parallel()
	s, p, ada, mei, _ := newComputeSite(t)
	const path, other = "/Users/mei@example.com/load", "/Users/mei@example.com/other"
	mei.notebook(path)
	job := mei.job(`{` + steps(path) + `}`)
	source := s.one("SELECT object_id FROM job_sources WHERE job_id=$1", job)
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	starts := 0
	cells.Dial = func(context.Context, string, string) (net.Conn, error) { starts++; return nil, errors.New("no Python") }
	try := func(what string, want int) {
		t.Helper()
		starts = 0
		id, _ := strconv.ParseInt(number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id")), 10, 64)
		if err := jobs.Hold(t.Context(), cells, id); err != nil {
			t.Fatal(err)
		}
		equal(t, what, starts, want)
	}
	code := func(n string) string { return "# Databricks notebook source\nprint(" + n + ")" }
	try("as it was saved", 1)
	mei.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", code("2"), true))
	try("changed by its account", 1)
	ada.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", code("3"), true))
	try("changed by an administrator", 0)
	mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{`+steps(path)+`}}`)
	try("confirmed", 1)
	mei.notebook(other)
	moved := s.one("SELECT object_id::text FROM workspace_objects WHERE name='other'")
	ada.want(200, "POST", wsNative+"objects/"+source+"/move", `{"destinationPath":"/Shared/away"}`)
	ada.want(200, "POST", wsNative+"objects/"+moved+"/move", `{"destinationPath":"`+path+`"}`)
	try("another one of the same account, moved there", 0)
}

func TestRepairNotebook(t *testing.T) {
	t.Parallel()
	s, p, ada, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/mend"
	mei.notebook(path)
	job := mei.job(`{"email_notifications":{"on_start":["a@example.com"],"on_success":["a@example.com"],"on_failure":["a@example.com"]},"parameters":[{"name":"day","default":"today"}],` + steps(path) + `}`)
	id := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`,"notebook_params":{"keep":"yes"},"idempotency_token":"mend"}`).at("run_id"))
	run, _ := strconv.ParseInt(id, 10, 64)
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	cells.Dial = func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			read, write := json.NewDecoder(b), json.NewEncoder(b)
			var cell notebooks.Cell
			if read.Decode(&cell) != nil {
				return
			}
			write.Encode(map[string]string{"kind": "ready"})
			if read.Decode(&cell) != nil {
				return
			}
			state := "failed"
			if strings.Contains(cell.Text, "mended") {
				state = "ok"
				if cell.Parameters["keep"] != "yes" || cell.Parameters["day"] != "tomorrow" || cell.Parameters["extra"] != "new" {
					t.Errorf("parameters %v", cell.Parameters)
				}
			}
			write.Encode(map[string]any{"id": cell.ID, "kind": "done", "state": state})
			read.Decode(&cell)
		}()
		return a, nil
	}
	hold := func() {
		t.Helper()
		if err := jobs.Hold(t.Context(), cells, run); err != nil {
			t.Fatal(err)
		}
	}
	get := func() reply { return mei.want(200, "GET", jobPath+"runs/get?run_id="+id, "") }
	hold()
	first := get()
	equal(t, "before repair", first.at("state", "result_state"), "FAILED")
	old := number(first.at("tasks", 0, "run_id"))
	ada.want(200, "POST", wsCompat+"import", importJSON(path, "SOURCE", "PYTHON", "# Databricks notebook source\nprint('mended')", true))
	const repair = jobPath + "runs/repair"
	body := `{"run_id":` + id + `,"rerun_all_failed_tasks":true`
	mei.want(400, "POST", repair, body+`,"python_params":[]}`)
	mei.want(200, "POST", repair, body+`,"job_parameters":{"day":"tomorrow"}}`)
	equal(t, "not confirmed", get().at("state", "result_state"), "FAILED")
	equal(t, "old attempt", number(get().at("tasks", 0, "run_id")), old)
	mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{`+steps(path)+`}}`)
	mei.want(400, "POST", repair, body+`}`)
	mei.want(400, "POST", repair, body+`,"latest_repair_id":42}`)
	mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE_RUN"}]}`)
	status := make(chan int, 2)
	for range 2 {
		go func() {
			code, err := noam.send("POST", repair, body+`,"latest_repair_id":1,"notebook_params":{"extra":"new"}}`)
			if err != nil {
				t.Error(err)
			}
			status <- code
		}()
	}
	a, b := <-status, <-status
	if min(a, b) != 200 || max(a, b) != 400 {
		t.Fatalf("competing repairs %d %d", a, b)
	}
	hold()
	got := get()
	strict[compatible.JobsRun](got)
	equal(t, "two starts, two failures and one success", s.count("SELECT count(*) FROM notifications"), 5)
	equal(t, "mended", got.at("state", "result_state"), "SUCCESS")
	equal(t, "original", got.at("repair_history", 0, "type"), "ORIGINAL")
	equal(t, "repair", got.at("repair_history", 2, "type"), "REPAIR")
	equal(t, "old failure", mei.want(200, "GET", jobPath+"runs/get-output?run_id="+old, "").at("metadata", "state", "result_state"), "FAILED")
	equal(t, "token", number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`,"idempotency_token":"mend"}`).at("run_id")), id)
	s.exec("UPDATE jobs SET run_as=$1 WHERE job_id=$2", s.ada, job)
	mei.want(400, "POST", repair, `{"run_id":`+id+`,"latest_repair_id":2,"rerun_tasks":["first"]}`)
}

// The finish and the waiting row either both committed or neither did.
func TestRecoverJobRetry(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/retry"
	mei.notebook(path)
	job := mei.job(`{"timeout_seconds":3600,` + strings.Replace(steps(path), `"task_key"`, `"max_retries":1,"task_key"`, 1) + `}`)
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	starts := 0
	cells.Dial = func(context.Context, string, string) (net.Conn, error) { starts++; return nil, errors.New("no Python") }
	for _, c := range []struct {
		point, want string
		starts      int
	}{
		{"before commit", "FAILED", 0}, {"lost answer", "FAILED", 1}, {"starting", "FAILED", 1}, {"running", "FAILED", 0}, {"expired", "TIMEDOUT", 0}, {"cancelled", "CANCELED", 0},
	} {
		starts = 0
		id := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
		run, _ := strconv.ParseInt(id, 10, 64)
		s.exec(`UPDATE job_runs r SET phase='RUNNING',holder='lost',active_since=now(),heartbeat=now()-interval '2 minutes',settings=j.settings FROM jobs j WHERE r.job_id=j.job_id AND r.id=$1`, run)
		s.exec(`INSERT INTO job_steps(run_id,key,object_id,version,language,content,phase)
 SELECT $1,task_key,object_id,version,'PYTHON',convert_to('{"cells":[{"cell_type":"code","source":["1"]}]}','UTF8'),'RUNNING' FROM job_sources WHERE job_id=$2`, run, job)
		if c.point != "before commit" {
			s.exec("UPDATE job_steps SET phase='TERMINATED',ended=now(),result='FAILED' WHERE run_id=$1", run)
			s.exec(`INSERT INTO job_steps(run_id,key,object_id,version,language,content,phase,attempt,ready_at)
 SELECT run_id,key,object_id,version,language,content,'WAITING_FOR_RETRY',1,now()+interval '1 day' FROM job_steps WHERE run_id=$1`, run)
			got := mei.want(200, "GET", jobPath+"runs/get?run_id="+id, "")
			equal(t, "waiting", got.at("tasks", 0, "status", "state"), "WAITING")
			switch c.point {
			case "expired":
				s.exec("UPDATE job_runs SET active_since=now()-interval '2 hours' WHERE id=$1", run)
			case "cancelled":
				mei.want(200, "POST", jobPath+"runs/cancel", `{"run_id":`+id+`}`)
			case "starting", "running":
				s.exec("UPDATE job_steps SET phase=$2,ready_at=now() WHERE run_id=$1 AND attempt=1", run, strings.ToUpper(c.point))
			default:
				s.exec("UPDATE job_steps SET ready_at=now() WHERE run_id=$1 AND attempt=1", run)
			}
		}
		if err := jobs.Hold(t.Context(), cells, run); err != nil {
			t.Fatal(err)
		}
		equal(t, c.point, starts, c.starts)
		equal(t, c.point, s.one("SELECT result FROM job_runs WHERE id=$1", run), c.want)
		count := "2"
		if c.point == "before commit" {
			count = "1"
		}
		equal(t, c.point, s.one("SELECT count(*)::text FROM job_steps WHERE run_id=$1", run), count)
	}
}

// Python that doesn't stop could still write, also when someone repairs the run.
func TestRepairInCluster(t *testing.T) {
	t.Parallel()
	s, p, _, mei, _ := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	cluster := mei.cluster("")
	job := mei.job(`{"tasks":[{"task_key":"first","existing_cluster_id":"` + cluster + `","notebook_task":{"notebook_path":"` + path + `"}}]}`)
	id := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
	run, _ := strconv.ParseInt(id, 10, 64)
	cells := &notebooks.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	began, starts := make(chan struct{}, 3), 0
	cells.Dial = func(context.Context, string, string) (net.Conn, error) {
		starts++
		first := starts == 1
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
			if !first {
				write.Encode(map[string]any{"id": order.ID, "kind": "done", "state": "ok"})
			}
			read.Decode(&order)
		}()
		return a, nil
	}
	done := make(chan error, 1)
	go func() { done <- jobs.Hold(t.Context(), cells, run) }()
	select {
	case <-began:
	case err := <-done:
		t.Fatalf("ended before Python: %v, %v", err, mei.want(200, "GET", jobPath+"runs/get?run_id="+id, "").body)
	}
	mei.want(200, "POST", jobPath+"runs/cancel", `{"run_id":`+id+`}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"FAILED", "FAILED", "SUCCESS"} {
		if want == "SUCCESS" {
			mei.want(200, "POST", clusterPath+"restart", body(cluster))
		}
		mei.want(200, "POST", jobPath+"runs/repair", fmt.Sprintf(`{"run_id":%s,"rerun_tasks":["first"],"latest_repair_id":%d}`, id, i))
		if err := jobs.Hold(t.Context(), cells, run); err != nil {
			t.Fatal(err)
		}
		equal(t, "after repair", s.one("SELECT result FROM job_runs WHERE id=$1", run), want)
	}
	equal(t, "times that Python started", starts, 2)
}

func TestRunMessageHistory(t *testing.T) {
	t.Parallel()
	s, _, _, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	id := s.one(`INSERT INTO notification_destinations(name,type,addresses) VALUES ('Team','EMAIL','{hidden@example.com,other@example.com}') RETURNING destination_id::text`)
	job := mei.job(`{"max_concurrent_runs":0,"webhook_notifications":{"on_failure":[{"id":"` + id + `"}]},"email_notifications":{"on_failure":["direct@example.com","hidden@example.com"]},` + steps(path) + `}`)
	start := func() string {
		run := number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id"))
		return "/datawell/1/jobs/runs/" + run + "/messages"
	}
	url := start()
	noam.want(404, "GET", url, "")
	mei.want(404, "GET", "/datawell/1/jobs/runs/999999/messages", "")
	// Naming an address mustn't show whether it is in a destination.
	look := func(when, want string) {
		t.Helper()
		var got []string
		for _, m := range mei.want(200, "GET", url, "").at("messages").([]any) {
			m := m.(map[string]any)
			got = append(got, fmt.Sprint(m["address"], "/", m["destination"], " ", m["status"]))
		}
		equal(t, when, strings.Join(got, ", "), want)
	}
	look("new", "/Team waiting, direct@example.com/ waiting, hidden@example.com/ waiting")
	s.exec("UPDATE notifications SET done_at=now(),problem=CASE WHEN address LIKE 'other%' THEN 'failed' ELSE '' END")
	look("one failed", "/Team failed, direct@example.com/ sent, hidden@example.com/ sent")
	s.exec("DELETE FROM notification_destinations")
	got := mei.want(200, "GET", start(), "")
	equal(t, "gone", len(got.at("messages").([]any)), 2)
	s.exec("ALTER TABLE notifications ADD CONSTRAINT reject_messages CHECK (false) NOT VALID")
	got = mei.want(200, "GET", start(), "")
	equal(t, "queue error", got.at("messages", 0, "status"), "unqueued")
	s.exec("ALTER TABLE notifications DROP CONSTRAINT reject_messages")
	s.exec(`INSERT INTO notifications(address,direct,event,job_id,run_id,job_name,happened_at,run_path,job_path)
 SELECT 'a@example.com',true,'jobs.on_failure',0,0,'x',now(),'','' FROM generate_series(1,10000)`)
	got = mei.want(200, "GET", start(), "")
	equal(t, "full", got.at("messages", 0, "status"), "unqueued")
	equal(t, "address", got.at("messages", 0, "address"), "direct@example.com")
}

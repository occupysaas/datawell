package server

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/occupysaas/datawell/internal/jobs"
)

func TestLate(t *testing.T) {
	t.Parallel()
	s, _, _, mei, noam := newComputeSite(t)
	const path = "/Users/mei@example.com/load"
	mei.notebook(path)
	const limit = `"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":3600}]},"email_notifications":{"on_duration_warning_threshold_exceeded":["%s@example.com"]},`
	job := mei.job(`{"queue":{"enabled":true},` + fmt.Sprintf(limit, "run") + strings.Replace(steps(path), `"task_key"`, fmt.Sprintf(limit, "step")+`"task_key"`, 1) + `}`)
	var runs []string
	for range 4 { // one that goes on, one that waits, one that isn't late, and one that has ended
		runs = append(runs, number(mei.want(200, "POST", jobPath+"run-now", `{"job_id":`+job+`}`).at("run_id")))
	}
	look := func(when string, want ...string) {
		t.Helper()
		var servers sync.WaitGroup
		for range 3 {
			servers.Go(func() {
				if err := jobs.Late(t.Context(), s.db); err != nil {
					t.Error(err)
				}
			})
		}
		servers.Wait()
		for i, run := range runs {
			equal(t, when+", run "+strconv.Itoa(i), s.one("SELECT coalesce(string_agg(split_part(address::text,'@',1)||' '||step,',' ORDER BY happened_at),'') FROM notifications WHERE run_id=$1 AND event='jobs.on_duration_warning_threshold_exceeded'", run), want[i])
		}
	}
	step := func(run string) {
		s.exec("INSERT INTO job_steps(run_id,key,object_id,version,language,content,phase,started) SELECT $1,'first','x',1,'PYTHON','','RUNNING',now() FROM job_runs WHERE id=$1", run)
	}
	step(runs[0])
	step(runs[3])
	s.exec("UPDATE job_runs SET started=now()-interval '59 minutes'")
	look("in time", "", "", "", "")
	s.exec("UPDATE job_runs SET started=now()-interval '61 minutes' WHERE id<>$1", runs[2])
	s.exec("UPDATE job_runs SET ended=now() WHERE id=$1", runs[3])
	look("late", "run ", "run ", "", "")
	s.exec("UPDATE job_steps SET started=now()-interval '61 minutes'")
	look("with a late step", "run ,step first", "run ", "", "")
	look("once more", "run ,step first", "run ", "", "")
	equal(t, "still goes on", s.one("SELECT (ended IS NULL AND NOT cancelled)::text FROM job_runs WHERE id=$1", runs[0]), "true")
	// A repair counts anew.
	s.exec("UPDATE job_steps SET ended=now(),phase='TERMINATED',result='FAILED' WHERE run_id=$1", runs[0])
	s.exec("UPDATE job_runs SET ended=now(),phase='TERMINATED',result='FAILED',settings=(SELECT settings FROM jobs WHERE job_id=$2) WHERE id=$1", runs[0], job)
	mei.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{"max_concurrent_runs":9}}`)
	mei.want(200, "POST", jobPath+"runs/repair", `{"run_id":`+runs[0]+`,"rerun_all_failed_tasks":true}`)
	look("repaired", "run ,step first", "run ", "", "")
	s.exec("UPDATE job_runs SET repaired_at=now()-interval '2 hours' WHERE id=$1", runs[0])
	look("repaired and late", "run ,step first,run ", "run ", "", "")

	// Whoever manages the job may change the limit, as the messages.
	mei.want(200, "PATCH", "/api/2.0/permissions/jobs/"+job, `{"access_control_list":[{"user_name":"noam@example.com","permission_level":"CAN_MANAGE"}]}`)
	noam.want(200, "POST", jobPath+"update", `{"job_id":`+job+`,"new_settings":{"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":60}]}}}`)
	look("with a shorter limit", "run ,step first,run ", "run ", "run ", "")
	id := number(mei.want(200, "POST", jobPath+"runs/submit", `{`+fmt.Sprintf(limit, "once")+steps(path)+`}`).at("run_id"))
	s.exec("UPDATE job_runs SET started=now()-interval '2 hours' WHERE id=$1", id)
	runs = []string{id}
	look("submitted", "once ")
}

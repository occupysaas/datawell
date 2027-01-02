package jobs

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const nb = `"notebook_task":{"notebook_path":"/Shared/a"}`

func parse(t *testing.T, raw string) (s settings, err error) {
	t.Helper()
	if err = strict([]byte(raw), &s); err == nil {
		err = s.check()
	}
	return s, err
}

func TestWhatAJobCanSay(t *testing.T) {
	for _, ok := range []string{
		`{"tasks":[{"task_key":"a",` + nb + `}]}`,
		`{"format":"MULTI_TASK","max_concurrent_runs":0,"tasks":[{"task_key":"a",` + nb + `},{"task_key":"b","depends_on":[{"task_key":"a"}],"run_if":"ALL_DONE",` + nb + `}]}`,
		`{"parameters":[{"name":"day","default":""}],"tasks":[{"task_key":"a","spark_python_task":{"python_file":"/a.py","parameters":["{{job.parameters.day}}","{{job.run_id}}"]}}]}`,
		`{"job_clusters":[{"job_cluster_key":"c","new_cluster":{"spark_version":"4.3.x-scala2.13","node_type_id":"medium","num_workers":0}}],"tasks":[{"task_key":"a","job_cluster_key":"c",` + nb + `}]}`,
	} {
		if _, err := parse(t, ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	size := func(name, node string) string {
		return `{"task_key":"` + name + `","new_cluster":{"spark_version":"4.3.x-scala2.13","node_type_id":"` + node + `"},` + nb + `}`
	}
	task := func(more string) string { return `{"tasks":[{"task_key":"a",` + more + `}]}` }
	for raw, says := range map[string]string{
		task(nb + `,"notification_settings":{"other":true}`): "other",
		`{}`: "at least one task",
		`{"parameters":[{"name":"a","default":"{{job.start_time}}"}]}`:                                                                  "fills in nothing",
		`{"schedule":{"quartz_cron_expression":"0 0 0 * * *","timezone_id":"UTC"}}`:                                                     "must be ?",
		`{"schedule":{"quartz_cron_expression":"0 0 0 * * ?"}}`:                                                                         "time zone",
		`{"schedule":{"quartz_cron_expression":"0 0 0 * * ?","timezone_id":"UTC","pause_status":"paused"}}`:                             "pause_status",
		`{"schedule":{"quartz_cron_expression":"0 0 0 * * ?","timezone_id":"UTC","sql_condition":{}}}`:                                  "sql_condition",
		`{"schedule":{"quartz_cron_expression":"0 0 0 * * ?","timezone_id":"UTC"},"trigger":{"periodic":{"interval":1,"unit":"DAYS"}}}`: "only one of",
		`{"trigger":{}}`:                                                           "needs periodic",
		`{"trigger":{"file_arrival":{}}}`:                                          "file_arrival",
		`{"trigger":{"periodic":{"interval":0,"unit":"DAYS"}}}`:                    "interval",
		`{"trigger":{"periodic":{"interval":367,"unit":"DAYS"}}}`:                  "interval",
		`{"trigger":{"periodic":{"interval":9223372036854775807,"unit":"WEEKS"}}}`: "interval",
		`{"trigger":{"periodic":{"interval":16000,"unit":"WEEKS"}}}`:               "interval", // longer than a time.Duration
		`{"trigger":{"periodic":{"interval":30501,"unit":"WEEKS"}}}`:               "interval",
		`{"trigger":{"periodic":{"interval":1,"unit":"SECONDS"}}}`:                 "unit",
		`{"continuous":{}}`: "continuous",
		`{"triggers":[]}`:   "triggers",
		`{"health":{"rules":[{"metric":"STREAMING_BACKLOG_BYTES","op":"GREATER_THAN","value":9}]}}`:                                                              "RUN_DURATION_SECONDS",
		`{"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"LESS_THAN","value":9}]}}`:                                                                    "GREATER_THAN",
		`{"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":0}]}}`:                                                                 "between 1",
		`{"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":9},{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":8}]}}`: "one rule",
		task(nb + `,"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":-1}]}`):                                                      "between 1",
		`{"git_source":{}}`:           "git_source",
		`{"name":"a","name":"b"}`:     "twice",
		`{"name":"a","Name":"b"}`:     "support Name",
		task(nb + `,"Max_Retries":1`): "support Max_Retries",
		`{"tasks":7}`:                 "tasks",
		`{"tasks":[]} {}`:             "not valid JSON",
		task(nb + `,"max":1`):         "max",
		task(`"run_if":"ALL_DONE"`):   "needs one of",
		task(nb + `,"spark_python_task":{"python_file":"/a.py"}`):                                                                             "needs one of",
		task(nb + `,"max_retries":-1`):                                                                                                        "max_retries",
		task(nb + `,"timeout_seconds":-1`):                                                                                                    "timeout_seconds",
		task(nb + `,"run_if":"SOMETIMES"`):                                                                                                    "run_if",
		task(nb + `,"depends_on":[{"task_key":"a"}]`):                                                                                         "circle",
		task(nb + `,"depends_on":[{"task_key":"z"}]`):                                                                                         "isn't a task",
		task(nb + `,"depends_on":[{"task_key":"z","outcome":"true"}]`):                                                                        "outcome",
		task(nb + `,"job_cluster_key":"c"`):                                                                                                   "job_cluster_key",
		task(nb + `,"libraries":[{"jar":"/a.jar"}]`):                                                                                          "jar",
		task(nb + `,"existing_cluster_id":"c","new_cluster":{"spark_version":"4.3.x-scala2.13"}`):                                             "only one of",
		task(nb + `,"new_cluster":{"spark_version":"4.3.x-scala2.13","num_workers":2}`):                                                       "one machine",
		task(nb + `,"new_cluster":{"spark_version":"4.3.x-scala2.13","single_user_name":"a@b.cc"}`):                                           "single_user_name",
		task(`"notebook_task":{"notebook_path":"/a","source":"GIT"}`):                                                                         "WORKSPACE",
		task(`"notebook_task":{"notebook_path":"/a","base_parameters":{"x":"{{job.parameters.y}}"}}`):                                         "no parameter y",
		task(`"notebook_task":{"notebook_path":"/a","base_parameters":{"x":"{{secrets/a/b}}"}}`):                                              "fill in",
		task(`"sql_task":{"warehouse_id":"w"}`):                                                                                               "query or file",
		task(`"sql_task":{"query":{"query_id":"q"}}`):                                                                                         "warehouse_id",
		task(`"sql_task":{"warehouse_id":"w","query":{"query_id":"q"}},"existing_cluster_id":"c"`):                                            "no cluster",
		`{"tasks":[` + size("a", "small") + `,` + size("b", "large") + `]}`:                                                                   "share one environment",
		`{"tasks":[{"task_key":"a",` + nb + `},{"task_key":"a",` + nb + `}]}`:                                                                 "two tasks",
		`{"run_as":{"group_name":"everyone"}}`:                                                                                                "group_name",
		`{"tasks":[{"task_key":"a","depends_on":[{"task_key":"b"}],` + nb + `},{"task_key":"b","depends_on":[{"task_key":"a"}],` + nb + `}]}`: "circle",
	} {
		if _, err := parse(t, raw); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s gives %v, want something about %q", raw, err, says)
		}
	}
	many := make([]string, mostTasks+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"task_key":"t%d",%s}`, i, nb)
	}
	if _, err := parse(t, `{"tasks":[`+strings.Join(many, ",")+`]}`); err == nil {
		t.Error("takes too many tasks")
	}
}

func TestEmptyFieldsOfAClusterGo(t *testing.T) {
	s, err := parse(t, `{"tasks":[{"task_key":"a","new_cluster":{"spark_version":"4.3.x-scala2.13","num_workers":false},`+nb+`}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := s.Tasks[0].NewCluster["num_workers"]; kept || len(s.Tasks[0].NewCluster) != 1 {
		t.Errorf("keeps %v", s.Tasks[0].NewCluster)
	}
}

func TestMerge(t *testing.T) {
	now, err := parse(t, `{"name":"n","description":"d","timeout_seconds":5,"tasks":[{"task_key":"a",`+nb+`},{"task_key":"b","max_retries":2,`+nb+`}]}`)
	if err != nil {
		t.Fatal(err)
	}
	change := func(changes string, remove ...string) (settings, error) {
		var all map[string]json.RawMessage
		if err := json.Unmarshal([]byte(changes), &all); err != nil {
			t.Fatal(err)
		}
		return merge(now, all, remove)
	}
	got, err := change(`{"name":"m","tasks":[{"task_key":"c",`+nb+`},{"task_key":"b",`+nb+`}]}`, "description", "tasks/a")
	if err != nil || got.Name != "m" || got.Description != "" || got.TimeoutSeconds != 5 || len(got.Tasks) != 2 ||
		got.Tasks[0].Key != "b" || got.Tasks[0].MaxRetries != 0 || got.Tasks[1].Key != "c" {
		t.Errorf("gives %+v, %v", got, err)
	}
	for _, wrong := range []string{`{"tasks":[{"task_key":"c"},{"task_key":"c"}]}`, `{"tasks":[{}]}`, `{"tasks":{}}`, `{"continuous":{}}`} {
		if _, err := change(wrong); err == nil {
			t.Errorf("takes %s", wrong)
		}
	}
	for _, wrong := range []string{"tasks/a/notebook_task", "tasks/", "parameters/x", "continuous", "Name"} {
		if _, err := change(`{}`, wrong); err == nil {
			t.Errorf("removes %s", wrong)
		}
	}
}

// What others may change must never be part of what the job does.
func TestWorkIsWhatRuns(t *testing.T) {
	const first = `{"tasks":[{"task_key":"a",` + nb + `}]}`
	s, err := parse(t, first)
	if err != nil {
		t.Fatal(err)
	}
	for _, same := range []string{
		`{"name":"x","description":"y","tags":{"a":"b"},"max_concurrent_runs":1,"format":"MULTI_TASK","email_notifications":{"on_failure":["a@example.com"]},"tasks":[{"task_key":"a","description":"z","notification_settings":{"alert_on_last_attempt":true},` + nb + `}]}`,
		`{"schedule":{"quartz_cron_expression":"0 0 0 * * ?","timezone_id":"UTC"},"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":9}]},"tasks":[{"task_key":"a","health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":9}]},` + nb + `}]}`,
	} {
		if other, err := parse(t, same); err != nil || other.work() != s.work() {
			t.Errorf("%s does something else: %v", same, err)
		}
	}
	for _, more := range []string{`"timeout_seconds":1,`, `"max_concurrent_runs":2,`, `"queue":{"enabled":true},`, `"parameters":[{"name":"a","default":"b"}],`} {
		if other, err := parse(t, "{"+more+first[1:]); err != nil || other.work() == s.work() {
			t.Errorf("%s does the same: %v", more, err)
		}
	}
}

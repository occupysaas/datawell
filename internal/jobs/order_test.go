package jobs

import "testing"

func TestConditions(t *testing.T) {
	for _, c := range []struct {
		states []string
		want   string
	}{
		{nil, "111111"}, {[]string{"EXCLUDED"}, "000000"},
		{[]string{"SUCCESS"}, "111100"}, {[]string{"FAILED"}, "010011"},
		{[]string{"SUCCESS", "FAILED"}, "010101"},
		{[]string{"CANCELED", "EXCLUDED"}, "010011"},
		{[]string{"SUCCESS", "UPSTREAM_FAILED"}, "111100"},
		{[]string{"TIMEDOUT", "SUCCESS", "EXCLUDED"}, "010101"},
	} {
		for i, o := range orders {
			if condition(o, c.states) != (c.want[i] == '1') {
				t.Errorf("%s %v", o, c.states)
			}
		}
	}
}

func TestFillOnce(t *testing.T) {
	r := run{id: 8, inputs: inputs{Job: 7, Parameters: map[string]string{"a": "{{task.name}}"}, Notebook: map[string]string{"b": "changed"}}}
	got := r.parameters(task{Key: "first", Notebook: &notebookTask{Parameters: map[string]string{"a": "base", "b": "base", "c": "{{job.id}}/{{job.run_id}}/{{task.name}}/{{job.parameters.a}}"}}})
	if got["a"] != "{{task.name}}" || got["b"] != "changed" || got["c"] != "7/8/first/{{task.name}}" {
		t.Fatal(got)
	}
}

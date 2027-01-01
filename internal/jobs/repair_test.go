package jobs

import (
	"maps"
	"testing"
)

func TestRetry(t *testing.T) {
	for _, result := range []string{"SUCCESS", "FAILED", "TIMEDOUT", "CANCELED", "UPSTREAM_FAILED", "UPSTREAM_CANCELED", "EXCLUDED"} {
		for _, timeout := range []bool{false, true} {
			d := task{MaxRetries: 1, RetryOnTimeout: timeout}
			want := result == "FAILED" || timeout && result == "TIMEDOUT"
			if d.retry(result, 0) != want || d.retry(result, 1) {
				t.Errorf("%s, retry_on_timeout=%v", result, timeout)
			}
		}
	}
}

func TestRepairDiamond(t *testing.T) {
	tasks := []task{
		{Key: "end", DependsOn: []dependency{{Key: "left"}, {Key: "right"}}},
		{Key: "left", DependsOn: []dependency{{Key: "root"}}},
		{Key: "right", DependsOn: []dependency{{Key: "root"}}},
		{Key: "root"}, {Key: "other"},
	}
	items := []step{{Key: "end", record: record{Result: "EXCLUDED"}}, {Key: "left", record: record{Result: "SUCCESS"}}, {Key: "right", record: record{Result: "UPSTREAM_FAILED"}}, {Key: "root"}, {Key: "other", record: record{Result: "EXCLUDED"}}}
	for _, result := range []string{"FAILED", "TIMEDOUT", "CANCELED", "SUCCESS"} {
		items[3].Result = result
		for _, q := range []repairRequest{{All: true}, {Tasks: []string{"root"}}, {Tasks: []string{"root"}, Dependent: true}} {
			got, err := q.choose(tasks, items)
			if q.All && result == "SUCCESS" {
				if err == nil {
					t.Fatal("nothing failed")
				}
				continue
			}
			want := map[string]bool{"root": true, "end": true, "right": true}
			if q.Dependent {
				want["left"] = true
			}
			if err != nil || !maps.Equal(got, want) {
				t.Errorf("%s %+v: %v %v", result, q, got, err)
			}
		}
	}
}

func TestRepairChain(t *testing.T) {
	tasks := []task{{Key: "a"}, {Key: "b", DependsOn: []dependency{{Key: "a"}}}, {Key: "c", DependsOn: []dependency{{Key: "b"}}}}
	items := []step{{Key: "a", record: record{Result: "CANCELED"}}, {Key: "b", record: record{Result: "UPSTREAM_CANCELED"}}, {Key: "c", record: record{Result: "EXCLUDED"}}}
	for _, q := range []repairRequest{{}, {All: true, Tasks: []string{"a"}}, {Tasks: []string{"missing"}}} {
		if _, err := q.choose(tasks, items); err == nil {
			t.Errorf("accepted %+v", q)
		}
	}
	got, err := (repairRequest{All: true}).choose(tasks, items)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
}

func TestWaitingForRetry(t *testing.T) {
	a := (step{record: record{Phase: "WAITING_FOR_RETRY"}, Attempt: 1}).answer()
	if a["state"].(map[string]any)["life_cycle_state"] != "WAITING_FOR_RETRY" || a["status"].(map[string]any)["state"] != "WAITING" {
		t.Fatal(a)
	}
}

package jobs

import (
	"testing"

	"github.com/occupysaas/datawell/internal/notifications"
)

func TestRunMessages(t *testing.T) {
	e := &emails{OnStart: []string{"start"}, OnSuccess: []string{"success"}, OnFailure: []string{"failure"}}
	w := &webhooks{OnFailure: []webhook{{ID: "team"}}}
	for _, key := range []string{"", "load"} {
		for _, q := range []quiet{{}, {NoCanceled: true}, {NoSkipped: true}, {NoSkipped: true, NoCanceled: true}} {
			s := settings{EmailNotifications: e, WebhookNotifications: w, NotificationSettings: &q}
			if key != "" {
				s = settings{Tasks: []task{{Key: key, EmailNotifications: e, WebhookNotifications: w, NotificationSettings: &q}}}
			}
			for _, result := range []string{"", "SUCCESS", "FAILED", "TIMEDOUT", "SUCCESS_WITH_FAILURES", "CANCELED", "EXCLUDED", "UPSTREAM_FAILED", "UPSTREAM_CANCELED", "MAXIMUM_CONCURRENT_RUNS_REACHED"} {
				event, to := s.recipients(key, result, 0, false)
				want, count := notifications.Failed, 2
				switch result {
				case "":
					want, count = notifications.Started, 1
				case "SUCCESS":
					want, count = notifications.Succeeded, 1
				case "CANCELED":
					if q.NoCanceled {
						count = 0
					}
				case "EXCLUDED", "UPSTREAM_FAILED", "UPSTREAM_CANCELED", "MAXIMUM_CONCURRENT_RUNS_REACHED":
					if q.NoSkipped {
						count = 0
					}
				}
				if event != want || len(to.Emails)+len(to.Destinations) != count {
					t.Errorf("%q %s %+v: got %s %+v, want %s and %d messages", key, result, q, event, to, want, count)
				}
			}
		}
	}
	for _, last := range []bool{false, true} {
		s := settings{Tasks: []task{{Key: "load", EmailNotifications: e, NotificationSettings: &quiet{LastOnly: last}}}}
		for _, end := range []string{"SUCCESS", "FAILED"} {
			var got []string
			for i, result := range []string{"", "FAILED", "", end} {
				_, to := s.recipients("load", result, i/2, i == 1)
				got = append(got, to.Emails...)
			}
			want := 4
			if last {
				want = 2
			}
			if len(got) != want || got[0] != "start" || got[len(got)-1] == "start" {
				t.Errorf("last=%v: %v", last, got)
			}
		}
	}
	// The older setting is only about email.
	old := settings{EmailNotifications: &emails{OnFailure: []string{"failure"}, NoSkipped: true}, WebhookNotifications: w}
	if _, to := old.recipients("", "MAXIMUM_CONCURRENT_RUNS_REACHED", 0, false); len(to.Emails) != 0 || len(to.Destinations) != 1 {
		t.Error(to)
	}
}

package schedule

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	for _, c := range []struct{ expression, zone, after, want string }{
		// The format
		{"0 0 2 * * ?", "Europe/Berlin", "2027-01-15T12:00:00Z", "2027-01-16T01:00:00Z 2027-01-17T01:00:00Z"},
		{"0 0 2 * * ?", "UTC", "2027-01-15T02:00:00Z", "2027-01-16T02:00:00Z"},
		{"0 0 2 * * ?", "UTC", "2027-01-15T01:59:59.9Z", "2027-01-15T02:00:00Z"},
		{"30 15 10 ? * *", "UTC", "2027-01-15T10:15:29Z", "2027-01-15T10:15:30Z 2027-01-16T10:15:30Z"},
		{"0 0/20 14,18 * * ?", "UTC", "2027-01-15T14:30:00Z", "2027-01-15T14:40:00Z 2027-01-15T18:00:00Z 2027-01-15T18:20:00Z"},
		{"0 5/25 * * * ?", "UTC", "2027-01-15T14:30:00Z", "2027-01-15T14:55:00Z 2027-01-15T15:05:00Z 2027-01-15T15:30:00Z"},
		{"0 0 10-14/2 * * ?", "UTC", "2027-01-15T10:00:00Z", "2027-01-15T12:00:00Z 2027-01-15T14:00:00Z 2027-01-16T10:00:00Z"},
		{"0 0 22-1 * * ?", "UTC", "2027-01-15T23:00:00Z", "2027-01-16T00:00:00Z 2027-01-16T01:00:00Z 2027-01-16T22:00:00Z"},
		{"0 0 12 ? * mon-Fri", "UTC", "2027-01-15T12:00:00Z", "2027-01-18T12:00:00Z"},
		{"0 0 12 ? * FRI-MON", "UTC", "2027-01-15T12:00:00Z", "2027-01-16T12:00:00Z 2027-01-17T12:00:00Z 2027-01-18T12:00:00Z 2027-01-22T12:00:00Z"},
		{"0 0 12 ? * 1", "UTC", "2027-01-15T12:00:00Z", "2027-01-17T12:00:00Z"},
		{"0 0 12 ? * L", "UTC", "2027-01-15T12:00:00Z", "2027-01-16T12:00:00Z 2027-01-23T12:00:00Z"},
		{"0 0 12 ? * 6L", "UTC", "2027-01-15T12:00:00Z", "2027-01-29T12:00:00Z 2027-02-26T12:00:00Z"},
		{"0 0 12 ? * FRI#3", "UTC", "2027-01-15T12:00:00Z", "2027-02-19T12:00:00Z"},
		{"0 0 12 ? * 6#5", "UTC", "2027-01-15T12:00:00Z", "2027-01-29T12:00:00Z 2027-04-30T12:00:00Z"},
		{"0 0 12 1/10 * ?", "UTC", "2027-01-15T12:00:00Z", "2027-01-21T12:00:00Z 2027-01-31T12:00:00Z 2027-02-01T12:00:00Z"},
		{"0 11 11 11 NOV ?", "UTC", "2027-11-11T11:11:00Z", "2028-11-11T11:11:00Z"},
		{"0 0 0 1 1,jul ? 2027/2", "UTC", "2027-01-15T12:00:00Z", "2027-07-01T00:00:00Z 2029-01-01T00:00:00Z"},
		{"0 0 0 1 1 ? 2027", "UTC", "2027-01-15T12:00:00Z", ""},
		{"0 0 0 31 12 ?", "UTC", "2099-12-31T12:00:00Z", ""},
		{"0 0 0 30 2 ?", "UTC", "2027-01-15T12:00:00Z", ""},
		// Months of different lengths
		{"0 0 0 31 * ?", "UTC", "2027-01-31T00:00:00Z", "2027-03-31T00:00:00Z 2027-05-31T00:00:00Z"},
		{"0 0 0 29 2 ?", "UTC", "2027-01-15T12:00:00Z", "2028-02-29T00:00:00Z 2032-02-29T00:00:00Z"},
		{"0 0 0 L 2 ?", "UTC", "2027-01-15T12:00:00Z", "2027-02-28T00:00:00Z 2028-02-29T00:00:00Z"},
		{"0 0 0 L-3 * ?", "UTC", "2027-01-15T12:00:00Z", "2027-01-28T00:00:00Z 2027-02-25T00:00:00Z"},
		{"0 0 0 L-29 * ?", "UTC", "2027-01-15T12:00:00Z", "2027-03-02T00:00:00Z"},
		// The nearest day from Monday to Friday: 2027-05-01 is a Saturday, 2027-08-01 and 2027-10-31 are Sundays
		{"0 0 0 1W * ?", "UTC", "2027-04-15T12:00:00Z", "2027-05-03T00:00:00Z 2027-06-01T00:00:00Z 2027-07-01T00:00:00Z 2027-08-02T00:00:00Z"},
		{"0 0 0 15W 5,8 ?", "UTC", "2027-04-15T12:00:00Z", "2027-05-14T00:00:00Z 2027-08-16T00:00:00Z"},
		{"0 0 0 31W 9,10 ?", "UTC", "2027-04-15T12:00:00Z", "2027-10-29T00:00:00Z"},
		{"0 0 0 LW 7,10 ?", "UTC", "2027-04-15T12:00:00Z", "2027-07-30T00:00:00Z 2027-10-29T00:00:00Z"},
		// The clocks go forward: 2:30 in Berlin doesn't exist on 2027-03-28
		{"0 30 2 * * ?", "Europe/Berlin", "2027-03-27T12:00:00Z", "2027-03-28T01:00:00Z 2027-03-29T00:30:00Z"},
		{"0 0/15 2,3 * * ?", "Europe/Berlin", "2027-03-28T00:00:00Z", "2027-03-28T01:00:00Z 2027-03-28T01:15:00Z"},
		{"0 30 * * * ?", "Europe/Berlin", "2027-03-28T00:00:00Z", "2027-03-28T00:30:00Z 2027-03-28T01:30:00Z"},
		{"30 0 2,3 * * ?", "Europe/Berlin", "2027-03-28T00:00:00Z", "2027-03-28T01:00:30Z 2027-03-29T00:00:30Z"}, // not twice in a minute
		// They go back: 2:30 comes twice on 2027-10-31
		{"0 30 2 * * ?", "Europe/Berlin", "2027-10-30T12:00:00Z", "2027-10-31T00:30:00Z 2027-11-01T01:30:00Z"},
		{"0 30 2 * * ?", "Europe/Berlin", "2027-10-31T01:00:00Z", "2027-11-01T01:30:00Z"},
		{"0 30 * * * ?", "Europe/Berlin", "2027-10-31T00:00:00Z", "2027-10-31T00:30:00Z 2027-10-31T01:30:00Z 2027-10-31T02:30:00Z"},
		// South of the equator, and a shift of half an hour
		{"0 30 2 * * ?", "Australia/Sydney", "2027-10-02T12:00:00Z", "2027-10-02T16:00:00Z 2027-10-03T15:30:00Z"},
		{"0 30 2 * * ?", "Australia/Sydney", "2027-04-03T12:00:00Z", "2027-04-03T15:30:00Z 2027-04-04T16:30:00Z"},
		{"0 15 2 * * ?", "Australia/Lord_Howe", "2027-10-02T12:00:00Z", "2027-10-02T15:30:00Z 2027-10-03T15:15:00Z"},
		{"0 45 1 * * ?", "Australia/Lord_Howe", "2027-04-03T12:00:00Z", "2027-04-03T14:45:00Z 2027-04-04T15:15:00Z"},
		// By the clock, so that it stays on the full hour
		{"0 0 * * * ?", "Australia/Lord_Howe", "2027-10-02T14:30:00Z", "2027-10-02T16:00:00Z 2027-10-02T17:00:00Z"},
		{"0 0 * * * ?", "Australia/Lord_Howe", "2027-04-03T14:00:00Z", "2027-04-03T15:30:00Z 2027-04-03T16:30:00Z"},
		// Midnight doesn't exist, and a whole day that didn't
		{"0 0 0 * * ?", "America/Santiago", "2027-09-04T12:00:00Z", "2027-09-05T04:00:00Z 2027-09-06T03:00:00Z"},
		{"0 0 12 * * ?", "Pacific/Apia", "2011-12-29T12:00:00Z", "2011-12-29T22:00:00Z 2011-12-30T10:00:00Z 2011-12-30T22:00:00Z"},
		// Distances from GMT
		{"0 0 2 * * ?", "GMT+2", "2027-01-15T12:00:00Z", "2027-01-16T00:00:00Z"},
		{"0 0 2 * * ?", "GMT-03:30", "2027-01-15T12:00:00Z", "2027-01-16T05:30:00Z"},
		{"0 0 2 * * ?", "GMT+0530", "2027-01-15T12:00:00Z", "2027-01-15T20:30:00Z"},
	} {
		s, err := Parse(c.expression, c.zone)
		if err != nil {
			t.Errorf("%s in %s: %v", c.expression, c.zone, err)
			continue
		}
		at, _ := time.Parse(time.RFC3339, c.after)
		var got []string
		for range max(1, len(strings.Fields(c.want))) {
			if at = s.Next(at); at.IsZero() {
				break
			}
			got = append(got, at.UTC().Format(time.RFC3339Nano))
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s in %s after %s:\n got %s\nwant %s", c.expression, c.zone, c.after, strings.Join(got, " "), c.want)
		}
	}
}

func TestRefused(t *testing.T) {
	for _, expression := range []string{
		"", "0 0 2 * *", "0 0 2 * * ? * *", "0 0 2 * * *", "0 0 2 1 * MON", "0 0 2 ? * ?",
		"* 0 2 * * ?", "0/30 0 2 * * ?", "0,1 0 2 * * ?", "? 0 2 * * ?",
		"60 0 2 * * ?", "0 60 2 * * ?", "0 0 24 * * ?", "0 0 2 0 * ?", "0 0 2 32 * ?", "0 0 2 * 13 ?", "0 0 2 * 0 ?",
		"0 0 2 ? * 0", "0 0 2 ? * 8", "0 0 2 * * ? 1969", "0 0 2 * * ? 2100", "0 0 2 * * ? 2030-2027",
		"0 0/0 2 * * ?", "0 0/60 2 * * ?", "0 0/ 2 * * ?", "0 1- 2 * * ?", "0 -1 2 * * ?", "0 +1 2 * * ?", "0 1,,2 2 * * ?", "0 1/2/3 2 * * ?",
		"0 0 2 L-31 * ?", "0 0 2 L3 * ?", "0 0 2 1,L * ?", "0 0 2 1-5W * ?", "0 0 2 W * ?", "0 0 2 32W * ?",
		"0 0 2 ? * 6#6", "0 0 2 ? * 6#0", "0 0 2 ? * #3", "0 0 2 ? * MON,6L", "0 0 2 ? * MON,6#3", "0 0 2 ? * MONDAY",
		"0 0 2 MON * ?", "0 0 FEB * * ?", "@daily",
	} {
		if _, err := Parse(expression, "UTC"); err == nil {
			t.Errorf("%q was accepted", expression)
		}
	}
	for _, zone := range []string{"", "Local", "Mars/Olympus", "../etc/passwd", "GMT+", "GMT+24", "GMT+2:5", "GMT+1:60", "GMT+123456", "GMT2"} {
		if _, err := Parse("0 0 2 * * ?", zone); err == nil {
			t.Errorf("the time zone %q was accepted", zone)
		}
	}
}

// TestWalk compares Next with a slow and simple way: it goes through time in half
// minutes and looks at the clock. For certain hours, it keeps the latest that
// the clock has shown, and runs when that passes one of the times.
func TestWalk(t *testing.T) {
	const step = 30 * time.Second
	for i, around := range []struct{ zone, change string }{
		{"Europe/Berlin", "2027-03-28T01:00:00Z"}, {"Europe/Berlin", "2027-10-31T01:00:00Z"},
		{"America/New_York", "2027-03-14T07:00:00Z"}, {"America/New_York", "2027-11-07T06:00:00Z"},
		{"Australia/Lord_Howe", "2027-10-02T15:30:00Z"}, {"Australia/Lord_Howe", "2027-04-03T15:00:00Z"},
		{"America/Santiago", "2027-09-05T04:00:00Z"}, {"America/Santiago", "2027-04-04T03:00:00Z"},
		{"America/St_Johns", "2006-10-29T02:31:00Z"}, {"America/St_Johns", "2006-04-02T03:31:00Z"}, // one minute after midnight
		{"Pacific/Apia", "2011-12-30T10:00:00Z"}, {"Asia/Kolkata", "2027-06-01T00:00:00Z"},
	} {
		t.Run(around.zone+" "+around.change, func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(27, uint64(i)))
			pick := func(from ...string) string { return from[random.IntN(len(from))] }
			change, _ := time.Parse(time.RFC3339, around.change)
			zone, err := time.LoadLocation(around.zone)
			if err != nil {
				t.Fatal(err)
			}
			if _, before := change.Add(-time.Second).In(zone).Zone(); around.zone != "Asia/Kolkata" {
				if _, after := change.In(zone).Zone(); before == after {
					t.Fatalf("the clocks in %s don't change at %s", around.zone, around.change)
				}
			}
			for range 40 {
				expression := fmt.Sprintf("%s %s %s %s * %s", pick("0", "30"),
					pick("0", "*", "0/15", "7/20", "59", fmt.Sprint(random.IntN(60)), "50-10"),
					pick("*", "*", "0/2", "0-3", "23", "22-2", fmt.Sprint(random.IntN(5)), fmt.Sprint(random.IntN(24))),
					"*", "?")
				if random.IntN(3) == 0 {
					y, m, d := change.In(zone).Date()
					day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
					parts := strings.Fields(expression)
					parts[3], parts[5] = "?", pick(fmt.Sprint(int(day.Weekday())+1), "MON-FRI", "SAT,SUN")
					expression = strings.Join(parts, " ")
				}
				s, err := Parse(expression, around.zone)
				if err != nil {
					t.Fatal(expression, err)
				}
				begin, end := change.Add(-50*time.Hour), change.Add(50*time.Hour)
				var want, got []string
				shows := func(at time.Time) time.Time {
					_, offset := at.In(zone).Zone()
					return at.Add(time.Duration(offset) * time.Second).UTC()
				}
				due := func(clock time.Time) bool {
					return s.on(clock) && s.hours[clock.Hour()] && s.minutes[clock.Minute()] && s.second == clock.Second()
				}
				latest, missed := shows(begin), false
				everyHour := strings.Fields(expression)[2] == "*"
				for at := begin.Add(step); !at.After(end); at = at.Add(step) {
					clock, run := shows(at), false
					if everyHour {
						run = due(clock)
					} else {
						for latest.Before(clock) {
							latest = latest.Add(step)
							missed = due(latest) || missed
						}
						if run = missed && clock.Second() == s.second; run {
							missed = false
						}
					}
					if run {
						want = append(want, at.Format(time.RFC3339))
					}
				}
				for at := s.Next(begin); !at.IsZero() && !at.After(end); at = s.Next(at) {
					got = append(got, at.UTC().Format(time.RFC3339))
				}
				if strings.Join(got, " ") != strings.Join(want, " ") {
					t.Errorf("%s in %s around %s:\n got %v\nwant %v", expression, around.zone, around.change, got, want)
				}
			}
		})
	}
}

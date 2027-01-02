// Package schedule works out when a job starts next. It reads the format of
// schedules that Databricks' programs send, which is Quartz's. It has neither a
// database nor a clock.
package schedule

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // for where there are none. DataWell's image has its own
)

const lastYear = 2099

// Schedule is an expression in a time zone.
type Schedule struct {
	second         int
	minutes, hours []bool
	days           func(year int, month time.Month, day int) bool
	months, years  []bool
	zone           *time.Location
	everyHour      bool
}

// Parse reads an expression and the name of a time zone. Its errors are
// sentences for the person who wrote them.
func Parse(expression, zone string) (*Schedule, error) {
	in := strings.Fields(strings.ToUpper(expression))
	if len(in) != 6 && len(in) != 7 {
		return nil, errors.New("A schedule has six or seven parts: second, minute, hour, day of the month, month, day of the week and, if wanted, year. For example, 0 0 2 * * ? means every night at 2:00.")
	}
	if len(in) == 6 {
		in = append(in, "*")
	}
	s := &Schedule{}
	var err error
	if s.zone, err = zoneOf(zone); err != nil {
		return nil, err
	}
	seconds, err := seconds.parse(in[0])
	if err != nil {
		return nil, err
	}
	s.second = slices.Index(seconds, true)
	if slices.Contains(seconds[s.second+1:], true) {
		return nil, errors.New("A schedule can start a job once a minute at most, so its first part must be one second, such as 0.")
	}
	if s.minutes, err = minutes.parse(in[1]); err != nil {
		return nil, err
	}
	if s.hours, err = hours.parse(in[2]); err != nil {
		return nil, err
	}
	s.everyHour = !slices.Contains(s.hours, false)
	if s.months, err = months.parse(in[4]); err != nil {
		return nil, err
	}
	if s.years, err = years.parse(in[6]); err != nil {
		return nil, err
	}
	switch {
	case in[3] == "?" && in[5] == "?":
		return nil, errors.New("Only one of the day of the month and the day of the week can be ?.")
	case in[5] == "?":
		s.days, err = ofMonth(in[3])
	case in[3] == "?":
		s.days, err = ofWeek(in[5])
	default:
		err = errors.New("Either the day of the month or the day of the week must be ?, which means that it doesn't matter.")
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// zoneOf finds a time zone by its name, such as Europe/Berlin, or by its
// distance from GMT, such as GMT+2 or GMT-03:30.
func zoneOf(name string) (*time.Location, error) {
	unknown := fmt.Errorf("There is no time zone %q. Use a name such as Europe/Berlin or UTC.", name)
	if name == "" || name == "Local" {
		return nil, unknown
	}
	if z, err := time.LoadLocation(name); err == nil {
		return z, nil
	}
	rest, ok := strings.CutPrefix(name, "GMT")
	if !ok || len(rest) < 2 || rest[0] != '+' && rest[0] != '-' {
		return nil, unknown
	}
	h, m, colon := strings.Cut(rest[1:], ":")
	if !colon && len(h) > 2 {
		h, m = h[:len(h)-2], h[len(h)-2:]
	} else if !colon {
		m = "00"
	}
	hour, minute := number(h), number(m)
	if len(h) > 2 || len(m) != 2 || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return nil, unknown
	}
	offset := hour*3600 + minute*60
	if rest[0] == '-' {
		offset = -offset
	}
	return time.FixedZone(name, offset), nil
}

// number reads digits, and gives -1 for anything else.
func number(text string) int {
	if text == "" || len(text) > 4 || strings.Trim(text, "0123456789") != "" {
		return -1
	}
	n, _ := strconv.Atoi(text)
	return n
}

// part is one of the parts of an expression.
type part struct {
	name     string
	min, max int
	names    []string // the first stands for min
}

var (
	seconds  = part{name: "second", max: 59}
	minutes  = part{name: "minute", max: 59}
	hours    = part{name: "hour", max: 23}
	monthDay = part{name: "day of the month", min: 1, max: 31}
	months   = part{name: "month", min: 1, max: 12, names: strings.Fields("JAN FEB MAR APR MAY JUN JUL AUG SEP OCT NOV DEC")}
	weekDay  = part{name: "day of the week", min: 1, max: 7, names: strings.Fields("SUN MON TUE WED THU FRI SAT")}
	years    = part{name: "year", min: 1970, max: lastYear}
)

func (p part) wrong(text string) error {
	return fmt.Errorf("The %s can't be %q.", p.name, text)
}

// value reads a number or name, and gives -1 for what isn't allowed.
func (p part) value(text string) int {
	if i := slices.Index(p.names, text); i >= 0 {
		return p.min + i
	}
	if n := number(text); n >= p.min && n <= p.max {
		return n
	}
	return -1
}

// parse reads values, lists, ranges and steps.
func (p part) parse(text string) ([]bool, error) {
	set := make([]bool, p.max+1)
	for _, item := range strings.Split(text, ",") {
		span, step, stepped := strings.Cut(item, "/")
		every := 1
		if stepped {
			if every = number(step); every < 1 || every > p.max {
				return nil, p.wrong(text)
			}
		}
		from, to := p.min, p.max
		if span != "*" {
			first, last, ranged := strings.Cut(span, "-")
			if from = p.value(first); from < 0 {
				return nil, p.wrong(text)
			}
			switch {
			case ranged:
				if to = p.value(last); to < 0 {
					return nil, p.wrong(text)
				}
			case !stepped:
				to = from
			}
		}
		if to < from { // such as 22-2 or FRI-MON
			if p.name == years.name {
				return nil, p.wrong(text)
			}
			to += p.max - p.min + 1
		}
		for n := from; n <= to; n += every {
			at := n
			if at > p.max {
				at -= p.max - p.min + 1
			}
			set[at] = true
		}
	}
	return set, nil
}

func lastOf(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func weekdayOf(year int, month time.Month, day int) int {
	return int(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Weekday())
}

// ofMonth reads the day of the month, with L for the last one and W for the
// nearest day from Monday to Friday in the same month.
func ofMonth(text string) (func(int, time.Month, int) bool, error) {
	rest, working := strings.CutSuffix(text, "W")
	before, last := strings.CutPrefix(rest, "L")
	day := 0
	switch {
	case last && before != "":
		back, minus := strings.CutPrefix(before, "-")
		if day = number(back); !minus || day < 0 || day > 30 {
			return nil, monthDay.wrong(text)
		}
	case last:
	case working:
		if day = monthDay.value(rest); day < 0 {
			return nil, monthDay.wrong(text)
		}
	default:
		set, err := monthDay.parse(text)
		if err != nil {
			return nil, err
		}
		return func(_ int, _ time.Month, d int) bool { return set[d] }, nil
	}
	return func(y int, m time.Month, d int) bool {
		end, want := lastOf(y, m), day
		if last {
			want = end - day
		}
		if want < 1 || want > end {
			return false
		}
		if working {
			switch weekdayOf(y, m, want) {
			case 6:
				if want--; want < 1 {
					want = 3
				}
			case 0:
				if want++; want > end {
					want = end - 2
				}
			}
		}
		return d == want
	}, nil
}

// ofWeek reads the day of the week, with 6L for the last Friday of the month and
// 6#3 for the third.
func ofWeek(text string) (func(int, time.Month, int) bool, error) {
	if text == "L" {
		text = "7"
	}
	if name, ok := strings.CutSuffix(text, "L"); ok {
		day := weekDay.value(name)
		if day < 0 {
			return nil, weekDay.wrong(text)
		}
		return func(y int, m time.Month, d int) bool {
			return weekdayOf(y, m, d) == day-1 && d+7 > lastOf(y, m)
		}, nil
	}
	if name, which, ok := strings.Cut(text, "#"); ok {
		day, nth := weekDay.value(name), number(which)
		if day < 0 || nth < 1 || nth > 5 {
			return nil, weekDay.wrong(text)
		}
		return func(y int, m time.Month, d int) bool {
			return weekdayOf(y, m, d) == day-1 && (d+6)/7 == nth
		}, nil
	}
	set, err := weekDay.parse(text)
	if err != nil {
		return nil, err
	}
	return func(y int, m time.Month, d int) bool { return set[weekdayOf(y, m, d)+1] }, nil
}

// Zone is the time zone.
func (s *Schedule) Zone() *time.Location { return s.zone }

// Next gives the first time after a moment, or the zero time if there is none.
//
// Where the clocks change, a schedule for certain hours runs once for each of
// its times: at the change if the time is left out, and the first time if it
// comes twice. A schedule for every hour runs whenever the clock shows one of
// its minutes, so an hour that comes twice has its runs twice.
func (s *Schedule) Next(after time.Time) time.Time {
	var next time.Time
	var moments []int64
	// The day before too, because clocks can go back over midnight.
	y, m, d := after.In(s.zone).Date()
	for day := time.Date(y, m, d-1, 0, 0, 0, 0, time.UTC); day.Year() <= lastYear; day = day.AddDate(0, 0, 1) {
		found := !next.IsZero()
		if s.on(day) {
			spans := s.spans(day)
			for h, in := range s.hours {
				for minute, also := range s.minutes {
					if !in || !also {
						continue
					}
					moments = s.moments(day.Unix()+int64(h*3600+minute*60+s.second), spans, moments)
					for _, t := range moments {
						if t > after.Unix() && (next.IsZero() || t < next.Unix()) {
							next = time.Unix(t, 0).In(s.zone)
						}
					}
				}
			}
		}
		if found { // The day after the one with a time is looked at too.
			break
		}
	}
	return next
}

func (s *Schedule) on(day time.Time) bool {
	y, m, d := day.Date()
	return y >= years.min && s.years[y] && s.months[m] && s.days(y, m, d)
}

// span is a time between two changes of the clocks, in seconds since 1970.
type span struct{ start, end, offset int64 }

// spans gives those in which the clocks can show a time of a day.
func (s *Schedule) spans(day time.Time) (all []span) {
	// No clock is more than a day from UTC.
	last := day.Add(50 * time.Hour)
	for at := day.Add(-26 * time.Hour).In(s.zone); ; {
		_, offset := at.Zone()
		start, end := at.ZoneBounds()
		one := span{math.MinInt64, math.MaxInt64, int64(offset)}
		if !start.IsZero() {
			one.start = start.Unix()
		}
		if !end.IsZero() {
			one.end = end.Unix()
		}
		all = append(all, one)
		if end.IsZero() || end.After(last) {
			return all
		}
		at = end
	}
}

// moments says when the clocks show what clock shows in UTC.
func (s *Schedule) moments(clock int64, spans []span, all []int64) []int64 {
	all = all[:0]
	for _, one := range spans {
		t := clock - one.offset
		switch {
		case t < one.start: // The clocks left it out, or showed it before.
			if len(all) == 0 && !s.everyHour {
				all = append(all, one.start+int64(s.second)) // together with one that is due then anyway
			}
			return all
		case t < one.end:
			all = append(all, t)
			if !s.everyHour {
				return all
			}
		}
	}
	return all
}

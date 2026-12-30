package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
)

func diffFiles(first, second string, out io.Writer) error {
	a, err := readRecording(first)
	if err != nil {
		return err
	}
	b, err := readRecording(second)
	if err != nil {
		return err
	}
	lines := diff(a, b)
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
	if len(lines) > 0 {
		fmt.Fprintf(out, "%d differences between %s (%s) and %s (%s)\n", len(lines), a.Target, a.Date, b.Target, b.Date)
		return errDifferent
	}
	fmt.Fprintf(out, "%s and %s answer alike\n", a.Target, b.Target)
	return nil
}

func readRecording(file string) (Recording, error) {
	var r Recording
	text, err := os.ReadFile(file)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(text, &r); err != nil || r.Target == "" || len(r.Cases) == 0 {
		return r, fmt.Errorf("%s isn't a recording", file)
	}
	return r, nil
}

// diff lists what differs, in the order of the first recording.
func diff(a, b Recording) []string {
	var lines []string
	add := func(format string, values ...any) { lines = append(lines, fmt.Sprintf(format, values...)) }
	others := map[string]CaseResult{}
	for _, c := range b.Cases {
		others[c.Name] = c
	}
	for _, c := range a.Cases {
		other, ok := others[c.Name]
		if !ok {
			add("%s: only %s has this case", c.Name, a.Target)
			continue
		}
		delete(others, c.Name)
		if c.Stopped != other.Stopped {
			add("%s: stopped %q in %s, %q in %s", c.Name, c.Stopped, a.Target, other.Stopped, b.Target)
		}
		steps := map[string]StepResult{}
		for _, s := range other.Steps {
			steps[s.Name] = s
		}
		for _, s := range c.Steps {
			t, ok := steps[s.Name]
			if !ok {
				add("%s, %s: only %s has this step", c.Name, s.Name, a.Target)
				continue
			}
			delete(steps, s.Name)
			one := func(what, x, y string) {
				if x != y {
					add("%s, %s: %s is %s in %s, %s in %s", c.Name, s.Name, what, orNothing(x), a.Target, orNothing(y), b.Target)
				}
			}
			one("the request", s.Call, t.Call)
			one("the status", fmt.Sprint(s.Status), fmt.Sprint(t.Status))
			one("the kind of answer", s.Media, t.Media)
			one("error_code", s.ErrorCode, t.ErrorCode)
			for _, name := range names(s.Fields, t.Fields) {
				one(name, s.Fields[name], t.Fields[name])
			}
			for _, name := range names(s.Values, t.Values) {
				one("the value of "+name, s.Values[name], t.Values[name])
			}
		}
		for _, name := range slices.Sorted(maps.Keys(steps)) {
			add("%s, %s: only %s has this step", c.Name, name, b.Target)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(others)) {
		add("%s: only %s has this case", name, b.Target)
	}
	return lines
}

func orNothing(text string) string {
	if text == "" {
		return "missing"
	}
	return text
}

func names(a, b map[string]string) []string {
	all := maps.Clone(a)
	if all == nil {
		all = map[string]string{}
	}
	maps.Copy(all, b)
	return slices.Sorted(maps.Keys(all))
}

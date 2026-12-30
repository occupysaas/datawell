package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
)

// A Recording is what one workspace answered. It is made to be shared, so it
// has no addresses, names, ids or messages.
type Recording struct {
	Target string       `json:"target"`
	Date   string       `json:"date"`
	Cases  []CaseResult `json:"cases"`
}

// A CaseResult has the steps of a case in the order in which they ran.
type CaseResult struct {
	Name  string       `json:"name"`
	Steps []StepResult `json:"steps"`
	// Stopped says why later steps are missing.
	Stopped string `json:"stopped,omitempty"`
}

// A StepResult describes one answer.
type StepResult struct {
	Name      string            `json:"name"`
	Call      string            `json:"call"`
	Status    int               `json:"status"`
	Media     string            `json:"media,omitempty"`
	ErrorCode string            `json:"errorCode,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
	Values    map[string]string `json:"values,omitempty"`
}

type undoing struct {
	step   string
	method string
	path   string
	body   any
}

func runCases(ctx context.Context, c *client, cases []Case, out io.Writer) (Recording, error) {
	var recording Recording
	// Who we are, for paths such as /Users/name. It is never written down.
	me, err := c.do(ctx, "GET", "/api/2.0/preview/scim/v2/Me", nil)
	if err != nil {
		return recording, fmt.Errorf("asking who the token belongs to: %w", err)
	}
	name, ok := field(me.body, "userName")
	person, isText := name.(string)
	if me.status != 200 || !ok || !isText || person == "" {
		return recording, fmt.Errorf("asking who the token belongs to: status %d", me.status)
	}
	hidePerson(me.body, c.private)
	c.private.add(person)

	var failures []error
	for _, item := range cases {
		result, err := runCase(ctx, c, item, person, out)
		recording.Cases = append(recording.Cases, result)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", item.Name, err))
			if errors.Is(err, errSlowDown) || ctx.Err() != nil {
				break
			}
		}
	}
	return recording, errors.Join(failures...)
}

// hidePerson remembers every text about the person that the workspace gave.
func hidePerson(body any, hidden *private) {
	for _, name := range []string{"id", "userName", "displayName", "externalId", "name.givenName", "name.familyName"} {
		if value, ok := field(body, name); ok {
			if t, ok := text(value); ok {
				hidden.add(t)
			}
		}
	}
}

func runCase(ctx context.Context, c *client, item Case, person string, out io.Writer) (result CaseResult, err error) {
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return result, err
	}
	result.Name = item.Name
	saved := map[string]any{"run": "datawell_compare_" + hex.EncodeToString(random), "me": person}
	var undo []undoing
	defer func() {
		// Also after Ctrl+C, so not with the context that it ended.
		err = errors.Join(err, undoAll(context.WithoutCancel(ctx), c, undo, saved["run"].(string), out))
	}()

	for _, step := range item.Steps {
		method, path, body, fillErr := fill(step.Call, step.Body, saved)
		if fillErr != nil {
			result.Stopped = "before " + step.Name
			return result, fmt.Errorf("%s: %w", step.Name, fillErr)
		}
		got, callErr := c.do(ctx, method, path, body)
		// Without an answer, it may have been made all the same.
		made := got.status/100 == 2 || got.status == 0 || got.status/100 == 5
		if got.status/100 == 2 {
			for name, where := range step.Save {
				if value, ok := field(got.body, where); ok {
					saved[name] = value
					if t, ok := text(value); ok {
						c.private.add(t)
					}
				}
			}
		}
		if got.status/100 == 2 {
			// A step that removed something itself leaves nothing to undo.
			undo = slices.DeleteFunc(undo, func(u undoing) bool {
				return u.method == method && u.path == path && reflect.DeepEqual(u.body, body)
			})
		}
		if step.Undo != nil && made {
			if m, p, b, err := fill(step.Undo.Call, step.Undo.Body, saved); err == nil {
				undo = append(undo, undoing{step.Name, m, p, b})
			} else {
				err = fmt.Errorf("%s: can't undo it, so look for %s in the workspace: %w", step.Name, saved["run"], err)
				result.Stopped = "at " + step.Name
				return result, errors.Join(callErr, err)
			}
		}
		if callErr != nil {
			result.Stopped = "at " + step.Name
			return result, fmt.Errorf("%s: %w", step.Name, callErr)
		}
		fmt.Fprintf(out, "%s, %s: %d\n", item.Name, step.Name, got.status)
		result.Steps = append(result.Steps, describe(step, got, c.private))
	}
	return result, nil
}

func describe(step Step, got answer, hidden *private) StepResult {
	result := StepResult{Name: step.Name, Call: step.Call, Status: got.status, Media: got.media, Fields: shapeOf(got.body, hidden)}
	if value, ok := field(got.body, "error_code"); ok {
		if code, ok := value.(string); ok && errorCode.MatchString(code) && !hidden.in(code) {
			result.ErrorCode = code
		}
	}
	for _, name := range step.Keep {
		value, ok := field(got.body, name)
		if !ok {
			continue
		}
		shown, simple := text(value)
		if !simple || len(shown) > 100 || hidden.in(shown) {
			shown = "(hidden)"
		}
		if result.Values == nil {
			result.Values = map[string]string{}
		}
		result.Values[name] = shown
	}
	return result
}

func undoAll(ctx context.Context, c *client, undo []undoing, run string, out io.Writer) error {
	var failures []error
	for i := len(undo) - 1; i >= 0; i-- {
		u := undo[i]
		limited, cancel := context.WithTimeout(ctx, time.Minute)
		got, err := c.do(limited, u.method, u.path, u.body)
		if errors.Is(err, errSlowDown) {
			// Leaving things behind is worse than waiting once.
			select {
			case <-time.After(20 * c.pause):
			case <-limited.Done():
			}
			got, err = c.do(limited, u.method, u.path, u.body)
		}
		cancel()
		if err != nil || (got.status/100 != 2 && got.status != 404) {
			failures = append(failures, fmt.Errorf("what %q made may still be there (status %d). Look for %s in the workspace", u.step, got.status, run))
			continue
		}
		fmt.Fprintf(out, "removed what %q made\n", u.step)
	}
	return errors.Join(failures...)
}

// fill puts the saved values into a call and its body.
func fill(call string, body any, saved map[string]any) (method, path string, filled any, err error) {
	method, path, _ = strings.Cut(call, " ")
	path = variable.ReplaceAllStringFunc(path, func(found string) string {
		name := variable.FindStringSubmatch(found)[2]
		value, ok := text(saved[name])
		if !ok {
			err = fmt.Errorf("an earlier answer had no %s", name)
		}
		// Also right in a query, where %20 is a space too.
		return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
	})
	filled, bodyErr := fillBody(body, saved)
	return method, path, filled, errors.Join(err, bodyErr)
}

func fillBody(body any, saved map[string]any) (any, error) {
	switch body := body.(type) {
	case string:
		if found := variable.FindStringSubmatch(body); found != nil && found[1] == "#" && found[0] == body {
			number, ok := saved[found[2]].(json.Number)
			if !ok {
				return nil, fmt.Errorf("an earlier answer had no number %s", found[2])
			}
			return number, nil
		}
		var err error
		return variable.ReplaceAllStringFunc(body, func(found string) string {
			name := variable.FindStringSubmatch(found)[2]
			value, ok := text(saved[name])
			if !ok {
				err = fmt.Errorf("an earlier answer had no %s", name)
			}
			return value
		}), err
	case map[string]any:
		filled := map[string]any{}
		for name, inner := range body {
			value, err := fillBody(inner, saved)
			if err != nil {
				return nil, err
			}
			filled[name] = value
		}
		return filled, nil
	case []any:
		filled := make([]any, len(body))
		for i, inner := range body {
			value, err := fillBody(inner, saved)
			if err != nil {
				return nil, err
			}
			filled[i] = value
		}
		return filled, nil
	}
	return body, nil
}

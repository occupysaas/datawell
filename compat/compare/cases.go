package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

//go:embed cases/*.json
var caseFiles embed.FS

// A Case is a list of requests that belong together.
type Case struct {
	Name  string `json:"name"`
	About string `json:"about"`
	// Public pages or permitted code that describe the operations.
	Sources []string `json:"sources"`
	Steps   []Step   `json:"steps"`
}

// A Step is one request. In its path and body, {{run}} is a random name,
// {{me}} the person's sign-in name, and {{x}} what an earlier step saved as x.
// "{{#x}}" puts a number there instead of a text.
type Step struct {
	Name string `json:"name"`
	Call string `json:"call"`
	Body any    `json:"body,omitempty"`
	// Save remembers values of the answer: name to field.
	Save map[string]string `json:"save,omitempty"`
	// Keep lists fields whose value is written down, not only its type. Only
	// for values that say nothing about the account.
	Keep []string `json:"keep,omitempty"`
	// Undo removes what this step made. It runs at the end, in reverse order.
	Undo *Undo `json:"undo,omitempty"`
	// ReadOnly says that a POST makes nothing, so it needs no undo.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// An Undo is the request that removes what a step made.
type Undo struct {
	Call string `json:"call"`
	Body any    `json:"body,omitempty"`
}

var (
	callPattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE) (/api/[^\s#]+)$`)
	variable    = regexp.MustCompile(`\{\{(#?)([a-z_]+)\}\}`)
)

func loadCases() ([]Case, error) {
	names, err := fs.Glob(caseFiles, "cases/*.json")
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, name := range names {
		text, err := caseFiles.ReadFile(name)
		if err != nil {
			return nil, err
		}
		c, err := parseCase(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if name != "cases/"+c.Name+".json" {
			return nil, fmt.Errorf("%s: the case is called %q", name, c.Name)
		}
		cases = append(cases, c)
	}
	return cases, nil
}

func parseCase(text []byte) (Case, error) {
	var c Case
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return c, err
	}
	if c.Name == "" || c.About == "" || len(c.Sources) == 0 || len(c.Steps) == 0 {
		return c, fmt.Errorf("a case needs a name, about, sources and steps")
	}
	known := map[string]bool{"run": true, "me": true}
	seen := map[string]bool{}
	for _, s := range c.Steps {
		if s.Name == "" || seen[s.Name] {
			return c, fmt.Errorf("every step needs a name of its own (%q)", s.Name)
		}
		seen[s.Name] = true
		if err := checkCall(s.Call, s.Body, known); err != nil {
			return c, fmt.Errorf("%s: %w", s.Name, err)
		}
		if strings.HasPrefix(s.Call, "POST ") && s.Undo == nil && !s.ReadOnly {
			return c, fmt.Errorf("%s: a POST needs undo or readOnly", s.Name)
		}
		for name := range s.Save {
			known[name] = true
		}
		if s.Undo != nil {
			if err := checkCall(s.Undo.Call, s.Undo.Body, known); err != nil {
				return c, fmt.Errorf("%s, undo: %w", s.Name, err)
			}
		}
	}
	return c, nil
}

func checkCall(call string, body any, known map[string]bool) error {
	if !callPattern.MatchString(call) || strings.Contains(call, "..") {
		return fmt.Errorf("%q isn't a method and a path under /api/", call)
	}
	text, err := json.Marshal(body)
	if err != nil {
		return err
	}
	for _, found := range variable.FindAllStringSubmatch(call+string(text), -1) {
		if !known[found[2]] {
			return fmt.Errorf("nothing saved %q before", found[2])
		}
	}
	return nil
}

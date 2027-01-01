package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testToken  = "made-up-token-123"
	testPerson = "ada@example.com"
)

// A workspace is a made-up one that keeps folders and jobs in memory.
type workspace struct {
	sync.Mutex
	t       *testing.T
	calls   []string
	folders map[string]bool
	jobs    map[string]bool
	// answer replaces the usual answer if it returns true.
	answer func(w http.ResponseWriter, r *http.Request, body map[string]any) bool
}

func newWorkspace(t *testing.T) (*workspace, *client) {
	w := &workspace{t: t, folders: map[string]bool{}, jobs: map[string]bool{}}
	server := httptest.NewServer(w)
	t.Cleanup(server.Close)
	c, err := newClient(server.URL, testToken, false)
	if err != nil {
		t.Fatal(err)
	}
	return w, c
}

func (w *workspace) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.Lock()
	defer w.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		w.t.Errorf("%s came without the token", r.URL)
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	w.calls = append(w.calls, r.Method+" "+r.URL.Path)
	rw.Header().Set("Content-Type", "application/json; charset=utf-8")
	if w.answer != nil && w.answer(rw, r, body) {
		return
	}
	fail := func(status int, code string) {
		rw.WriteHeader(status)
		fmt.Fprintf(rw, `{"error_code":%q,"message":"Not for %s"}`, code, testPerson)
	}
	switch r.URL.Path {
	case "/api/2.0/preview/scim/v2/Me":
		fmt.Fprintf(rw, `{"id":"7777001","userName":%q,"displayName":"Ada Bello","name":{"givenName":"Ada","familyName":"Bello"}}`, testPerson)
	case "/api/2.0/workspace/mkdirs":
		w.folders[body["path"].(string)] = true
		fmt.Fprint(rw, `{}`)
	case "/api/2.0/workspace/delete":
		if !w.folders[body["path"].(string)] {
			fail(404, "RESOURCE_DOES_NOT_EXIST")
			return
		}
		delete(w.folders, body["path"].(string))
		fmt.Fprint(rw, `{}`)
	case "/api/2.2/jobs/create":
		w.jobs["9007199254740993"] = true
		fmt.Fprint(rw, `{"job_id":9007199254740993}`)
	case "/api/2.2/jobs/delete":
		id := fmt.Sprintf("%.0f", body["job_id"])
		if id != "9007199254740992" { // What a float64 makes of it.
			w.t.Errorf("job_id came as %v", body["job_id"])
		}
		clear(w.jobs)
		fmt.Fprint(rw, `{}`)
	default:
		fail(404, "ENDPOINT_NOT_FOUND")
	}
}

func mustParse(t *testing.T, text string) Case {
	t.Helper()
	c, err := parseCase([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const folderStep = `{"name":"make","call":"POST /api/2.0/workspace/mkdirs","body":{"path":"/Users/{{me}}/{{run}}"},
	"undo":{"call":"POST /api/2.0/workspace/delete","body":{"path":"/Users/{{me}}/{{run}}"}}}`

func caseOf(steps string) string {
	return `{"name":"x","about":"x","sources":["x"],"steps":[` + steps + `]}`
}

func TestShippedCases(t *testing.T) {
	cases, err := loadCases()
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) < 5 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		for _, s := range c.Steps {
			// Only what a run made itself may be changed or deleted.
			if !strings.HasPrefix(s.Call, "GET ") {
				body, _ := json.Marshal(s.Body)
				if text := s.Call + string(body); !strings.Contains(text, "{{run}}") && !strings.Contains(text, "{{#job}}") && !strings.Contains(text, "{{#execution}}") && !strings.Contains(s.Call, "/sql/statements") {
					t.Errorf("%s, %s doesn't say that it is about its own things", c.Name, s.Name)
				}
			}
		}
	}
}

func TestCasesAreChecked(t *testing.T) {
	for what, text := range map[string]string{
		"a POST without undo":   caseOf(`{"name":"a","call":"POST /api/x"}`),
		"a path outside /api/":  caseOf(`{"name":"a","call":"GET /ajax-api/x"}`),
		"a whole address":       caseOf(`{"name":"a","call":"GET https://example.com/api/x"}`),
		"a path that goes up":   caseOf(`{"name":"a","call":"GET /api/../x"}`),
		"an unknown variable":   caseOf(`{"name":"a","call":"GET /api/{{job}}"}`),
		"an unknown setting":    caseOf(`{"name":"a","call":"GET /api/x","kep":[]}`),
		"two steps of one name": caseOf(`{"name":"a","call":"GET /api/x"},{"name":"a","call":"GET /api/x"}`),
		"no source":             `{"name":"x","about":"x","steps":[{"name":"a","call":"GET /api/x"}]}`,
	} {
		if _, err := parseCase([]byte(text)); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
}

func TestAddressRules(t *testing.T) {
	for _, test := range []struct {
		address string
		agreed  bool
		ok      bool
	}{
		{"http://127.0.0.1:8080", false, true},
		{"http://localhost:8080/", false, true},
		{"https://workspace.example.com", true, true},
		{"https://workspace.example.com", false, false},
		{"http://workspace.example.com", true, false},
		{"http://127.0.0.1.example.com", true, false},
		{"https://ada:secret@workspace.example.com", true, false},
		{"https://workspace.example.com/api", true, false},
		{"", true, false},
	} {
		c, err := newClient(test.address, testToken, test.agreed)
		if (err == nil) != test.ok {
			t.Errorf("%s, agreed %v: %v", test.address, test.agreed, err)
		}
		if err != nil && strings.Contains(err.Error(), "example.com") {
			t.Errorf("the message has the address in it: %v", err)
		}
		if err == nil && strings.HasPrefix(test.address, "https") && c.pause < time.Second {
			t.Error("requests to someone's account must be slow")
		}
	}
}

func TestRecordingHasNothingPrivate(t *testing.T) {
	w, _ := newWorkspace(t)
	w.answer = func(rw http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		if r.URL.Path != "/api/2.0/things" {
			return false
		}
		fmt.Fprintf(rw, `{"owner":%q,"kind":"NOTEBOOK","size":3,"part":1.5,"none":null,"who":{%q:"CAN_RUN","Bello":"CAN_RUN"},
			"list":[{"a":1},{"a":"x","b":true}],"message":"by Ada Bello"}`, testPerson, testPerson)
		return true
	}
	server := httptest.NewServer(w)
	defer server.Close()
	client, err := newClient(server.URL, testToken, false)
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, caseOf(folderStep+`,{"name":"read","call":"GET /api/2.0/things","keep":["kind","owner","who","absent"]},{"name":"missing","call":"GET /api/2.0/nowhere"}`))
	recording, err := runCases(context.Background(), client, []Case{c}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(recording)
	for _, secret := range []string{testToken, testPerson, "Ada", "Bello", "7777001", "Not for"} {
		if strings.Contains(string(text), secret) {
			t.Errorf("the recording has %q in it: %s", secret, text)
		}
	}
	got := recording.Cases[0].Steps[1]
	want := map[string]string{"owner": "text", "kind": "text", "size": "whole number", "part": "decimal number", "none": "null",
		"who": "object", "who.*": "text", "list": "list", "list[]": "object", "list[].a": "text or whole number", "list[].b": "boolean", "message": "text"}
	if fmt.Sprint(got.Fields) != fmt.Sprint(want) {
		t.Errorf("fields:\n%v\nwant\n%v", got.Fields, want)
	}
	if got.Values["kind"] != "NOTEBOOK" || got.Values["owner"] != "(hidden)" || got.Values["who"] != "(hidden)" || len(got.Values) != 3 {
		t.Errorf("values: %v", got.Values)
	}
	if last := recording.Cases[0].Steps[2]; last.Status != 404 || last.ErrorCode != "ENDPOINT_NOT_FOUND" || last.Media != "application/json" {
		t.Errorf("the error: %+v", last)
	}
	if len(w.folders) != 0 {
		t.Errorf("left behind: %v", w.folders)
	}
}

func TestLargeNumbersStayExact(t *testing.T) {
	w, client := newWorkspace(t)
	seen := ""
	w.answer = func(_ http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		if r.URL.Path == "/api/2.2/jobs/get" {
			seen = r.URL.Query().Get("job_id")
		}
		return false
	}
	c := mustParse(t, caseOf(`{"name":"make","call":"POST /api/2.2/jobs/create","save":{"job":"job_id"},
		"undo":{"call":"POST /api/2.2/jobs/delete","body":{"job_id":"{{#job}}"}}},{"name":"get","call":"GET /api/2.2/jobs/get?job_id={{job}}"}`))
	if _, err := runCases(context.Background(), client, []Case{c}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if seen != "9007199254740993" || len(w.jobs) != 0 {
		t.Errorf("asked for %s, left %v", seen, w.jobs)
	}
}

// Whatever happens in between, what a run made is removed.
func TestCleaningUp(t *testing.T) {
	second := `,{"name":"then","call":"GET /api/2.0/then"},{"name":"never","call":"GET /api/2.0/never"}`
	for what, then := range map[string]func(rw http.ResponseWriter, cancel func()){
		"too many requests": func(rw http.ResponseWriter, _ func()) { rw.WriteHeader(429) },
		"broken JSON":       func(rw http.ResponseWriter, _ func()) { fmt.Fprint(rw, `{"a":`) },
		// Without an answer, which could otherwise arrive before the cancelling does.
		"Ctrl+C":            func(_ http.ResponseWriter, cancel func()) { cancel(); panic(http.ErrAbortHandler) },
		"a lost connection": func(http.ResponseWriter, func()) { panic(http.ErrAbortHandler) },
	} {
		t.Run(what, func(t *testing.T) {
			w, client := newWorkspace(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w.answer = func(rw http.ResponseWriter, r *http.Request, _ map[string]any) bool {
				if r.URL.Path != "/api/2.0/then" {
					return false
				}
				then(rw, cancel)
				return true
			}
			recording, err := runCases(ctx, client, []Case{mustParse(t, caseOf(folderStep+second))}, &bytes.Buffer{})
			if err == nil || recording.Cases[0].Stopped != "at then" {
				t.Errorf("stopped %q, error %v", recording.Cases[0].Stopped, err)
			}
			if len(w.folders) != 0 || slices.Contains(w.calls, "GET /api/2.0/never") {
				t.Errorf("left %v after %v", w.folders, w.calls)
			}
		})
	}
}

func TestSaysWhatIsLeft(t *testing.T) {
	w, client := newWorkspace(t)
	w.answer = func(rw http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		if r.URL.Path == "/api/2.0/workspace/delete" {
			rw.WriteHeader(500)
			return true
		}
		return false
	}
	_, err := runCases(context.Background(), client, []Case{mustParse(t, caseOf(folderStep))}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "datawell_compare_") || strings.Contains(err.Error(), testPerson) {
		t.Errorf("the message: %v", err)
	}
}

func TestDeletedOnceOnly(t *testing.T) {
	w, client := newWorkspace(t)
	c := mustParse(t, caseOf(folderStep+`,{"name":"delete","call":"POST /api/2.0/workspace/delete","body":{"path":"/Users/{{me}}/{{run}}"},"readOnly":true}`))
	if _, err := runCases(context.Background(), client, []Case{c}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, call := range w.calls {
		if strings.HasSuffix(call, "/delete") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("deleted %d times: %v", count, w.calls)
	}
}

func TestTokenStaysWithTheWorkspace(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a redirect was followed") }))
	defer elsewhere.Close()
	w, client := newWorkspace(t)
	w.answer = func(rw http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		if r.URL.Path != "/api/2.0/moved" {
			return false
		}
		http.Redirect(rw, r, elsewhere.URL, http.StatusFound)
		return true
	}
	recording, err := runCases(context.Background(), client, []Case{mustParse(t, caseOf(`{"name":"moved","call":"GET /api/2.0/moved"}`))}, &bytes.Buffer{})
	if err != nil || recording.Cases[0].Steps[0].Status != 302 {
		t.Errorf("%+v, %v", recording, err)
	}
}

func TestCommand(t *testing.T) {
	w, _ := newWorkspace(t)
	server := httptest.NewServer(w)
	defer server.Close()
	env := func(name string) string {
		return map[string]string{"COMPARE_URL": server.URL, "COMPARE_TOKEN": testToken}[name]
	}
	folder := t.TempDir()
	first, second := filepath.Join(folder, "a.json"), filepath.Join(folder, "b.json")
	var out bytes.Buffer
	do := func(args ...string) error { return run(context.Background(), args, env, &out) }

	if err := do("record", "-name", "a", "-out", first, "-case", "errors"); err != nil {
		t.Fatal(err)
	}
	if err := do("record", "-name", "b", "-out", second, "-case", "errors"); err != nil {
		t.Fatal(err)
	}
	if err := do("diff", first, second); err != nil {
		t.Errorf("the same workspace twice: %v\n%s", err, out.String())
	}
	text, _ := os.ReadFile(second)
	changed := strings.Replace(strings.Replace(string(text), `"status": 404`, `"status": 400`, 1), `"message": "text"`, `"details": "list"`, 1)
	if err := os.WriteFile(second, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := do("diff", first, second); !errors.Is(err, errDifferent) {
		t.Errorf("a changed recording: %v", err)
	}
	for _, line := range []string{"the status is 404 in a, 400 in b", "message is text in a, missing in b", "details is missing in a, list in b", "3 differences"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("%q is missing in:\n%s", line, out.String())
		}
	}
	calls := len(w.calls)
	for _, args := range [][]string{{}, {"record"}, {"record", "-name", "a", "-out", filepath.Join(folder, "no", "c.json")},
		{"record", "-name", "a", "-out", first, "-case", "nope"}, {"diff", first}, {"diff", first, "nope.json"}} {
		if err := do(args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if len(w.calls) != calls {
		t.Error("a wrong command still sent requests")
	}
}

func TestWrongTokenWritesNothing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "a.json")
	env := func(name string) string {
		return map[string]string{"COMPARE_URL": server.URL, "COMPARE_TOKEN": testToken}[name]
	}
	err := run(context.Background(), []string{"record", "-name", "a", "-out", file}, env, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("the error: %v", err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Error("a file was written")
	}
}

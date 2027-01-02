package notebooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/packages"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

const second = 30 * time.Second // for what should come at once, on a busy machine

// bench is a database with people, a notebook and a running cluster of Mei's.
type bench struct {
	*Service
	t        *testing.T
	db       *pgxpool.Pool
	mei, ben auth.User
	notebook int64

	mu      sync.Mutex
	started []string // environment and packages of each Python
}

func (b *bench) exec(sql string, args ...any) {
	b.t.Helper()
	if _, err := b.db.Exec(context.Background(), sql, args...); err != nil {
		b.t.Fatal(err)
	}
}

func newBench(t *testing.T) *bench {
	t.Helper()
	// A few connections are enough, and the tests run side by side.
	config := storetest.New(t).Config()
	config.MaxConns = 4
	db, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	b := &bench{t: t, db: db}
	for name, u := range map[string]*auth.User{"mei": &b.mei, "ben": &b.ben} {
		if err := db.QueryRow(t.Context(), "INSERT INTO users (email, display_name, password_hash) VALUES ($1::text, $1::text, '') RETURNING user_id", name+"@example.com").Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow(t.Context(), "INSERT INTO workspace_objects (kind, parent_id, name) SELECT 'notebooks', object_id, 'n' FROM workspace_objects WHERE parent_id IS NULL LIMIT 1 RETURNING object_id").Scan(&b.notebook); err != nil {
		t.Fatal(err)
	}
	b.exec("INSERT INTO objects (kind, id) VALUES ('notebooks', $1)", strconv.FormatInt(b.notebook, 10))
	b.exec("INSERT INTO object_grants (kind, id, level, user_id) VALUES ('notebooks', $1, 'CAN_RUN', $2), ('notebooks', $1, 'CAN_RUN', $3)", strconv.FormatInt(b.notebook, 10), b.mei.ID, b.ben.ID)
	b.exec("INSERT INTO clusters (cluster_id, spec, name, size, person, creator, wanted, started_at) VALUES ('c', '{}', 'c', 'small', $1, $1, true, now())", b.mei.ID)
	b.exec("INSERT INTO objects (kind, id) VALUES ('clusters', 'c')")
	b.exec("INSERT INTO object_grants (kind, id, level, user_id) VALUES ('clusters', 'c', 'CAN_MANAGE', $1)", b.mei.ID)
	b.Service = &Service{DB: db, Compute: &compute.Service{DB: db}, Dial: func(_ context.Context, environment, folder string) (net.Conn, error) {
		b.mu.Lock()
		b.started = append(b.started, environment+" "+folder)
		b.mu.Unlock()
		return plain{program(t)}, nil
	}, pace: pace{look: 5 * time.Millisecond, beat: 20 * time.Millisecond, patience: time.Minute, renew: time.Hour, grace: time.Second, starting: time.Minute, merge: 5 * time.Millisecond}}
	t.Cleanup(func() { // every session ends before the database goes
		b.exec("UPDATE notebook_sessions SET ended_at = now() WHERE ended_at IS NULL")
		b.holding.Wait()
	})
	return b
}

// plain tells the program that there is no Spark.
type plain struct{ net.Conn }

func (p plain) Write(data []byte) (int, error) {
	n := len(data)
	_, err := p.Conn.Write(bytes.Replace(data, []byte(`"spark":"`+inside+`"`), []byte(`"spark":null`), 1))
	return n, err
}

// ask sends a request as somebody, and returns its status and answer.
func (b *bench) ask(u auth.User, do func(http.ResponseWriter, *http.Request, auth.User) error, query string, body any, run ...int64) (int, map[string]any) {
	b.t.Helper()
	data, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/?"+query, bytes.NewReader(data))
	r.SetPathValue("id", strconv.FormatInt(b.notebook, 10))
	if len(run) > 0 {
		r.SetPathValue("run", strconv.FormatInt(run[0], 10))
	}
	w := httptest.NewRecorder()
	if err := do(w, r, u); err != nil {
		return 0, map[string]any{"error": err.Error()}
	}
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// put runs cells as Mei, and returns their runs.
func (b *bench) put(cells ...string) (runs []int64) {
	b.t.Helper()
	all := []map[string]string{}
	for i, text := range cells {
		all = append(all, map[string]string{"cell": strconv.Itoa(i), "language": "PYTHON", "text": text})
	}
	code, got := b.ask(b.mei, b.run, "", map[string]any{"cluster_id": "c", "cells": all})
	if code != 200 {
		b.t.Fatalf("running gave %v", got)
	}
	for _, r := range got["runs"].([]any) {
		runs = append(runs, int64(r.(float64)))
	}
	return runs
}

func (b *bench) until(what string, good func() bool) {
	b.t.Helper()
	for end := time.Now().Add(second); !good(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			b.t.Fatalf("it never came to this: %s", what)
		}
	}
}

func (b *bench) state(run int64) (state string) {
	b.t.Helper()
	if err := b.db.QueryRow(context.Background(), "SELECT state FROM notebook_runs WHERE run_id = $1", run).Scan(&state); err != nil {
		b.t.Fatal(err)
	}
	return state
}

// said waits for the end of a run, and returns its state and text.
func (b *bench) said(run int64) string {
	b.t.Helper()
	b.until("run "+strconv.FormatInt(run, 10)+" ends", func() bool { s := b.state(run); return s != "QUEUED" && s != "RUNNING" })
	_, got := b.ask(b.mei, b.outputs, "", nil, run)
	text := b.state(run) + " "
	for _, o := range got["outputs"].([]any) {
		one := o.(map[string]any)
		for _, k := range []string{"text", "name", "message"} {
			if v, ok := one[k].(string); ok {
				text += v
			}
		}
		if one["kind"] == "packages" {
			data, _ := json.Marshal(one)
			text += string(data)
		}
	}
	return strings.TrimSpace(text)
}

func (b *bench) reason() (reason string) {
	b.t.Helper()
	if err := b.db.QueryRow(context.Background(), "SELECT CASE WHEN ended_at IS NULL THEN 'alive' ELSE reason END FROM notebook_sessions ORDER BY created_at DESC LIMIT 1").Scan(&reason); err != nil {
		b.t.Fatal(err)
	}
	return reason
}

func TestCellsRunInOrder(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	runs := b.put("x = 1", "x += 1; print(x)", "1 / 0", "print('never')")
	for i, want := range []string{"SUCCEEDED", "SUCCEEDED 2", "FAILED ZeroDivisionErrordivision by zero", "DROPPED"} {
		if got := b.said(runs[i]); got != want {
			t.Errorf("cell %d: %q", i, got)
		}
	}
	// The variables stay, in the same Python.
	if got := b.said(b.put("x")[0]); got != "SUCCEEDED 2" {
		t.Errorf("afterwards: %q", got)
	}
	if len(b.started) != 1 || b.started[0] != "c-1 " {
		t.Errorf("it started %q", b.started)
	}
	for text, want := range map[string]string{"%sh ls": "%sh yet", "%pip install x\nx": "alone", "%pip install x": "isn't set up", "%scala 1": "Python or SQL"} {
		if got := b.said(b.put(text)[0]); !strings.HasPrefix(got, "FAILED") || !strings.Contains(got, want) {
			t.Errorf("%q gave %q", text, got)
		}
	}
}

func TestOnlyWhoeverRanItSeesIt(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	run := b.put("'secret'")[0]
	b.said(run)
	if code, got := b.ask(b.ben, b.outputs, "", nil, run); code != 0 {
		t.Errorf("Ben gets %v", got)
	}
	if _, got := b.ask(b.ben, b.list, "", nil); len(got["runs"].([]any)) != 0 || len(got["sessions"].([]any)) != 0 {
		t.Errorf("Ben's list has %v", got)
	}
	if _, got := b.ask(b.mei, b.list, "", nil); len(got["runs"].([]any)) != 1 {
		t.Errorf("Mei's list has %v", got)
	}
	for _, level := range []string{"CAN_READ", "CAN_RUN"} { // the second one stays
		want := level == "CAN_RUN"
		b.exec("UPDATE object_grants SET level = $1 WHERE kind = 'notebooks' AND user_id = $2", level, b.ben.ID)
		if _, got := b.ask(b.ben, b.list, "", nil); got["may_run"] != want {
			t.Errorf("with %s, may_run is %v", level, got["may_run"])
		}
	}
	// Who saved it last, and nobody from before if that isn't known.
	b.exec("INSERT INTO workspace_contents (content_hash, content, size_bytes) VALUES ('\\x01', '\\x01', 1)")
	b.exec("INSERT INTO workspace_versions (object_id, version, language, content_hash, saved_by) VALUES ($1, 1, 'PYTHON', '\\x01', $2)", b.notebook, b.mei.ID)
	if _, got := b.ask(b.ben, b.list, "", nil); got["saved_by"] != "mei@example.com" || got["version"] != 1.0 {
		t.Errorf("version %v was saved by %v", got["version"], got["saved_by"])
	}
	b.exec("INSERT INTO workspace_versions (object_id, version, language, content_hash) VALUES ($1, 2, 'PYTHON', '\\x01')", b.notebook)
	if _, got := b.ask(b.ben, b.list, "", nil); got["saved_by"] != nil || got["version"] != 2.0 {
		t.Errorf("version %v was saved by %v", got["version"], got["saved_by"])
	}
	// Nor can Ben run anything in Mei's cluster, even if they may attach to it.
	b.exec("INSERT INTO object_grants (kind, id, level, user_id) VALUES ('clusters', 'c', 'CAN_MANAGE', $1)", b.ben.ID)
	if code, got := b.ask(b.ben, b.run, "", map[string]any{"cluster_id": "c", "cells": []map[string]string{{"cell": "a", "language": "PYTHON", "text": "1"}}}); code != 0 || !strings.Contains(got["error"].(string), "someone else") {
		t.Errorf("Ben's cell gave %v", got)
	}
}

func TestWhoMayNotRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	one := map[string]any{"cluster_id": "c", "cells": []map[string]string{{"cell": "a", "language": "PYTHON", "text": "1"}}}
	for name, c := range map[string][2]string{
		"only reads":             {"UPDATE object_grants SET level = 'CAN_READ' WHERE kind = 'notebooks'", "UPDATE object_grants SET level = 'CAN_RUN' WHERE kind = 'notebooks'"},
		"a cluster for SQL":      {"UPDATE clusters SET warehouse_id = (SELECT warehouse_id FROM warehouses LIMIT 1)", "UPDATE clusters SET warehouse_id = NULL"},
		"a job cluster":          {"UPDATE clusters SET job_run = 1", "UPDATE clusters SET job_run = NULL"},
		"a stopped cluster":      {"UPDATE clusters SET wanted = false", "UPDATE clusters SET wanted = true"},
		"an account that is off": {"UPDATE users SET active = false", "UPDATE users SET active = true"},
	} {
		b.exec(c[0])
		if code, got := b.ask(b.mei, b.run, "", one); code != 0 {
			t.Errorf("%s: %v", name, got)
		}
		b.exec(c[1])
	}
	if len(b.started) != 0 {
		t.Error("something started")
	}
}

func TestASessionEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ sql, reason string }{
		"the right is gone":     {"UPDATE object_grants SET level = 'CAN_READ' WHERE kind = 'notebooks'", "rights"},
		"the account is off":    {"UPDATE users SET active = false", "rights"},
		"another person has it": {"UPDATE clusters SET person = (SELECT user_id FROM users WHERE email = 'ben@example.com')", "rights"},
		"the cluster stopped":   {"UPDATE clusters SET wanted = false", "stopped"},
		"it started again":      {"UPDATE clusters SET run = 2", "stopped"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			runs := b.put("while True: pass", "1")
			b.until("it runs", func() bool { return b.state(runs[0]) == "RUNNING" && len(b.pythons()) == 1 })
			b.exec(c.sql)
			b.until("the session ends", func() bool { return b.reason() == c.reason })
			if got := b.state(runs[0]) + b.state(runs[1]); got != "FAILEDDROPPED" {
				t.Errorf("the cells are %s", got)
			}
			b.holding.Wait() // and with it, its Python
		})
	}
}

func (b *bench) pythons() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.started)
}

func TestInterrupting(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.said(b.put("x = 5")[0])
	runs := b.put("print('go', flush=True)\nwhile True: pass", "1")
	b.until("it says something", func() bool {
		_, got := b.ask(b.mei, b.outputs, "", nil, runs[0])
		return len(got["outputs"].([]any)) == 1
	})
	if code, got := b.ask(b.mei, b.interrupt, "", map[string]string{"cluster_id": "c"}); code != http.StatusNoContent {
		t.Fatal(got)
	}
	if got := b.said(runs[0]) + b.said(runs[1]); got != "INTERRUPTED goDROPPED" {
		t.Errorf("they ended as %q", got)
	}
	if got := b.said(b.put("x")[0]); got != "SUCCEEDED 5" {
		t.Errorf("afterwards: %q", got)
	}
}

func TestACrashAndARestart(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	if got := b.said(b.put("import os; os._exit(1)")[0]); !strings.Contains(got, "variables are gone") {
		t.Errorf("a crash says %q", got)
	}
	b.until("the session ends", func() bool { return b.reason() == "crashed" })
	b.said(b.put("x = 1")[0])
	if code, got := b.ask(b.mei, b.restart, "", map[string]string{"cluster_id": "c"}); code != http.StatusNoContent {
		t.Fatal(got)
	}
	if got := b.said(b.put("x")[0]); !strings.Contains(got, "NameError") {
		t.Errorf("after a restart: %q", got)
	}
	if n := len(b.pythons()); n != 3 {
		t.Errorf("%d started", n)
	}
}

func TestACellThatTakesTooLong(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.said(b.put("x = 1")[0])
	b.Compute.MaxRun = 300 * time.Millisecond
	if got := b.said(b.put("while True: pass")[0]); !strings.Contains(got, "longer than this server allows") {
		t.Errorf("it says %q", got)
	}
	if got := b.said(b.put("x")[0]); got != "SUCCEEDED 1" {
		t.Errorf("its variables are gone: %q", got)
	}
	// One that doesn't let itself be stopped.
	b.said(b.put("import re\nre.match('(a+)+$', 'a' * 60 + 'b')")[0])
	b.until("its Python ends", func() bool { return b.reason() == "crashed" })
}

func TestLimits(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.said(b.put("1")[0])
	b.exec("UPDATE notebook_runs SET bytes = $1", keepBytes)
	first := b.put("'new'")[0]
	b.said(first)
	var cleared, left int
	if err := b.db.QueryRow(t.Context(), "SELECT count(*) FILTER (WHERE cleared), (SELECT count(*) FROM notebook_outputs) FROM notebook_runs").Scan(&cleared, &left); err != nil || cleared != 1 || left != 1 {
		t.Errorf("%d cleared, %d outputs left, %v", cleared, left, err)
	}
	// What is stored is what is counted.
	var counted, stored int
	if err := b.db.QueryRow(t.Context(), "SELECT bytes, (SELECT sum(length(data::text)) FROM notebook_outputs o WHERE o.run_id = r.run_id) FROM notebook_runs r WHERE run_id = $1", first).Scan(&counted, &stored); err != nil || counted != stored || stored == 0 {
		t.Errorf("%d counted, %d stored, %v", counted, stored, err)
	}
	// Ten in one cluster.
	b.exec("UPDATE notebook_sessions SET ended_at = now()")
	for i := range mostSessions {
		b.exec("WITH u AS (INSERT INTO users (email, display_name, password_hash) VALUES ($1, '', '') RETURNING user_id) INSERT INTO notebook_sessions (person, notebook, cluster_id, environment) SELECT user_id, $2, 'c', 'c-1' FROM u", strconv.Itoa(i)+"@example.com", b.notebook)
	}
	if code, got := b.ask(b.mei, b.run, "", map[string]any{"cluster_id": "c", "cells": []map[string]string{{"cell": "a", "language": "PYTHON", "text": "1"}}}); code != 0 || !strings.Contains(got["error"].(string), "10 notebooks") {
		t.Errorf("one more gave %v", got)
	}
}

func TestTidy(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.exec("INSERT INTO notebook_sessions (person, notebook, cluster_id, environment, seen_at) VALUES ($1, $2, 'c', 'c-1', now() - interval '2 minutes')", b.mei.ID, b.notebook)
	b.exec("INSERT INTO notebook_sessions (person, notebook, cluster_id, environment) VALUES ($1, $2, 'c', 'c-1')", b.ben.ID, b.notebook)
	b.exec("INSERT INTO notebook_runs (session_id, cell, language, source, state) SELECT session_id, 'a', 'PYTHON', '', 'RUNNING' FROM notebook_sessions")
	b.exec("INSERT INTO notebook_sessions (person, notebook, cluster_id, environment, ended_at) VALUES ($1, $2, 'c', 'c-1', now() - interval '8 days')", b.mei.ID, b.notebook)
	if err := b.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	var all, over, failed int
	if err := b.db.QueryRow(t.Context(), "SELECT count(*), count(*) FILTER (WHERE reason = 'lost'), (SELECT count(*) FROM notebook_runs WHERE state = 'FAILED') FROM notebook_sessions").Scan(&all, &over, &failed); err != nil || all != 2 || over != 1 || failed != 1 {
		t.Errorf("%d sessions, %d lost, %d cells failed, %v", all, over, failed, err)
	}
}

// store has every package once, and refuses two versions of one.
type store struct{ given []string }

func (s *store) Target(context.Context) (string, error) { return "here", nil }
func (s *store) Resolve(_ context.Context, _ packages.Source, asked []string, _ []packages.Package) (all []packages.Package, err error) {
	seen := map[string]bool{}
	for _, line := range asked {
		name, version, _ := strings.Cut(line, "==")
		if seen[name] {
			return nil, fmt.Errorf("%w: %s can't have two versions", packages.ErrInvalid, name)
		}
		if seen[name] = true; version == "" {
			version = "1"
		}
		all = append(all, packages.Package{Name: name, Version: version, Hash: strings.Repeat("0", 64)})
	}
	return all, nil
}
func (s *store) Fetch(_ context.Context, _ packages.Source, all []packages.Package) (out []packages.Licence, err error) {
	for _, p := range all {
		out = append(out, packages.Licence{Name: p.Name, Version: p.Version, Licence: "MIT", Kind: packages.Open})
	}
	return out, nil
}
func (s *store) Give(_ context.Context, _ packages.Source, all []packages.Package, environment string) (string, error) {
	folder := ""
	for _, p := range all {
		folder += p.Name + p.Version
	}
	return folder, nil
}

func TestPip(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.Libraries = &libraries.Service{DB: b.db, Fetcher: &store{}}
	if got := b.said(b.put("%pip install pandas")[0]); !strings.Contains(got, `"name":"pandas"`) || strings.Contains(got, "restart") {
		t.Errorf("it says %q", got)
	}
	b.said(b.put("x = 1")[0])
	if got := b.said(b.put("%pip install pandas")[0]); strings.Contains(got, "restart") {
		t.Errorf("the same again: %q", got)
	}
	if got := b.said(b.put("%pip install 'pandas==2' lamp")[0]); !strings.Contains(got, `"restart":true`) {
		t.Errorf("another version: %q", got)
	}
	if got := b.said(b.put("x")[0]); got != "SUCCEEDED 1" {
		t.Errorf("it restarted by itself: %q", got)
	}
	b.ask(b.mei, b.restart, "", map[string]string{"cluster_id": "c"})
	b.said(b.put("1")[0])
	if got := b.pythons(); len(got) != 2 || got[0] != "c-1 pandas1" || got[1] != "c-1 lamp1pandas2" {
		t.Errorf("they started with %q", got)
	}
}

func TestReadingACell(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]work{
		"x":                                  {language: "python", text: "x"},
		"\n%sql\nSELECT 1":                   {language: "sql", text: "\n\nSELECT 1"},
		"%sql SELECT 1":                      {language: "sql", text: "SELECT 1"},
		"%python x":                          {language: "python", text: "x"},
		"%pip install A_b \"c>=1,<2\" # no":  {},
		"# why\n%pip install x":              {language: "python", text: "# why\n%pip install x"},
		"%pip install A_b \"c>=1,<2\"\n# ok": {install: []string{"A_b", "c>=1,<2"}},
	} {
		got, err := read("PYTHON", text)
		if (err != nil) != (want.language == "" && want.install == nil) || got.language != want.language || got.text != want.text || !slices.Equal(got.install, want.install) {
			t.Errorf("%q is %+v, %v", text, got, err)
		}
	}
	for _, text := range []string{"%pip", "%pip install", "%pip list", "%pip install -r x", "%pip install --index-url http://x y", "%pip install ./x", "%pip install git+https://x", "%time x"} {
		var said problem
		if _, err := read("PYTHON", text); !errors.As(err, &said) {
			t.Errorf("%q gave %v", text, err)
		}
	}
}

func TestACellWhoseClaimWasNotAnswered(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.said(b.put("x = 1")[0])
	var run int64
	if err := b.db.QueryRow(t.Context(), "INSERT INTO notebook_runs (session_id, cell, language, source, state) SELECT session_id, 'a', 'PYTHON', 'x', 'RUNNING' FROM notebook_sessions RETURNING run_id").Scan(&run); err != nil {
		t.Fatal(err)
	}
	if got := b.said(run); got != "SUCCEEDED 1" {
		t.Errorf("it says %q", got)
	}
}

func TestResultsThatCannotBeStored(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.exec("ALTER TABLE notebook_outputs ADD CHECK (data::text NOT LIKE '%poison%')")
	if got := b.said(b.put("print('poi' + 'son')")[0]); !strings.HasPrefix(got, "FAILED") || !strings.Contains(got, "couldn't be stored") {
		t.Errorf("it says %q", got)
	}
	var counted, stored int
	if err := b.db.QueryRow(t.Context(), "SELECT sum(bytes), (SELECT sum(length(data::text)) FROM notebook_outputs) FROM notebook_runs").Scan(&counted, &stored); err != nil || counted != stored {
		t.Errorf("%d counted, %d stored, %v", counted, stored, err)
	}
	// A cell that goes on meanwhile must not stay behind in a Python that is used again.
	run := b.put("import time\nwhile True: print('poi' + 'son', flush=True); time.sleep(0.01)")[0]
	if got := b.said(run); !strings.HasPrefix(got, "FAILED") {
		t.Errorf("it says %q", got)
	}
	b.until("the session ends", func() bool { return b.reason() == "lost" })
}

func TestASessionNeverMoves(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	var id string
	if err := pgx.BeginFunc(t.Context(), b.db, func(tx pgx.Tx) (err error) {
		id, err = open(t.Context(), tx, b.mei.ID, b.notebook, "c", "c-1", nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b.exec("INSERT INTO notebook_runs (session_id, cell, language, source) VALUES ($1, 'a', 'PYTHON', '1')", id)
	b.exec("UPDATE clusters SET run = 2") // before its first cell
	b.hold(t.Context(), id)
	if len(b.pythons()) != 0 || b.reason() != "stopped" {
		t.Errorf("it started %q and ended as %q", b.pythons(), b.reason())
	}
}

func TestALateInterruptLeavesTheNextCell(t *testing.T) {
	t.Parallel()
	h, stopped := &held{}, 0
	h.stoppable(2, func() { stopped++ })
	h.interruptRun(1)
	if stopped != 0 {
		t.Error("it stopped the wrong cell")
	}
	h.interruptRun(2)
	h.interruptRun(2)
	if stopped != 1 {
		t.Errorf("it was stopped %d times", stopped)
	}
}

func TestAnInterruptBeforeItsCell(t *testing.T) {
	t.Parallel()
	p, err := Start(t.Context(), program(t), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Interrupt(7); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), second)
	defer stop()
	if state, err := p.Run(ctx, Cell{ID: 7, Language: "python", Text: "while True: pass"}, func(Output) error { return nil }); err != nil || state != "interrupted" {
		t.Errorf("it ended as %q, %v", state, err)
	}
}

func TestNotebookStep(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	for _, tc := range []struct {
		second  string
		success bool
		cells   int
	}{
		{"dbutils.notebook.exit(x)", true, 2}, {"1/0", false, 2}, {"%pip install six==1.17.0", false, 1},
	} {
		content := fmt.Sprintf(`{"cells":[{"cell_type":"markdown","source":["ignored"]},{"cell_type":"code","source":["x = dbutils.widgets.get('a')"]},{"cell_type":"code","source":[%q]},{"cell_type":"code","source":["raise Exception()"]}]}`, tc.second)
		count := 0
		var result string
		err := b.RunStep(t.Context(), b.mei.ID, "c", "c-1", "PYTHON", []byte(content), map[string]string{"a": "yes"}, nil, nil, func(i int, outputs []Output) error {
			count++
			for _, o := range outputs {
				if o.Kind == "exit" {
					result = o.Text
				}
			}
			return nil
		})
		if (err == nil) != tc.success || count != tc.cells || tc.success && result != "yes" {
			t.Errorf("%s: %d cells, result %q, error %v", tc.second, count, result, err)
		}
	}
}

// A job names exact versions, so that what it runs doesn't change by itself.
func TestPipKeepsWhatAJobNames(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	content := `{"cells":[{"cell_type":"code","source":["%pip install six"]},{"cell_type":"code","source":["1"]}]}`
	err := b.RunStep(t.Context(), b.mei.ID, "c", "c-1", "PYTHON", []byte(content), nil, nil, []string{"six == 1.17.0"}, func(int, []Output) error { return nil })
	if !strings.Contains(JobError(err), "can't replace six==1.17.0") {
		t.Error(err)
	}
}

// The cluster restarted after the job had noted where the step runs.
func TestStepStaysInItsEnvironment(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	content := `{"cells":[{"cell_type":"code","source":["1"]}]}`
	err := b.RunStep(t.Context(), b.mei.ID, "c", "c-0", "PYTHON", []byte(content), nil, nil, nil, func(int, []Output) error { return nil })
	if !strings.Contains(JobError(err), "stopped") {
		t.Error(err)
	}
}

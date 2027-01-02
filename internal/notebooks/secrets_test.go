package notebooks

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/sealed"
	"github.com/occupysaas/datawell/internal/secrets"
)

// runWith runs a cell in Python that may ask for secrets.
func runWith(t *testing.T, p *Python, id int64, text string, ask func(context.Context, Asked) Answer) (shown, state string) {
	t.Helper()
	state, err := p.Run(t.Context(), Cell{ID: id, Language: "python", Text: text, Secrets: ask}, func(o Output) error {
		data, _ := json.Marshal(o)
		shown += string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return shown, state
}

func TestSecretsInTheRealProgram(t *testing.T) {
	t.Parallel()
	p, err := Start(t.Context(), program(t), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ask := func(_ context.Context, in Asked) Answer {
		switch in {
		case Asked{"get", "sales", "salt"}:
			return Answer{Value: []byte("TOPSECRET & ü")}
		case Asked{"get", "sales", "raw"}:
			return Answer{Value: []byte("\xff\x00\xfe\xfd")}
		case Asked{"list", "sales", ""}:
			return Answer{Names: []string{"raw", "salt"}}
		case Asked{"scopes", "", ""}:
			return Answer{Names: []string{"sales"}}
		case Asked{"get", "mine", "x"}:
			return Answer{Why: "refused", Problem: "You may not."}
		}
		return Answer{Why: "missing", Problem: "There is none."}
	}
	id := int64(0)
	says := func(text, state string, want ...string) {
		t.Helper()
		id++
		shown, ended := runWith(t, p, id, text, ask)
		if ended != state {
			t.Errorf("%s: %s, %s", text, ended, shown)
		}
		for _, one := range want {
			if !strings.Contains(shown, one) {
				t.Errorf("%s shows %s, without %s", text, shown, one)
			}
		}
		if strings.Contains(shown, "TOPSECRET") || strings.Contains(shown, "VE9QU0VDUkVU") || strings.Contains(shown, "fffe") || strings.Contains(shown, `xfe`) {
			t.Errorf("%s shows the secret: %s", text, shown)
		}
	}
	says(`s = dbutils.secrets.get(scope="sales", key="salt"); assert s == "TOPSECRET & ü"; len(s)`, "ok", "13")
	says(`assert dbutils.secrets.getBytes("sales", "raw") == b"\xff\x00\xfe\xfd"`, "ok")
	says(`dbutils.secrets.get("sales", "raw")`, "failed", "ValueError", "getBytes")
	says(`[k.key for k in dbutils.secrets.list("sales")], [s.name for s in dbutils.secrets.listScopes()]`, "ok", "(['raw', 'salt'], ['sales'])")
	says(`dbutils.secrets.get("sales", "none")`, "failed", "LookupError", "There is none.")
	says(`dbutils.secrets.get("mine", "x")`, "failed", "PermissionError", "You may not.")
	says(`dbutils.secrets.put("mine", "x")`, "failed", "AttributeError")
	// By accident, in every way that a cell shows something, also in a later cell.
	says(`print("a", s); s`, "ok", blacked)
	says("import sys, json, base64, html, time\nfor part in s: sys.stdout.write(part); sys.stdout.flush(); time.sleep(0.02)", "ok", blacked)
	says(`print(json.dumps(s), json.dumps(s, ensure_ascii=False), base64.b64encode(s.encode()).decode(), base64.b64encode(b"ada:" + s.encode()).decode())`, "ok", blacked)
	says(`displayHTML("<p>" + html.escape(s) + "</p>")`, "ok", blacked)
	says(`raise ValueError(s)`, "failed", blacked)
	says(`import os; os.write(1, s.encode()); os.write(2, s.encode())`, "ok", blacked)
	says(`dbutils.notebook.exit(s)`, "ok", blacked)
	says(`{s: [s]}`, "ok", blacked)
	says(`raw = dbutils.secrets.getBytes("sales", "raw"); print(raw, [raw], raw.hex(), s.encode()); raw`, "ok", blacked+"' [b'"+blacked+"'] "+blacked+" b'"+blacked)
	says(`print(s[:5], end=""); displayHTML("<b>x</b>"); print(s[5:])`, "ok", blacked)
	// Each answer comes before the next question, however fast these are.
	says("for i in range(900): dbutils.secrets.get('sales', 'salt')", "ok")
	// On purpose it is easy, as the guide says.
	says(`s[::-1]`, "ok", "TERCESPOT")
	// Several threads at once each get their own answer, and too many requests are refused.
	says("from concurrent.futures import ThreadPoolExecutor as T\nwith T(8) as e: got = list(e.map(lambda i: dbutils.secrets.get('sales', 'salt') if i % 2 else len(dbutils.secrets.list('sales')), range(100)))\nassert got == [2, s] * 50", "ok")
	says("for i in range(1000): dbutils.secrets.list('sales')\nprint('so far')\ndbutils.secrets.list('sales')", "failed", "so far", "1,000 times")
	says(`dbutils.secrets.list("sales")`, "ok", "salt")
	// Not when no cell runs.
	says("import threading, time\nsaid = []\ndef late():\n  time.sleep(0.3)\n  try: dbutils.secrets.list('sales')\n  except Exception as e: said.append(type(e).__name__)\nthreading.Thread(target=late).start()", "ok")
	time.Sleep(600 * time.Millisecond)
	says("said", "ok", "RuntimeError")

	// A server that is slow doesn't keep a cell from being stopped.
	id++
	waiting := make(chan struct{})
	go func() { <-waiting; _ = p.Interrupt(id) }()
	if _, state := runWith(t, p, id, "dbutils.secrets.get('sales', 'salt')", func(ctx context.Context, _ Asked) Answer {
		close(waiting)
		<-ctx.Done()
		return Answer{}
	}); state != "interrupted" {
		t.Errorf("a cell that waits for a secret: %s", state)
	}
	says(`dbutils.secrets.get("sales", "salt") == s`, "ok", "True")
}

// What comes from Python may be made up. It gets no more than answers, one at a time.
func TestMadeUpRequestsForSecrets(t *testing.T) {
	t.Parallel()
	asked := make(chan Asked, 5000)
	ask := func(_ context.Context, in Asked) Answer {
		asked <- in
		time.Sleep(time.Millisecond)
		return Answer{Value: []byte("TOPSECRET")}
	}
	var sent []any
	for i := range 3000 {
		sent = append(sent, object{"id": 1, "kind": "secret", "ask": i, "what": "get", "scope": "s", "key": "k", "person": 7, "text": "x"})
	}
	sent = append(sent, object{"id": 2, "kind": "secret", "what": "get"}, `{"id":1,"kind":"secret","ask":"x"}`, `{"id":1,"kind":"secret","scope":7}`,
		object{"id": 1, "kind": "secret", "what": "get", "scope": strings.Repeat("s", 1000)}, object{"id": 1, "kind": "text", "text": "end"})
	shown, state := runWith(t, lines(t, nil, sent...), 1, "", ask)
	if state != "ok" || !strings.Contains(shown, "end") {
		t.Errorf("%s, %s", state, shown)
	}
	if n := len(asked); n == 0 || n > mostAsked {
		t.Errorf("it asked %d times", n)
	}
	for len(asked) > 0 {
		if in := <-asked; in != (Asked{"get", "s", "k"}) {
			t.Errorf("it asked for %+v", in)
		}
	}
	// The next question can come before the server is done with the last one.
	var n atomic.Int32
	answered := make(chan struct{})
	p := lines(t, nil, sent[0], sent[1], sent[2], object{"id": 1, "kind": "text", "text": "end"})
	go func() {
		defer close(answered)
		for range 500 {
			if n.Load() == 3 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, err := p.Run(t.Context(), Cell{ID: 1, Secrets: func(context.Context, Asked) Answer { n.Add(1); return Answer{} }}, func(Output) error {
		<-answered
		return nil
	}); err != nil || n.Load() != 3 {
		t.Errorf("%d of 3 quick questions have an answer, %v", n.Load(), err)
	}
	// Nobody answers a cell that may not ask.
	if shown, state := runWith(t, lines(t, nil, sent[0]), 1, "", nil); state != "ok" || shown != "" {
		t.Errorf("without secrets: %s, %s", state, shown)
	}
}

func TestTooManySecretsToHide(t *testing.T) {
	t.Parallel()
	p := &Python{}
	all := make([][]byte, 101)
	for i := range all {
		raw := make([]byte, 64<<10)
		_, _ = rand.Read(raw)
		all[i] = []byte(hex.EncodeToString(raw))
	}
	value := func(i int) []byte { return all[i] }
	taken := 0
	for p.conceal(value(taken)) {
		if taken++; taken == 100 {
			t.Fatal("there is no limit")
		}
	}
	if taken < 2 || p.size > mostHidden {
		t.Errorf("%d secrets with %d bytes", taken, p.size)
	}
	// The largest that can be saved has room in a new Python, whatever is in it.
	random := make([]byte, 128<<10)
	_, _ = rand.Read(random)
	for name, one := range map[string][]byte{"bytes": random, "quotes": []byte(strings.Repeat(`"`, 128<<10-20) + " a/b & >>> \x01é c"), "a file": append(bytes.Repeat([]byte("0123456789abcde\n"), 8<<10)[:128<<10-2], "\n\n"...)} {
		if fresh := (&Python{}); !fresh.conceal(one) {
			t.Errorf("the largest of %s has no room", name)
		}
	}
	if !p.conceal(value(0)) { // it is hidden already
		t.Error("a known one is refused")
	}
	if got := p.clean(string(value(0))); got != blacked {
		t.Errorf("%d bytes show", len(got))
	}
}

func TestWhoseSecretsACellGets(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	key, err := sealed.Read(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	b.Secrets = &secrets.Service{DB: b.db, Key: key}
	scope := func(name string, person int64) (id int64) {
		t.Helper()
		if err := pgx.BeginFunc(t.Context(), b.db, func(tx pgx.Tx) error {
			if err := tx.QueryRow(t.Context(), "INSERT INTO secret_scopes (name) VALUES ($1) RETURNING scope_id", name).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec(t.Context(), "INSERT INTO secrets (scope_id, name, value) VALUES ($1, 'k', $2)", id, key.Seal(fmt.Sprintf("secret %d k", id), []byte("value of "+name))); err != nil {
				return err
			}
			return access.New(t.Context(), tx, "secret-scopes", fmt.Sprint(id), person, nil)
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine := scope("mei", b.mei.ID)
	scope("ben", b.ben.ID)
	reads := func() (n int) {
		t.Helper()
		if err := b.db.QueryRow(t.Context(), "SELECT count(*) FROM audit_entries WHERE category = 'secrets' AND action = 'read' AND object_name = 'k' AND actor = $1", fmt.Sprint(b.mei.ID)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, one := range []struct{ text, want string }{
		{"dbutils.secrets.get('mei', 'k')", "SUCCEEDED '" + blacked + "'"},
		{"len(dbutils.secrets.get('MEI', 'K'))", "SUCCEEDED 12"},
		{"[s.name for s in dbutils.secrets.listScopes()]", "SUCCEEDED ['mei']"},
		{"dbutils.secrets.get('ben', 'k')", "FAILED LookupErrorThere is no such scope, or you may not see it."},
		{"dbutils.secrets.get('none', 'k')", "FAILED LookupErrorThere is no such scope, or you may not see it."},
		{"dbutils.secrets.list('ben')", "FAILED LookupErrorThere is no such scope, or you may not see it."},
	} {
		if got := b.said(b.put(one.text)[0]); got != one.want {
			t.Errorf("%s: %q, not %q", one.text, got, one.want)
		}
	}
	if n := reads(); n != 1 {
		t.Errorf("the history has %d reads of one session", n)
	}
	// What is stored has no value, also of the cell before.
	b.said(b.put("s = dbutils.secrets.get('mei', 'k'); print(s); s")[0])
	var stored string
	if err := b.db.QueryRow(t.Context(), "SELECT coalesce(string_agg(x::text, ' '), '') || coalesce((SELECT string_agg(y::text, ' ') FROM notebook_outputs y), '') FROM notebook_runs x").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "value of") {
		t.Error("the database has the value")
	}
	// A right that ends counts from the next call, in the same Python.
	b.exec("DELETE FROM object_grants WHERE kind = 'secret-scopes' AND id = $1", fmt.Sprint(mine))
	if got := b.said(b.put("dbutils.secrets.get('mei', 'k')")[0]); !strings.Contains(got, "LookupError") {
		t.Errorf("without the right: %q", got)
	}

	// A job's step uses those of the account that it runs as.
	step := func(person int64, name string, argv []string) string {
		t.Helper()
		text := "print(len(dbutils.secrets.get('" + name + "', 'k')))\ndbutils.secrets.get('" + name + "', 'k')\nprint(dbutils.secrets.get('" + name + "', 'k'))"
		content := []byte(text)
		if argv == nil {
			content, _ = json.Marshal(map[string]any{"cells": []map[string]any{{"cell_type": "code", "source": []string{text}}}})
		}
		said := ""
		err := b.RunStep(t.Context(), person, "c", "c-1", "PYTHON", content, nil, argv, nil, func(_ int, all []Output) error {
			for _, o := range all {
				said += o.Text + o.Message
			}
			return nil
		})
		return fmt.Sprint(said, err)
	}
	b.exec("INSERT INTO object_grants (kind, id, level, user_id) VALUES ('secret-scopes', $1, 'READ', $2)", fmt.Sprint(mine), b.mei.ID)
	for _, argv := range [][]string{nil, {"load.py"}} {
		if got := step(b.mei.ID, "mei", argv); got != "12\n"+blacked+"\n<nil>" {
			t.Errorf("a step: %q", got)
		}
		if got := step(b.mei.ID, "ben", argv); !strings.Contains(got, "no such scope") {
			t.Errorf("a step with somebody else's: %q", got)
		}
	}
}

// Secrets that are nearly the same need little room, also for what they were cut from.
func TestAlikeSecretsNeedLittleMemory(t *testing.T) { // alone, because it looks at the whole memory
	p := &Python{}
	room := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := room()
	for i := range 100 {
		if !p.conceal([]byte(fmt.Sprintf("%08d", i) + strings.Repeat("A", 128<<10-8))) {
			t.Fatalf("no room for %d", i)
		}
	}
	if after := room(); after > before+64<<20 {
		t.Errorf("they take %d MiB", (after-before)>>20)
	}
	runtime.KeepAlive(p)
}

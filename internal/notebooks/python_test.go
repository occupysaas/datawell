package notebooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// program joins the real program, run on this machine, to a connection.
func program(t *testing.T) net.Conn {
	t.Helper()
	code, err := os.ReadFile("../runner/notebook.py")
	if err != nil {
		t.Fatal(err)
	}
	ours, its := net.Pipe()
	c := exec.Command("python3", "-I", "-c", string(code))
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.Stdout, c.Stderr = its, os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(in, its); _ = in.Close() }()
	done := make(chan struct{})
	go func() { _ = c.Wait(); _ = its.Close(); close(done) }()
	t.Cleanup(func() { _ = ours.Close(); <-done })
	return ours
}

func run(t *testing.T, p *Python, id int64, text string) (all []Output, state string) {
	t.Helper()
	state, err := p.Run(t.Context(), Cell{ID: id, Language: "python", Text: text}, func(o Output) error { all = append(all, o); return nil })
	if err != nil {
		t.Fatal(err)
	}
	return all, state
}

func TestTheRealProgram(t *testing.T) {
	t.Parallel()
	p, err := Start(t.Context(), program(t), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if all, state := run(t, p, 1, "x = 1\nx"); state != "ok" || len(all) != 1 || all[0].Text != "1\n" {
		t.Errorf("%+v, %s", all, state)
	}
	if all, state := run(t, p, 2, "1 / 0"); state != "failed" || len(all) != 1 || all[0].Name != "ZeroDivisionError" {
		t.Errorf("%+v, %s", all, state)
	}
	state, err := p.Run(t.Context(), Cell{ID: 3, Language: "python", Text: "print('go', flush=True)\nwhile True: pass"}, func(Output) error { return p.Interrupt(3) })
	if err != nil || state != "interrupted" {
		t.Errorf("%s, %v", state, err)
	}
	if all, _ := run(t, p, 4, "x"); len(all) != 1 || all[0].Text != "1\n" {
		t.Errorf("afterwards: %+v", all)
	}
	if _, err := p.Run(t.Context(), Cell{ID: 5, Language: "python", Text: "import os; os._exit(3)"}, func(Output) error { return nil }); !errors.Is(err, ErrEnded) {
		t.Errorf("it gave %v", err)
	}
	<-p.Ended()
}

// lines pretends to be Python: it answers each cell with these lines.
func lines(t *testing.T, settings map[string]string, all ...any) *Python {
	t.Helper()
	ours, its := net.Pipe()
	t.Cleanup(func() { ours.Close(); its.Close() })
	go func() {
		read := json.NewDecoder(its)
		var order struct {
			Do string
			ID int64
		}
		for read.Decode(&order) == nil {
			if order.Do == "start" {
				_, _ = io.WriteString(its, `{"id":null,"kind":"ready"}`+"\n")
			}
			if order.Do != "run" {
				continue
			}
			for _, one := range slices.Concat(all, []any{object{"id": 1, "kind": "done", "state": "ok"}}) {
				s, ok := one.(string)
				if !ok {
					data, _ := json.Marshal(one)
					s = string(data)
				}
				// What is said about cell 1 is about the one that runs.
				_, _ = io.WriteString(its, strings.ReplaceAll(s, `"id":1,`, fmt.Sprintf(`"id":%d,`, order.ID))+"\n")
			}
		}
	}()
	p, err := Start(t.Context(), ours, "", settings)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type object = map[string]any

func drawn(t *testing.T, width, height int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestNothingMadeUpGetsThrough(t *testing.T) {
	t.Parallel()
	small := drawn(t, 2, 2)
	wide := bytes.Clone(small)
	copy(wide[16:24], []byte{0, 1, 0, 0, 0, 1, 0, 0}) // it says 65536 × 65536; the sum is wrong too
	column := []object{{"name": "a", "type": "int"}}
	for name, c := range map[string]struct {
		sent any
		want string // the kinds that come through
	}{
		"text":                  {object{"id": 1, "kind": "text", "text": "a"}, "text"},
		"no JSON":               {"hello", ""},
		"a list":                {"[1]", ""},
		"an unknown kind":       {object{"id": 1, "kind": "script", "text": "a"}, ""},
		"another cell":          {object{"id": 2, "kind": "text", "text": "a"}, ""},
		"no cell":               {object{"kind": "text", "text": "a"}, ""},
		"another cell's end":    {object{"id": 2, "kind": "done", "state": "failed"}, ""},
		"ready again":           {object{"id": 1, "kind": "ready"}, ""},
		"our own kind":          {object{"id": 1, "kind": "dropped"}, ""},
		"a picture":             {object{"id": 1, "kind": "picture", "type": "image/png", "data": small}, "picture"},
		"a wrong type":          {object{"id": 1, "kind": "picture", "type": "image/svg+xml", "data": small}, ""},
		"not a picture":         {object{"id": 1, "kind": "picture", "type": "image/png", "data": []byte("<svg>")}, ""},
		"a damaged picture":     {object{"id": 1, "kind": "picture", "type": "image/png", "data": wide}, ""},
		"too many points":       {object{"id": 1, "kind": "picture", "type": "image/png", "data": drawn(t, 20_001, 1000)}, "dropped"},
		"a table":               {object{"id": 1, "kind": "table", "columns": column, "rows": [][]any{{"1"}, {nil}}}, "table"},
		"a row that is longer":  {object{"id": 1, "kind": "table", "columns": column, "rows": [][]any{{"1", "2"}}}, ""},
		"too many rows":         {object{"id": 1, "kind": "table", "columns": column, "rows": make([][]any, mostRows+1)}, "dropped"},
		"a table of numbers":    {object{"id": 1, "kind": "table", "columns": column, "rows": [][]any{{1}}}, ""},
		"a very long line":      {object{"id": 1, "kind": "text", "text": strings.Repeat("a", mostLine)}, "dropped"},
		"too much text":         {object{"id": 1, "kind": "text", "text": strings.Repeat("a", mostText+1)}, "dropped"},
		"an error that is long": {object{"id": 1, "kind": "error", "name": "E", "message": "m", "trace": strings.Repeat("a", mostText)}, "dropped error"},
	} {
		p := lines(t, nil, c.sent)
		all, state := run(t, p, 1, "")
		var kinds []string
		for _, o := range all {
			kinds = append(kinds, o.Kind)
		}
		if got := strings.Join(kinds, " "); got != c.want || state != "ok" {
			t.Errorf("%s: %q, %s", name, got, state)
		}
	}
}

func TestOneCellHasLimits(t *testing.T) {
	t.Parallel()
	var sent []any
	for range 5 {
		sent = append(sent, object{"id": 1, "kind": "text", "text": strings.Repeat("a", 400_000)})
	}
	for range 5 {
		sent = append(sent, object{"id": 1, "kind": "html", "html": strings.Repeat("a", 3_000_000)})
	}
	for range 5 {
		sent = append(sent, object{"id": 1, "kind": "error", "name": "E", "message": strings.Repeat("é", 600_000)})
	}
	all, _ := run(t, lines(t, nil, sent...), 1, "")
	said := map[string]int{}
	size := 0
	for _, o := range all {
		said[o.Kind]++
		size += len(o.Text) + len(o.HTML) + len(o.Message)
	}
	if said["text"] != 2 || said["html"] != 2 || said["dropped"] != 1 || said["error"] != 1 || size > mostBytes {
		t.Errorf("it let through %v, %d bytes", said, size)
	}
}

func TestKeysAreBlackedOut(t *testing.T) {
	t.Parallel()
	const key = "eyJhbGciOi.secret"
	settings := map[string]string{"spark.sql.catalog.main.token": key, "spark.sql.catalog.main.uri": "http://catalog:8080"}
	p := lines(t, settings,
		object{"id": 1, "kind": "text", "text": "a " + key + " http://catalog:8080 e"},
		object{"id": 1, "kind": "text", "text": "yJhbGciOi.secret b eyJh"}, // cut in two
		object{"id": 1, "kind": "error", "name": key, "message": key, "trace": key + "\x00"},
		object{"id": 1, "kind": "table", "columns": []object{{"name": key, "type": key}}, "rows": [][]any{{"x" + key}}},
		object{"id": 1, "kind": "html", "html": key, "text": key},
		object{"id": 1, "kind": "text", "text": "the end e"})
	all, _ := run(t, p, 1, "")
	whole, _ := json.Marshal(all)
	if strings.Contains(string(whole), "secret") || strings.Contains(string(whole), `\u0000`) {
		t.Errorf("it shows %s", whole)
	}
	var text string
	for _, o := range all {
		if o.Kind == "text" {
			text += o.Text
		}
	}
	if want := "a " + blacked + " http://catalog:8080 " + blacked + " b eyJhthe end e"; text != want {
		t.Errorf("the text is %q, not %q", text, want)
	}
	if err := p.Renew(map[string]string{"spark.sql.catalog.main.token": "another"}); err != nil {
		t.Fatal(err)
	}
	if got := p.clean(key + " another"); got != blacked+" "+blacked {
		t.Errorf("after a new one: %q", got)
	}
}

func TestStartingEnds(t *testing.T) {
	t.Parallel()
	for name, says := range map[string]string{"nothing": "", "an error": `{"kind":"error","message":"no Spark"}` + "\n", "the end": `{"kind":"ended","code":1}` + "\n"} {
		ours, its := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, its) }()
		go func() { _, _ = io.WriteString(its, says) }()
		ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if _, err := Start(ctx, ours, "", nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
		stop()
		if _, err := ours.Write([]byte("x")); err == nil {
			t.Errorf("%s: the connection stays open", name)
		}
	}
}

func TestWhatNobodyWaitsFor(t *testing.T) {
	t.Parallel()
	p := lines(t, nil, object{"id": 1, "kind": "text", "text": "a"}, object{"id": 1, "kind": "text", "text": "b"})
	stop := errors.New("no room")
	if _, err := p.Run(t.Context(), Cell{ID: 1}, func(Output) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("it gave %v", err)
	}
	// What was left of it doesn't block the next one.
	if all, state := run(t, p, 2, ""); state != "ok" || len(all) == 0 {
		t.Errorf("the next one gave %+v, %s", all, state)
	}
}

func TestKeysThatEndAsTheyBegin(t *testing.T) {
	t.Parallel()
	p := lines(t, map[string]string{"a.token": "abcXab", "b.token": "abcXabLonger", "c.token": "éab"},
		object{"id": 1, "kind": "text", "text": "1 abcXab"}, object{"id": 1, "kind": "text", "text": " 2 abc"},
		object{"id": 1, "kind": "text", "text": "Xab 3 abcXab"}, object{"id": 1, "kind": "text", "text": "Longer 4 abcXabLonger é"}, object{"id": 1, "kind": "text", "text": "ab ab"})
	all, _ := run(t, p, 1, "")
	text := ""
	for _, o := range all {
		text += o.Text
	}
	if want := "1 " + blacked + " 2 " + blacked + " 3 " + blacked + " 4 " + blacked + " " + blacked + " ab"; text != want {
		t.Errorf("the text is %q, not %q", text, want)
	}
}

func TestManySmallResults(t *testing.T) {
	t.Parallel()
	var sent []any
	for range mostOutputs {
		sent = append(sent, object{"id": 1, "kind": "error"})
	}
	sent = append(sent, object{"id": 1, "kind": "error", "name": "E", "message": strings.Repeat("\x01", 1<<20)})
	all, _ := run(t, lines(t, nil, sent...), 1, "")
	// The last ones say that something is missing, and why the cell failed.
	if len(all) != mostOutputs+2 || all[mostOutputs].Kind != "dropped" {
		t.Fatalf("%d came through", len(all))
	}
	if data, _ := json.Marshal(all[mostOutputs+1]); len(data) > 5<<10 || all[mostOutputs+1].Message == "" {
		t.Errorf("the last one has %d bytes", len(data))
	}
}

func TestWidgetsAndExit(t *testing.T) {
	p, err := Start(t.Context(), program(t), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, code := range []string{"dbutils.widgets.get('missing')", "dbutils.fs.ls('/')"} {
		if out, state := run(t, p, 1, code); state != "failed" || len(out) != 1 || out[0].Kind != "error" {
			t.Fatalf("%s: %+v", state, out)
		}
	}
	var exit Output
	state, err := p.Run(t.Context(), Cell{ID: 2, Language: "python", Parameters: map[string]string{"x": "ok"}, Text: "print('before'); dbutils.notebook.exit(dbutils.widgets.get('x') * 600000); raise Exception()"}, func(o Output) error {
		if o.Kind == "exit" {
			exit = o
		}
		return nil
	})
	if err != nil || state != "ok" || !exit.More || exit.Text != strings.Repeat("ok", 1<<19) {
		t.Fatalf("%s %v exit length %d", state, err, len(exit.Text))
	}
}

func TestJobTable(t *testing.T) {
	value := "private"
	table := Output{Kind: "table", Columns: []Column{{Name: value}}, Rows: [][]*string{{&value}}}
	out, err := JobTable(table, map[string]string{"catalog.token": value})
	if err != nil || len(out) != 1 || out[0].Columns[0].Name != blacked || *out[0].Rows[0][0] != blacked {
		t.Fatal(out, err)
	}
	table.Rows = make([][]*string, mostRows+1)
	if out, err = JobTable(table, nil); err != nil || len(out) != 1 || out[0].Kind != "dropped" {
		t.Fatal(out, err)
	}
}

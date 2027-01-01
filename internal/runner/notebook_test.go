package runner

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// python runs the program for notebooks on this machine, without Spark.
// deploy/engines/isolation/notebook.py does the same with it.
type python struct {
	t      *testing.T
	c      *exec.Cmd
	folder string // for temporary files
	in     io.WriteCloser
	out    *bufio.Scanner
	number int
}

type message struct {
	ID                         int
	Kind, Text, State, HTML    string
	Name, Message, Trace, Type string
	Data                       []byte
	Columns                    []struct{ Name, Type string }
	Rows                       [][]*string
	Code                       int
}

func newPython(t *testing.T) *python {
	t.Helper()
	code, err := os.ReadFile("notebook.py")
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("python3", "-I", "-c", string(code))
	temporary := t.TempDir()
	c.Env = append(os.Environ(), "TMPDIR="+temporary)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	p := &python{t: t, c: c, folder: temporary, in: in, out: bufio.NewScanner(out)}
	p.out.Buffer(nil, 64<<20)
	t.Cleanup(func() {
		_ = in.Close()
		_, _ = io.Copy(io.Discard, out)
		if c.ProcessState != nil { // the test waited
			return
		}
		if err := c.Wait(); err != nil && !t.Failed() && c.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Errorf("it ended with %v", err)
		}
	})
	p.send(map[string]any{"do": "start"})
	if m := p.next(); m.Kind != "ready" {
		t.Fatalf("it began with %+v", m)
	}
	return p
}

func (p *python) send(order map[string]any) {
	p.t.Helper()
	if err := json.NewEncoder(p.in).Encode(order); err != nil {
		p.t.Fatal(err)
	}
}

func (p *python) next() (m message) {
	p.t.Helper()
	if !p.out.Scan() {
		p.t.Fatalf("it ended: %v", p.out.Err())
	}
	if err := json.Unmarshal(p.out.Bytes(), &m); err != nil {
		p.t.Fatalf("%v in %.200q", err, p.out.Bytes())
	}
	return m
}

func (p *python) begin(text string) {
	p.number++
	p.send(map[string]any{"do": "run", "id": p.number, "language": "python", "text": text})
}

func (p *python) end() (all []message, state string) {
	p.t.Helper()
	for {
		m := p.next()
		if m.ID != p.number && m.Kind != "ended" {
			p.t.Errorf("cell %d got something of cell %d: %+v", p.number, m.ID, m)
		}
		if m.Kind == "done" || m.Kind == "ended" {
			return all, m.State
		}
		all = append(all, m)
	}
}

// says runs a cell and returns its text and how it ended.
func (p *python) says(text string) string {
	p.t.Helper()
	p.begin(text)
	all, state := p.end()
	var b strings.Builder
	for _, m := range all {
		b.WriteString(m.Text + m.Message)
	}
	return b.String() + state
}

func TestCellsOfANotebook(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	for text, want := range map[string]string{
		"1 + 1":                             "2\nok",
		"1 + 1;":                            "ok",
		"None":                              "ok",
		"":                                  "ok",
		"print('a')\n'b'":                   "a\n'b'\nok",
		"display('a', 2)":                   "a\n2\nok",
		"input()":                           "EOF when reading a linefailed",
		"1 +":                               "invalid syntax (<cell",
		"exit()":                            "This only ends the cell.",
		"import sys; sys.stderr.write('e')": "e1\nok",
		"print('\\udcff')":                  `\udcff` + "\nok",
		"import os; n = os.write(1, 'é'.encode()[:1]); n = os.write(1, 'é'.encode()[1:])": "éok",
		"import pickle\ndef f(): pass\nassert pickle.loads(pickle.dumps(f)) is f":         "ok",
	} {
		if got := p.says(text); !strings.Contains(got, want) {
			t.Errorf("%q gave %q, not %q", text, got, want)
		}
	}
	p.begin("def f():\n    raise ValueError('no')\nf()")
	all, state := p.end()
	if len(all) != 1 || state != "failed" || all[0].Name != "ValueError" || !strings.Contains(all[0].Trace, "raise ValueError('no')") || strings.Contains(all[0].Trace, "run_python") {
		t.Errorf("an error gave %+v, %s", all, state)
	}
	if got := p.says("x = 1") + p.says("x"); got != "ok1\nok" {
		t.Errorf("the next cell says %q", got)
	}
	big := p.says("print('é' * 200_000)")
	if big != strings.Repeat("é", 200_000)+"\nok" {
		t.Errorf("long output came with %d bytes", len(big))
	}
}

func TestPicturesAndPages(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	p.begin("class A:\n    def _repr_png_(self): return b'\\x89PNG'\nclass B:\n    def _repr_html_(self): return '<b>b</b>'\n    def __repr__(self): return 'b'\ndisplay(A())\ndisplayHTML('<i>c</i>')\nB()")
	all, state := p.end()
	if state != "ok" || len(all) != 3 || string(all[0].Data) != "\x89PNG" || all[0].Type != "image/png" || all[1].HTML != "<i>c</i>" || all[2].HTML != "<b>b</b>" || all[2].Text != "b" {
		t.Errorf("they came as %+v, %s", all, state)
	}
	if got := p.says("B"); !strings.HasSuffix(got, "B'>\nok") {
		t.Errorf("the class itself says %q", got)
	}
}

func TestFiguresOfACell(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	p.says(`import sys, types
class Figure:
    def savefig(self, out, **_): out.write(b"\x89PNG")
Figure.__module__ = "matplotlib.figure"
plots = sys.modules["matplotlib.pyplot"] = types.ModuleType("matplotlib.pyplot")
there = {}
plots.get_fignums, plots.figure = lambda: list(there), there.get
plots.close = lambda what: there.clear()`)
	p.begin("there[1] = Figure()\nNone")
	if all, state := p.end(); state != "ok" || len(all) != 1 || all[0].Kind != "picture" {
		t.Errorf("it gave %+v, %s", all, state)
	}
	p.says("there[1] = Figure()\n1 / 0")
	if got := p.says("1"); got != "1\nok" {
		t.Errorf("the next cell says %q", got)
	}
	if got := p.says("close = plots.close\ndef stop(what): raise SystemExit\nplots.close = stop") + p.says("plots.close = close\n2"); got != "ok2\nok" {
		t.Errorf("a figure that can't be closed gives %q", got)
	}
	p.begin("None")
	if all, _ := p.end(); len(all) != 0 {
		t.Errorf("a figure came again: %+v", all)
	}
}

func TestStoppingACell(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	p.says("x = 7")
	p.begin("print('go', flush=True)\nwhile True: pass")
	if m := p.next(); m.Text != "go\n" {
		t.Fatalf("it said %+v", m)
	}
	p.send(map[string]any{"do": "interrupt", "id": p.number - 1}) // an old one, which has ended
	p.send(map[string]any{"do": "interrupt", "id": p.number})
	if all, state := p.end(); state != "interrupted" || len(all) != 0 {
		t.Errorf("it ended %s with %+v", state, all)
	}
	p.send(map[string]any{"do": "interrupt", "id": p.number})
	if got := p.says("import time; time.sleep(0.2); x"); got != "7\nok" {
		t.Errorf("the next cell says %q", got)
	}
	// Before it began.
	p.send(map[string]any{"do": "interrupt", "id": p.number + 1})
	if got := p.says("while True: pass"); got != "interrupted" {
		t.Errorf("it ended as %q", got)
	}
}

func TestStoppingWhileItSends(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	for range 5 {
		p.begin("for i in range(1000): display('x' * 60_000)")
		p.next()
		p.send(map[string]any{"do": "interrupt", "id": p.number})
		time.Sleep(50 * time.Millisecond) // it waits in the middle of a message, because nobody reads
		if _, state := p.end(); state != "interrupted" {
			t.Errorf("it ended as %q", state)
		}
		if got := p.says("1"); got != "1\nok" {
			t.Errorf("the next cell says %.100q", got)
		}
	}
}

func TestAProgramThatEndsPython(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	p.begin("import os; os._exit(3)")
	if m := p.next(); m.Kind != "ended" || m.Code != 3 {
		t.Errorf("it said %+v", m)
	}
}

func TestKillingTheFirstProcess(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	p.begin("print('go', flush=True)\nwhile True: pass")
	p.next()
	if err := p.c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// Its output ends only when nobody holds it any more.
	for p.out.Scan() {
	}
}

func TestNothingStaysOfANotebook(t *testing.T) {
	t.Parallel()
	p := newPython(t)
	file := t.TempDir() + "/alive"
	write := "while :; do date +%N >" + file + "; sleep 0.05; done"
	p.says("import subprocess\nsubprocess.Popen(['sh', '-c', '''" + write + "'''], start_new_session=True)\nNone")
	p.begin("import re\nre.match('(a+)+$', 'a' * 60 + 'b')") // too busy to listen
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(file); err != nil {
		t.Fatal("the program never ran, so this would prove nothing")
	}
	folders := func() int {
		found, _ := filepath.Glob(p.folder + "/notebook-*")
		return len(found)
	}
	if folders() != 1 {
		t.Fatal("its own folder isn't there, so this would prove nothing")
	}
	_ = p.in.Close()
	for p.out.Scan() {
	}
	if err := p.c.Wait(); err != nil || folders() != 0 {
		t.Errorf("it ended with %v and left %d folders", err, folders())
	}
	before, _ := os.ReadFile(file)
	time.Sleep(300 * time.Millisecond)
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Error("a program that a cell started goes on")
	}
}

func TestFileArgumentsAndExit(t *testing.T) {
	p := newPython(t)
	for _, code := range []string{"", "0", "7"} {
		p.number++
		p.send(map[string]any{"do": "run", "id": p.number, "argv": []string{"demo.py", "two words"}, "text": "import sys\nassert __name__=='__main__' and sys.argv==['demo.py','two words']\nsys.exit(" + code + ")"})
		out, state := p.end()
		if code == "7" {
			if state != "failed" || len(out) != 1 || !strings.Contains(out[0].Trace, "demo.py\", line 3") || !strings.Contains(out[0].Message, "7") {
				t.Fatalf("%s %+v", state, out)
			}
		} else if state != "ok" {
			t.Fatalf("%s %+v", state, out)
		}
	}
}

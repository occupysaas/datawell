// Package notebooks runs the cells of notebooks.
package notebooks

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // to read how large a picture is
	_ "image/png"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/occupysaas/datawell/internal/packages"
)

const (
	mostLine    = 8 << 20 // of what comes from Python at once
	mostText    = 1 << 20 // of one cell, with errors
	mostBytes   = 8 << 20 // of one cell, in all
	mostPicture = 5 << 20
	mostPoints  = 20_000_000
	mostRows    = 1000
	mostOutputs = 500 // of one cell, apart from text
	mostColumns = 10_000
	keyLasts    = 2 * time.Hour // longer than any key
	sending     = 30 * time.Second
)

// ErrEnded says that the notebook's Python is gone.
var ErrEnded = errors.New("the notebook's Python ended")

// Output is one thing that a cell shows. Kind decides which of the others are there.
type Output struct {
	Kind    string      `json:"kind"` // text, error, table, picture, html, packages or dropped
	Text    string      `json:"text,omitzero"`
	Name    string      `json:"name,omitzero"`
	Message string      `json:"message,omitzero"`
	Trace   string      `json:"trace,omitzero"`
	Columns []Column    `json:"columns,omitzero"`
	Rows    [][]*string `json:"rows,omitzero"`
	More    bool        `json:"more,omitzero"`
	Type    string      `json:"type,omitzero"` // of a picture
	Data    []byte      `json:"data,omitzero"`
	HTML    string      `json:"html,omitzero"`
	// Only the server says these. Python can't.
	Packages []packages.Licence `json:"packages,omitzero"`
	Restart  bool               `json:"restart,omitzero"`
}

// Column is one of a table.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Cell is something to run.
type Cell struct {
	Argv       []string          `json:"argv,omitempty"`
	Parameters map[string]string `json:"parameters,omitempty"`
	ID         int64             `json:"id"`
	Number     int               `json:"number,omitzero"` // as its errors name it
	Language   string            `json:"language"`        // python or sql
	Text       string            `json:"text"`
	Settings   map[string]string `json:"settings,omitzero"` // for Spark, with a new key
	// Secrets answers for the account that the cell runs as.
	Secrets func(context.Context, Asked) Answer `json:"-"`
}

// Python is a running notebook. People's code runs in the same Python, so whatever it
// sends may be made up: it can decide what its own cells show, and nothing else.
type Python struct {
	conn  net.Conn
	write sync.Mutex
	ended chan struct{} // closed when nothing more comes
	busy  chan struct{} // one cell at a time

	mu     sync.Mutex
	cell   int64
	came   chan message
	over   chan struct{}        // closed when nobody waits for the cell any more
	hidden map[string]time.Time // the keys for tables, and when they came

	secrets map[string]bool // in every form to look for, until Python ends
	size    int             // of all these
	keys    []group         // finds the keys for tables
	words   []group         // finds the secrets
}

type message struct {
	ID    *int64 `json:"id"`
	State string `json:"state"`
	Ask   int64  `json:"ask"`
	Asked
	Output
	large bool
}

// Start begins a notebook on a connection from the runner. spark is where its Spark is.
func Start(ctx context.Context, conn net.Conn, spark string, settings map[string]string) (*Python, error) {
	p := &Python{conn: conn, ended: make(chan struct{}), busy: make(chan struct{}, 1), hidden: map[string]time.Time{}}
	stop := context.AfterFunc(ctx, p.Close)
	p.hide(settings)
	order := map[string]any{"do": "start", "settings": settings}
	if spark != "" {
		order["spark"] = spark
	}
	err := p.send(order)
	from := bufio.NewReaderSize(conn, 64<<10)
	for err == nil {
		var m message
		if m, err = next(from); err != nil || m.Kind == "ready" {
			break
		}
		switch m.Kind {
		case "error":
			err = fmt.Errorf("it couldn't begin: %s", p.clean(m.Message))
		case "ended":
			err = ErrEnded
		}
	}
	if !stop() {
		err = context.Cause(ctx)
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	go p.read(from)
	return p, nil
}

// Close ends Python, and what it started.
func (p *Python) Close() { _ = p.conn.Close() }

// Ended is closed once Python is gone.
func (p *Python) Ended() <-chan struct{} { return p.ended }

func (p *Python) send(order any) error {
	p.write.Lock()
	defer p.write.Unlock()
	// Python always listens. One that doesn't can't be stopped either.
	_ = p.conn.SetWriteDeadline(time.Now().Add(sending))
	err := json.NewEncoder(p.conn).Encode(order)
	if err != nil {
		p.Close() // half an order may have gone
	}
	return err
}

// next reads one line. What is too large is thrown away, and says so.
func next(from *bufio.Reader) (m message, err error) {
	var line []byte
	size := 0
	for {
		part, err := from.ReadSlice('\n')
		if size += len(part); size <= mostLine {
			line = append(line, part...)
		}
		if err == nil {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) {
				err = ErrEnded
			}
			return m, err
		}
	}
	if size > mostLine {
		return message{large: true}, nil
	}
	if json.Unmarshal(line, &m) != nil {
		return message{}, nil // it has no kind, so nobody looks at it
	}
	return m, nil
}

func (p *Python) read(from *bufio.Reader) {
	defer close(p.ended)
	defer p.Close()
	for {
		m, err := next(from)
		if err != nil || m.Kind == "ended" {
			return
		}
		p.mu.Lock()
		cell, came, over := p.cell, p.came, p.over
		p.mu.Unlock()
		// A thread that an earlier cell left may still print.
		if came == nil || !m.large && (m.ID == nil || *m.ID != cell) {
			continue
		}
		select {
		case came <- m:
		case <-over:
		}
	}
}

// Run runs a cell, and calls each for what it shows. state is ok, failed or interrupted.
// If ctx ends, the cell goes on: close Python, or interrupt the cell and wait.
func (p *Python) Run(ctx context.Context, c Cell, each func(Output) error) (state string, err error) {
	select {
	case p.busy <- struct{}{}:
		defer func() { <-p.busy }()
	default:
		return "", errors.New("another cell runs")
	}
	p.hide(c.Settings)
	came, over := make(chan message), make(chan struct{})
	p.mu.Lock()
	p.cell, p.came, p.over = c.ID, came, over
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.came = nil
		p.mu.Unlock()
		close(over)
	}()
	// Python may be sending too, so this must not wait for it to listen.
	sent := make(chan error, 1)
	go func() {
		sent <- p.send(struct {
			Do string `json:"do"`
			Cell
		}{"run", c})
	}()
	s := sieve{p: p, each: each}
	asking, stop := context.WithCancel(ctx)
	defer stop()
	// Python waits for each answer before it asks again, unless a cell was interrupted. So
	// there is room for all that it means, and what is made up finds none and is dropped.
	asked, requests := 0, make(chan func(), 8)
	defer close(requests)
	go func() {
		for answer := range requests {
			answer()
		}
	}()
	for {
		select {
		case m := <-came:
			if m.Kind == "done" {
				switch m.State {
				case "ok", "failed", "interrupted":
				default:
					m.State = "failed"
				}
				return m.State, s.flush()
			}
			if m.Kind == "secret" {
				if len(requests) == cap(requests) { // only this puts something in
					continue
				}
				ask := c.Secrets
				if asked++; asked > mostAsked {
					ask = func(context.Context, Asked) Answer {
						return Answer{Why: "failed", Problem: "One cell can ask for secrets 1,000 times. Keep them in a variable."}
					}
				}
				requests <- func() { p.answer(asking, ask, m) }
				continue
			}
			if err := s.take(m); err != nil {
				return "", err
			}
		case err := <-sent:
			if err != nil {
				return "", errors.Join(ErrEnded, err)
			}
			sent = nil
		case <-p.ended:
			return "", errors.Join(s.flush(), ErrEnded)
		case <-ctx.Done():
			return "", context.Cause(ctx)
		}
	}
}

// Interrupt stops a cell. It does nothing if that one has ended.
func (p *Python) Interrupt(cell int64) error {
	return p.send(map[string]any{"do": "interrupt", "id": cell})
}

// Renew gives Spark new settings, also while a cell runs.
func (p *Python) Renew(settings map[string]string) error {
	p.hide(settings)
	return p.send(map[string]any{"do": "settings", "settings": settings})
}

// hide remembers keys, so that they don't show up in results by accident.
func (p *Python) hide(settings map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	before := slices.Sorted(maps.Keys(p.hidden))
	now := time.Now()
	for key, since := range p.hidden {
		if now.Sub(since) > keyLasts {
			delete(p.hidden, key)
		}
	}
	for name, value := range settings {
		if strings.HasSuffix(name, ".token") && value != "" {
			p.hidden[value] = now
		}
	}
	if after := slices.Sorted(maps.Keys(p.hidden)); !slices.Equal(before, after) {
		p.keys = grow(nil, after)
	}
}

// clean blacks out keys and secrets, and takes out what PostgreSQL can't keep.
func (p *Python) clean(s string) string {
	var b blackout
	b.look(p.lookFor())
	return storable(b.take(s) + b.rest())
}

func storable(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

// lookFor returns what mustn't show up now.
func (p *Python) lookFor() []group {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Concat(p.keys, p.words)
}

// sieve lets through what a cell may show.
type sieve struct {
	exited      bool
	p           *Python
	each        func(Output) error
	black       blackout // for text, which comes in pieces
	text, bytes int
	count       int // apart from text
	dropped     bool
	late        bool // an error came after there was no more room
}

func (s *sieve) take(m message) error {
	if m.Kind == "text" {
		s.black.look(s.p.lookFor())
		return s.pass(Output{Kind: "text", Text: storable(s.black.take(m.Text))})
	}
	// Text that is held back waits on. Shown now, it and its other half would stand next to
	// each other wherever only the text is shown, such as in the log of a job.
	clean := s.p.clean
	var out Output
	switch m.Kind {
	case "exit":
		value := clean(m.Text)
		more := m.More || len(value) > 1<<20
		if len(value) > 1<<20 {
			value = strings.ToValidUTF8(value[:1<<20], "")
		}
		if s.exited {
			return nil
		}
		s.exited = true
		return s.each(Output{Kind: m.Kind, Text: value, More: more})
	case "error":
		out = Output{Kind: m.Kind, Name: clean(m.Name), Message: clean(m.Message), Trace: clean(m.Trace)}
	case "html":
		out = Output{Kind: m.Kind, HTML: clean(m.HTML), Text: clean(m.Text)}
	case "picture":
		size, kind, err := image.DecodeConfig(bytes.NewReader(m.Data))
		if err != nil || "image/"+kind != m.Type {
			return nil
		}
		if len(m.Data) > mostPicture || size.Width > mostPoints || size.Height > mostPoints || size.Width*size.Height > mostPoints {
			return s.drop()
		}
		out = Output{Kind: m.Kind, Type: m.Type, Data: m.Data}
	case "table":
		if len(m.Columns) == 0 || len(m.Columns) > mostColumns || len(m.Rows) > mostRows {
			return s.drop()
		}
		out = Output{Kind: m.Kind, More: m.More, Columns: make([]Column, len(m.Columns)), Rows: make([][]*string, len(m.Rows))}
		for i, c := range m.Columns {
			out.Columns[i] = Column{clean(c.Name), clean(c.Type)}
		}
		for i, row := range m.Rows {
			if len(row) != len(m.Columns) {
				return nil
			}
			out.Rows[i] = make([]*string, len(row))
			for j, v := range row {
				if v != nil {
					v := clean(*v)
					out.Rows[i][j] = &v
				}
			}
		}
	default:
		if m.large {
			return s.drop()
		}
		return nil
	}
	return s.pass(out)
}

// flush shows text that was held back, because the cell has ended.
func (s *sieve) flush() error {
	s.black.look(s.p.lookFor())
	return s.pass(Output{Kind: "text", Text: storable(s.black.rest())})
}

func (s *sieve) pass(o Output) error {
	if o.Kind == "text" && o.Text == "" {
		return nil
	}
	whole, err := json.Marshal(o)
	if err != nil {
		return err
	}
	size, text := len(whole), len(o.Text)+len(o.Name)+len(o.Message)+len(o.Trace)
	if o.Kind != "text" { // pieces of text are put together
		s.count++
	}
	if s.text+text > mostText || s.bytes+size > mostBytes || s.count > mostOutputs {
		if o.Kind == "error" && !s.late && len(o.Name) < 1<<10 { // why it failed matters most
			s.late = true
			o.Trace, o.Message = "", strings.ToValidUTF8(o.Message[:min(len(o.Message), 4<<10)], "")
			for whole, _ := json.Marshal(o); len(whole) > 5<<10; whole, _ = json.Marshal(o) { // some signs become longer
				o.Name, o.Message = strings.ToValidUTF8(o.Name[:len(o.Name)/2], ""), strings.ToValidUTF8(o.Message[:len(o.Message)/2], "")
			}
			if err := s.drop(); err != nil {
				return err
			}
			return s.each(o)
		}
		return s.drop()
	}
	s.text, s.bytes = s.text+text, s.bytes+size
	return s.each(o)
}

// drop says once that something is missing.
func (s *sieve) drop() error {
	if s.dropped {
		return nil
	}
	s.dropped = true
	return s.each(Output{Kind: "dropped"})
}

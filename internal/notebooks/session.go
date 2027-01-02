package notebooks

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/libraries"
)

// inside is where Spark is for what runs in the same environment.
const inside = "sc://127.0.0.1:15002"

type pace struct {
	look     time.Duration // between looks for new cells and for somebody who stops them
	beat     time.Duration // between checks of the rights, and signs that the session is held
	patience time.Duration // with a database that doesn't answer
	renew    time.Duration // between keys while one cell runs
	grace    time.Duration // for a cell that should stop
	starting time.Duration // for Python
	merge    time.Duration // for which text is collected
}

var usual = pace{look: time.Second, beat: 10 * time.Second, patience: Patience, renew: 25 * time.Minute, grace: 10 * time.Second, starting: 2 * time.Minute, merge: 300 * time.Millisecond}

// over is why a session ends. It is a reason in the table, or empty if somebody else ended it.
type over string

func (o over) Error() string { return "the session ended: " + string(o) }

var (
	errInterrupted = errors.New("it was interrupted")
	errDropped     = errors.New("the cell was dropped")
)

// held is a session that this server holds. One goroutine runs its cells, and another
// looks whether it may go on.
type held struct {
	job        bool
	parameters map[string]string
	argv       []string
	own        []string
	*Service
	pace
	id               string
	person, notebook int64
	cluster          string

	unconfirmed bool // the last cell didn't say how it ended
	stopped     bool // and we had begun to stop it by then
	python      *Python
	environment string
	list        string // of the packages that Python has

	mu   sync.Mutex
	run  int64
	stop func() // stops the cell that runs

	noted map[string]bool // secrets that the history has for this session
}

type task struct {
	id               int64
	number           int
	language, source string
}

// hold runs the cells of a session until it ends.
func (s *Service) hold(ctx context.Context, id string) {
	h := &held{Service: s, pace: s.pace, id: id}
	if h.look == 0 {
		h.pace = usual
	}
	first, done := context.WithTimeout(ctx, h.patience)
	err := s.DB.QueryRow(first, "SELECT person, notebook, cluster_id, environment FROM notebook_sessions WHERE session_id = $1", id).Scan(&h.person, &h.notebook, &h.cluster, &h.environment)
	done()
	if err != nil {
		slog.Error("could not begin a notebook's session", "session", id, "error", err) // Tidy ends it
		return
	}
	ctx, cancel := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	go func() { defer close(watched); h.watch(ctx, cancel) }()
	why := h.work(ctx)
	cancel(why)
	<-watched
	if h.python != nil {
		h.python.Close()
	}
	var reason over
	if !errors.As(why, &reason) || reason == "" {
		return
	}
	ctx, done = context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer done()
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return end(ctx, tx, id, string(reason)) }); err != nil {
		slog.Error("could not note that a notebook's session ended", "session", id, "error", err)
	}
}

// watch ends the session when it may not go on, and passes on who interrupts a cell.
func (h *held) watch(ctx context.Context, cancel context.CancelCauseFunc) {
	noted, said := time.Now(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(h.look):
		}
		asked := time.Now()
		once, stop := context.WithTimeout(ctx, h.beat)
		err := h.check(once, asked.Sub(said) > h.beat)
		stop()
		var reason over
		switch {
		case errors.As(err, &reason):
			cancel(reason)
			return
		case err == nil:
			if noted = asked; asked.Sub(said) > h.beat {
				said = asked
			}
		case time.Since(noted) > h.patience:
			cancel(over("lost"))
			return
		}
	}
}

func (h *held) check(ctx context.Context, whole bool) error {
	var alive bool
	var interrupted []int64
	if err := h.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM notebook_sessions WHERE session_id = $1 AND ended_at IS NULL),
		ARRAY(SELECT run_id FROM notebook_runs WHERE session_id = $1 AND state = 'RUNNING' AND interrupted_at IS NOT NULL)`, h.id).Scan(&alive, &interrupted); err != nil {
		return err
	}
	if !alive {
		return over("")
	}
	for _, run := range interrupted {
		h.interruptRun(run)
	}
	if !whole {
		return nil
	}
	var refused *httpapi.Error
	if err := may(ctx, h.DB, h.person, h.notebook, h.cluster); errors.As(err, &refused) {
		return over("rights")
	} else if err != nil {
		return err
	}
	if _, err := h.DB.Exec(ctx, "UPDATE notebook_sessions SET seen_at = now() WHERE session_id = $1", h.id); err != nil {
		return err
	}
	now, err := compute.Environment(ctx, h.DB, h.cluster)
	if err == nil && now != h.environment {
		return over("stopped")
	}
	return err
}

func (h *held) interruptRun(run int64) {
	h.mu.Lock()
	var stop func()
	if h.run == run { // or the next cell runs already
		stop, h.stop = h.stop, nil // once is enough
	}
	h.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// stoppable says how the cell that runs can be stopped from now on.
func (h *held) stoppable(run int64, stop func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.run, h.stop = run, stop
}

// work runs cells as they come, and says why it ended.
func (h *held) work(ctx context.Context) error {
	for {
		t, err := h.next(ctx)
		if err == nil && t != nil {
			if err := h.cell(ctx, *t); err != nil {
				return err
			}
			continue
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("could not look for a notebook's cells", "session", h.id, "error", err)
		}
		var ended <-chan struct{}
		if h.python != nil {
			ended = h.python.Ended()
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-ended:
			return over("crashed")
		case <-time.After(h.look):
		}
	}
}

// next takes a cell from the queue, or nil. Nothing runs now, so one that is marked as
// running was taken before, but the database's answer never came.
func (h *held) next(ctx context.Context) (t *task, err error) {
	err = pgx.BeginFunc(ctx, h.DB, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx, "SELECT run_id FROM notebook_runs WHERE session_id = $1 AND finished_at IS NULL ORDER BY run_id LIMIT 1", h.id).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		one := task{id: id}
		err = tx.QueryRow(ctx, "UPDATE notebook_sessions SET runs = runs + 1 WHERE session_id = $1 AND ended_at IS NULL RETURNING runs", h.id).Scan(&one.number)
		if err == nil {
			err = tx.QueryRow(ctx, "UPDATE notebook_runs SET state = 'RUNNING', started_at = now(), number = $2 WHERE run_id = $1 AND finished_at IS NULL RETURNING language, source", id, one.number).Scan(&one.language, &one.source)
		}
		if errors.Is(err, pgx.ErrNoRows) { // somebody dropped it just now
			return errDropped
		}
		if err == nil {
			t = &one
		}
		return err
	})
	if err != nil {
		t = nil
	}
	if errors.Is(err, errDropped) {
		err = nil
	}
	return t, err
}

// cell runs one and notes how it ended. An error ends the session.
func (h *held) cell(ctx context.Context, t task) error {
	show := &show{db: h.DB, run: t.id}
	stop := show.keep(h.merge)
	state, err := h.do(ctx, t, show)
	h.stoppable(0, nil)
	var reason over
	ends := errors.As(err, &reason)
	if err != nil {
		if state = "FAILED"; errors.Is(err, errInterrupted) {
			state = "INTERRUPTED"
		} else if text := explain(err); text != "" {
			_ = show.add(Output{Kind: "error", Message: text})
		}
	}
	unstored := stop()
	if unstored != nil { // if Python finished the cell, its variables can stay
		slog.Error("could not store what a notebook's cell showed", "run", t.id, "error", unstored)
		state = "FAILED"
	}
	ctx, done := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer done()
	if err := pgx.BeginFunc(ctx, h.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE notebook_runs SET state = CASE WHEN finished_at IS NULL THEN $2 ELSE state END, finished_at = coalesce(finished_at, now()) WHERE run_id = $1", t.id, state); err != nil {
			return err
		}
		if unstored != nil {
			data, err := json.Marshal(Output{Kind: "error", Message: "It ran, but some of its results couldn't be stored."})
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO notebook_outputs (run_id, n, data) VALUES ($1, $2, $3)", t.id, show.n, data); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE notebook_runs SET bytes = bytes + $2 WHERE run_id = $1", t.id, len(data)); err != nil {
				return err
			}
		}
		if state != "SUCCEEDED" {
			if _, err := tx.Exec(ctx, "UPDATE notebook_runs SET state = 'DROPPED', finished_at = now() WHERE session_id = $1 AND state = 'QUEUED'", h.id); err != nil {
				return err
			}
		}
		// One after the other, or two sessions of one person wouldn't count each other's.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('notebook results of ' || $1::bigint, 0))", h.person); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `WITH old AS (UPDATE notebook_runs SET bytes = 0, cleared = true WHERE run_id IN (SELECT run_id FROM (
			SELECT run_id, sum(bytes) OVER (ORDER BY run_id DESC) AS total FROM notebook_runs JOIN notebook_sessions USING (session_id)
			WHERE person = $1 AND bytes > 0) x WHERE total > $2) AND finished_at IS NOT NULL RETURNING run_id)
			DELETE FROM notebook_outputs USING old WHERE notebook_outputs.run_id = old.run_id`, h.person, int64(keepBytes))
		return err
	}); err != nil {
		slog.Error("could not note how a notebook's cell ended", "run", t.id, "error", err)
		return over("lost") // or the page would show it as running
	}
	if ends {
		return reason
	}
	return nil
}

// explain says why a cell failed, unless the session's end says it.
func explain(err error) string {
	var said problem
	var refused *httpapi.Error
	var forbidden libraries.Refused
	var ended over
	switch {
	case errors.As(err, &ended):
		if ended == "crashed" {
			return "The notebook's Python ended, for example because there was no memory left. Its variables are gone."
		}
		return ""
	case errors.As(err, &said):
		return string(said)
	case errors.As(err, &refused):
		return refused.Message
	case errors.As(err, &forbidden):
		return forbidden.Message
	case errors.Is(err, compute.ErrTooLong):
		return "It ran for longer than this server allows."
	case errors.Is(err, compute.ErrUnnoted):
		return "The database didn't answer for a while."
	}
	slog.Error("a notebook's cell failed", "error", err)
	return "It couldn't run. The server's log says why."
}

func (h *held) do(ctx context.Context, t task, out *show) (state string, err error) {
	w, err := read(t.language, t.source)
	if err != nil {
		return "", err
	}
	in, environment, done, err := h.Compute.Use(ctx, h.person, h.cluster)
	if err != nil {
		return "", because(ctx, err)
	}
	defer done()
	if h.environment != environment {
		return "", over("stopped")
	}
	prepare, cancel := context.WithCancelCause(in)
	defer cancel(nil)
	h.stoppable(t.id, func() { cancel(errInterrupted) })
	if w.install != nil {
		if err := h.install(prepare, w.install, out); err != nil {
			return "", because(prepare, err)
		}
		return "SUCCEEDED", nil
	}
	settings := map[string]string{}
	if h.Settings != nil {
		if settings, err = h.Settings(prepare, h.person); err != nil {
			return "", because(prepare, err)
		}
	}
	if h.python == nil {
		if err := h.start(prepare, settings); err != nil {
			return "", because(prepare, err)
		}
	}
	python := h.python
	h.stoppable(t.id, func() { _ = python.Interrupt(t.id) })
	if context.Cause(prepare) != nil { // it was stopped before the line above
		return "", context.Cause(prepare)
	}
	finished := make(chan struct{})
	var helpers sync.WaitGroup
	helpers.Go(func() { h.limit(in, python, t.id, finished) })
	if h.Settings != nil {
		helpers.Go(func() { h.renewKeys(in, python, finished) })
	}
	each := out.add
	if !h.job { // there, it ends only the cell
		each = func(o Output) error {
			if o.Kind == "exit" {
				o = Output{Kind: "text", Text: o.Text + "\n"}
			}
			return out.add(o)
		}
	}
	// Not with in: Python must have ended, or finished the cell, before the next one.
	said, err := python.Run(context.WithoutCancel(ctx), Cell{ID: t.id, Number: t.number, Language: w.language, Text: w.text, Settings: settings, Argv: h.argv, Parameters: h.parameters, Secrets: h.secret}, each)
	cause := context.Cause(in) // what comes later isn't why it ended
	h.unconfirmed, h.stopped = err != nil, cause != nil
	close(finished)
	helpers.Wait()
	switch {
	case errors.Is(cause, compute.ErrStopped):
		return "", over("stopped")
	case cause != nil && err == nil && said != "ok":
		return "", cause // it took too long, and could be interrupted
	case err == nil: // it was done just before
	case cause != nil && ctx.Err() == nil:
		_ = out.add(Output{Kind: "error", Message: explain(cause)})
		return "", over("crashed")
	case cause != nil:
		return "", cause
	case errors.Is(err, ErrEnded):
		return "", over("crashed")
	case err != nil: // its output had nowhere to go, and it may still run
		return "", over("lost")
	}
	return map[string]string{"ok": "SUCCEEDED", "failed": "FAILED", "interrupted": "INTERRUPTED"}[said], nil
}

func because(ctx context.Context, err error) error {
	cause := context.Cause(ctx)
	if errors.Is(cause, compute.ErrStopped) {
		return over("stopped")
	}
	if cause != nil {
		return cause
	}
	return err
}

// limit stops a cell that may not go on. A cell that doesn't stop ends with its Python.
func (h *held) limit(in context.Context, python *Python, run int64, finished <-chan struct{}) {
	select {
	case <-finished:
		return
	case <-in.Done():
	}
	if h.job || errors.Is(context.Cause(in), compute.ErrTooLong) {
		go func() { _ = python.Interrupt(run) }() // Close ends it if Python doesn't listen
		select {
		case <-finished:
			return
		case <-time.After(h.grace):
		}
	}
	python.Close()
}

// renewKeys gives Spark new keys, because a cell can run for longer than one lasts.
func (h *held) renewKeys(in context.Context, python *Python, finished <-chan struct{}) {
	wait := h.renew
	for {
		select {
		case <-finished:
			return
		case <-in.Done():
			return
		case <-time.After(wait):
		}
		wait = h.renew
		settings, err := h.Settings(in, h.person)
		if err == nil {
			err = python.Renew(settings)
		}
		if err != nil && in.Err() == nil {
			slog.Warn("could not renew a notebook's key", "session", h.id, "error", err)
			wait = h.renew / 10
		}
	}
}

// start begins Python, with the packages of the cluster and of the session.
func (h *held) start(ctx context.Context, settings map[string]string) error {
	ctx, stop := context.WithTimeoutCause(ctx, h.starting, problem("The notebook's Python didn't start in time. Try again, or restart the cluster."))
	defer stop()
	own := h.own
	if !h.job {
		if err := h.DB.QueryRow(ctx, "SELECT packages FROM notebook_sessions WHERE session_id = $1", h.id).Scan(&own); err != nil {
			return because(ctx, err)
		}
	}
	folder, list := "", ""
	if len(own) == 0 {
		if err := h.DB.QueryRow(ctx, "SELECT library_folder, coalesce(library_list::text, '') FROM clusters WHERE cluster_id = $1 AND library_run = run UNION ALL SELECT '', '' LIMIT 1", h.cluster).Scan(&folder, &list); err != nil {
			return because(ctx, err)
		}
	} else {
		all, given, err := h.packages(ctx, own)
		if err != nil {
			return because(ctx, err)
		}
		folder, list = given, all.ID
	}
	conn, err := h.Dial(ctx, h.environment, folder)
	if err != nil {
		return because(ctx, err)
	}
	python, err := Start(ctx, conn, inside, settings)
	if err != nil {
		return because(ctx, err)
	}
	h.python, h.list = python, list
	if h.job {
		return nil
	}
	if _, err := h.DB.Exec(ctx, "UPDATE notebook_sessions SET stale = false WHERE session_id = $1", h.id); err != nil {
		return because(ctx, err)
	}
	return nil
}

// packages puts the cluster's packages and these into the environment, as one list.
func (h *held) packages(ctx context.Context, own []string) (all libraries.List, folder string, err error) {
	if h.Libraries == nil || h.Libraries.Fetcher == nil {
		return all, "", problem("Installing packages isn't set up on this server.")
	}
	var before string
	asked := []string{}
	err = h.DB.QueryRow(ctx, "SELECT list_id::text, asked FROM clusters JOIN library_lists ON list_id = library_list WHERE cluster_id = $1 AND library_run = run AND library_folder <> ''", h.cluster).Scan(&before, &asked)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return all, "", err
	}
	if all, err = h.Libraries.Prepare(ctx, append(asked, own...), before); err != nil {
		return all, "", err
	}
	folder, err = h.Libraries.Give(ctx, all, h.environment)
	return all, folder, err
}

func (h *held) install(ctx context.Context, names []string, out *show) error {
	var own []string
	if err := h.DB.QueryRow(ctx, "SELECT packages FROM notebook_sessions WHERE session_id = $1", h.id).Scan(&own); err != nil {
		return err
	}
	own, err := merge(own, names)
	if err != nil {
		return err
	}
	all, _, err := h.packages(ctx, own)
	if err != nil {
		return err
	}
	// It never restarts by itself, because variables would be gone.
	stale := h.python != nil && h.list != all.ID
	if _, err := h.DB.Exec(ctx, "UPDATE notebook_sessions SET packages = $2, stale = $3 WHERE session_id = $1", h.id, own, stale); err != nil {
		return err
	}
	return out.add(Output{Kind: "packages", Packages: all.Licences, Restart: stale})
}

// show writes what a cell shows into the database, with text in larger pieces.
type show struct {
	db interface {
		SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
	}
	run int64

	mu   sync.Mutex
	wait []Output
	n    int
	err  error
}

func (s *show) add(o Output) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last := len(s.wait) - 1; o.Kind == "text" && last >= 0 && s.wait[last].Kind == "text" && len(s.wait[last].Text) < 64<<10 {
		s.wait[last].Text += o.Text
	} else {
		s.wait = append(s.wait, o)
	}
	return s.err
}

// keep writes at this pace until the function that it returns is called. That one says
// whether everything was stored.
func (s *show) keep(every time.Duration) (stop func() error) {
	over, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-over:
				s.write()
				return
			case <-time.After(every):
				s.write()
			}
		}
	}()
	return func() error { close(over); <-ended; return s.err }
}

func (s *show) write() {
	s.mu.Lock()
	wait := s.wait
	s.wait = nil
	failed := s.err != nil
	s.mu.Unlock()
	if len(wait) == 0 || failed {
		return
	}
	batch, size := &pgx.Batch{}, 0
	for _, o := range wait {
		data, err := json.Marshal(o)
		if err != nil { // it holds only text and numbers
			continue
		}
		batch.Queue("INSERT INTO notebook_outputs (run_id, n, data) VALUES ($1, $2, $3)", s.run, s.n, data)
		s.n, size = s.n+1, size+len(data)
	}
	// In the same transaction, so that no result is ever left out of the count.
	batch.Queue("UPDATE notebook_runs SET bytes = bytes + $2 WHERE run_id = $1", s.run, size)
	ctx, done := context.WithTimeout(context.Background(), 30*time.Second)
	defer done()
	err := s.db.SendBatch(ctx, batch).Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

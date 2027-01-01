package sql

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/spark"
)

const (
	mostBytes = 25 << 20  // of a result, as JSON
	chunkSize = 4 << 20   // about so much is sent at once
	keepBytes = 250 << 20 // of someone's results. The oldest go first.
	// How often a server looks whether a statement was cancelled, and says that it still
	// runs it. If it can't for so long, another one may say that it was lost.
	look     = time.Second
	beat     = 10 * time.Second
	patience = 45 * time.Second
	// How long Spark may take to answer once its environment runs.
	connecting = time.Minute
)

var (
	errEnded  = errors.New("the statement has ended")
	errAlone  = errors.New("the database doesn't answer")
	errLarge  = errors.New("the result is too large")
	errEnough = errors.New("byte_limit is reached")
)

// chunk is a part of a result: a JSON list of rows.
type chunk struct {
	offset, rows int64
	data         []byte
}

// writer turns rows into chunks.
type writer struct {
	chunks      []chunk
	rows, bytes int64
	limit       int64 // what the request allows, or 0
}

// quoted is how long a text gets in JSON.
func quoted(v string) (n int64) {
	n = int64(len(v)) + 2
	for i := range len(v) {
		switch c := v[i]; {
		case c == '"', c == '\\', c == '\b', c == '\t', c == '\n', c == '\f', c == '\r':
			n++
		case c < ' ':
			n += 5
		}
	}
	return n
}

func (w *writer) add(row []*string) error {
	n := len(w.chunks) - 1
	fresh := n < 0 || len(w.chunks[n].data) >= chunkSize
	// All of it is counted before there is room made for it.
	size := int64(len(row)) + 1 // brackets, and commas between values
	if len(row) == 0 {
		size = 2
	}
	if fresh {
		size += 2 // the chunk's own brackets
	} else {
		size++ // a comma
	}
	for _, v := range row {
		if v == nil {
			size += 4
		} else {
			size += quoted(*v)
		}
	}
	if w.limit > 0 && w.bytes+size > w.limit {
		return errEnough
	}
	if w.bytes+size > mostBytes {
		return errLarge
	}
	if fresh {
		w.chunks, n = append(w.chunks, chunk{offset: w.rows, data: []byte("[")}), n+1
	}
	c := &w.chunks[n]
	if c.rows > 0 {
		c.data = append(c.data, ',')
	}
	c.data = append(c.data, '[')
	for i, v := range row {
		if i > 0 {
			c.data = append(c.data, ',')
		}
		if v == nil {
			c.data = append(c.data, "null"...)
			continue
		}
		var err error
		if c.data, err = jsontext.AppendQuote(c.data, *v); err != nil {
			return err
		}
	}
	c.data = append(c.data, ']')
	c.rows++
	w.rows++
	w.bytes += size
	return nil
}

// work runs a statement and notes how it ended. Whatever ends it in the database, such
// as cancelling, ends the work.
func (s *Service) work(ctx context.Context, id string, person int64, stops int, in request) {
	ctx, cancel := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	go func() { defer close(watched); s.watch(ctx, cancel, id) }()
	out := writer{limit: in.ByteLimit}
	result, err := s.run(ctx, id, person, stops, in, out.add)
	if errors.Is(err, errEnough) {
		result.Truncated, err = true, nil
	}
	if cause := context.Cause(ctx); err != nil && cause != nil {
		err = cause
	}
	cancel(nil)
	<-watched
	if errors.Is(err, errEnded) {
		return
	}
	ctx, done := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer done()
	if err == nil {
		err = s.save(ctx, id, person, result, out)
	}
	if err != nil {
		code, state, message := explain(err)
		if _, err := s.DB.Exec(ctx, `UPDATE statements SET state = 'FAILED', finished_at = now(), error_code = $2, sql_state = $3, error = $4 WHERE statement_id = $1 AND finished_at IS NULL`,
			id, code, state, strings.ReplaceAll(message, "\x00", "\uFFFD")); err != nil {
			slog.Error("could not note how a SQL statement ended", "statement", id, "error", err) // Tidy does it later
		}
	}
}

// watch ends the work when the statement has ended, or when nobody can know.
func (s *Service) watch(ctx context.Context, cancel context.CancelCauseFunc, id string) {
	noted, said := time.Now(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(look):
		}
		asked := time.Now()
		once, stop := context.WithTimeout(ctx, beat)
		var runs bool
		err := s.DB.QueryRow(once, "SELECT EXISTS (SELECT FROM statements WHERE statement_id = $1 AND finished_at IS NULL)", id).Scan(&runs)
		if err == nil && runs && time.Since(said) > beat {
			if _, err = s.DB.Exec(once, "UPDATE statements SET seen_at = now() WHERE statement_id = $1", id); err == nil {
				said = asked
			}
		}
		stop()
		switch {
		case err == nil && !runs:
			cancel(errEnded)
		case err == nil:
			noted = asked
		case time.Since(noted) > patience:
			cancel(errAlone)
		}
	}
}

func (s *Service) run(ctx context.Context, id string, person int64, stops int, in request, each func([]*string) error) (result spark.Result, err error) {
	statement := spark.Statement{SQL: in.Statement, Rows: int(in.RowLimit), Each: each}
	for _, p := range in.Parameters {
		one := spark.Parameter{Name: p.Name, Value: p.Value}
		if p.Type != nil {
			one.Type = *p.Type
		}
		statement.Parameters = append(statement.Parameters, one)
	}
	err = s.session(ctx, id, person, stops, in, func(ctx context.Context, session *spark.Session) error {
		var err error
		result, err = session.Run(ctx, statement)
		return err
	})
	return result, err
}

// session opens a session in the person's warehouse and calls use.
func (s *Service) session(ctx context.Context, id string, person int64, stops int, in request, use func(context.Context, *spark.Session) error) error {
	ctx, environment, over, err := s.Compute.Enter(ctx, person, in.Warehouse, stops, func(ctx context.Context, tx pgx.Tx, environment string) error {
		started, err := tx.Exec(ctx, "UPDATE statements SET state = 'RUNNING', environment = $2, loose = true WHERE statement_id = $1 AND state = 'PENDING'", id, environment)
		if err == nil && started.RowsAffected() == 0 { // it was cancelled, so nothing may run
			err = errEnded
		}
		return err
	})
	if err != nil {
		return err
	}
	defer over()
	var session *spark.Session
	// Ending the work in Spark can take a while. Nobody has to wait for it.
	defer func() { go s.leave(id, session) }()
	settings := map[string]string{}
	if s.Settings != nil {
		if settings, err = s.Settings(ctx, person); err != nil {
			return err
		}
	}
	settings["spark.sql.session.timeZone"] = "UTC"
	opening, stop := context.WithTimeout(ctx, connecting)
	session, err = spark.Open(opening, func(ctx context.Context) (net.Conn, error) { return s.Dial(ctx, environment) }, settings)
	stop()
	if err != nil {
		return because(ctx, err)
	}
	if err := session.Use(ctx, in.Catalog, in.Schema); err != nil {
		return because(ctx, err)
	}
	return because(ctx, use(ctx, session))
}

// leave ends what a statement may still do in Spark. If it can't, Tidy stops the environment.
func (s *Service) leave(id string, session *spark.Session) {
	if session != nil {
		if err := session.Close(); err != nil {
			slog.Warn("could not end a session in Spark", "error", err)
			return
		}
	}
	ctx, done := context.WithTimeout(context.Background(), 30*time.Second)
	defer done()
	if _, err := s.DB.Exec(ctx, "UPDATE statements SET loose = false WHERE statement_id = $1", id); err != nil {
		slog.Warn("could not note that a SQL statement left Spark", "statement", id, "error", err)
	}
}

// because says why something ended, if its context did. over ends that too, so ask before.
func because(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); err != nil && cause != nil {
		return cause
	}
	return err
}

// save notes the result, unless the statement was cancelled just before.
func (s *Service) save(ctx context.Context, id string, person int64, result spark.Result, out writer) error {
	columns, err := describe(result.Columns)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		done, err := tx.Exec(ctx, `UPDATE statements SET state = 'SUCCEEDED', finished_at = now(), columns = $2, row_count = $3, byte_count = $4, chunk_count = $5, truncated = $6
			WHERE statement_id = $1 AND finished_at IS NULL`, id, columns, out.rows, out.bytes, len(out.chunks), result.Truncated)
		if err != nil || done.RowsAffected() == 0 {
			return err
		}
		for i, c := range out.chunks {
			if _, err := tx.Exec(ctx, "INSERT INTO statement_chunks (statement_id, chunk, row_offset, row_count, data) VALUES ($1, $2, $3, $4, $5)",
				id, i, c.offset, c.rows, append(c.data, ']')); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM statement_chunks WHERE statement_id IN (SELECT statement_id FROM (
			SELECT statement_id, sum(byte_count) OVER (ORDER BY finished_at DESC, statement_id) AS total FROM statements s
			WHERE person = $1 AND EXISTS (SELECT FROM statement_chunks c WHERE c.statement_id = s.statement_id)) x WHERE total > $2)`, person, int64(keepBytes))
		return err
	})
}

// explain gives a code of the compatible API, Spark's code and a sentence.
func explain(err error) (code, state, message string) {
	var said *spark.Error
	var refused *httpapi.Error
	switch {
	case errors.As(err, &said):
		return "BAD_REQUEST", said.State, said.Message
	case errors.As(err, &refused):
		switch {
		case refused.Status == http.StatusNotFound:
			code = "NOT_FOUND"
		case refused.Status == http.StatusServiceUnavailable:
			code = "TEMPORARILY_UNAVAILABLE"
		case refused.Status >= 500:
			code = "INTERNAL_ERROR"
		default:
			code = "BAD_REQUEST"
		}
		return code, "", refused.Message
	case errors.Is(err, errLarge), errors.Is(err, spark.ErrTooLarge):
		return "RESOURCE_EXHAUSTED", "", "The result is larger than 25 MiB. Add a LIMIT to the statement, or send row_limit."
	case errors.Is(err, compute.ErrTooLong):
		return "DEADLINE_EXCEEDED", "", "It ran for longer than this server allows."
	case errors.Is(err, compute.ErrStopped):
		return "ABORTED", "", "The warehouse was stopped."
	case errors.Is(err, compute.ErrUnnoted), errors.Is(err, errAlone):
		return "TEMPORARILY_UNAVAILABLE", "", "The database didn't answer for a while."
	}
	slog.Error("a SQL statement failed", "error", err)
	return "ABORTED", "", "The warehouse stopped answering, for example because it ran out of memory. Try again, or use a larger one."
}

// Unknown is the error of a statement that Spark never answered, so it may have done its work.
type Unknown struct{ error }

func (u Unknown) Unwrap() error { return u.error }

// JobStatements runs statements of a job one after the other in one session, as the job's
// account. It stops at the first error. noted gets their ID before anything runs. before is asked before each one, and after gets
// what each one gave. Nobody finds them among their own statements.
func (s *Service) JobStatements(ctx context.Context, person int64, warehouse, catalog, schema string, params []spark.Parameter, texts []string, rows int,
	noted func(pgx.Tx, string) error, before func() error, each func([]*string) error, after func(int, spark.Result) error) error {
	if s.Compute.Runner == nil {
		return bad("Running code isn't set up on this server.")
	}
	var id string
	var stops int
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		err := compute.MayQuery(ctx, tx, person, warehouse)
		if err != nil {
			return err
		}
		if _, stops, err = compute.Stops(ctx, tx, person, warehouse); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "INSERT INTO statements (person, warehouse_id, sql, job) VALUES ($1, $2, '', true) RETURNING statement_id", person, warehouse).Scan(&id); err != nil {
			return err
		}
		return noted(tx, id)
	}); err != nil {
		return err
	}
	working, cancel := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	go func() { defer close(watched); s.watch(working, cancel, id) }()
	var own error                     // not about SQL
	silent, stopped := false, ctx.Err // whether the job has stopped it
	err := s.session(working, id, person, stops, request{Warehouse: warehouse, Catalog: catalog, Schema: schema}, func(ctx context.Context, session *spark.Session) error {
		for i, text := range texts {
			if own = before(); own != nil {
				return own
			}
			statement := spark.Statement{SQL: text, Rows: rows, Each: each}
			for _, p := range params { // too many do no harm, except to statements that take none
				if regexp.MustCompile(":\\s*`?" + regexp.QuoteMeta(p.Name)).MatchString(text) {
					statement.Parameters = append(statement.Parameters, p)
				}
			}
			result, err := session.Run(ctx, statement)
			if err != nil {
				var said *spark.Error
				silent = !errors.As(err, &said) && !errors.Is(err, spark.ErrTooLarge) && stopped() == nil
				return err
			}
			if own = after(i, result); own != nil {
				return own
			}
		}
		return nil
	})
	err = because(working, err)
	cancel(nil)
	<-watched
	state := "SUCCEEDED"
	switch {
	case err != nil && !silent && ctx.Err() != nil:
		state, err = "CANCELED", context.Cause(ctx)
	case own != nil:
		state, err = "FAILED", own
	case err != nil:
		_, _, message := explain(err)
		state, err = "FAILED", bad("%s", strings.ReplaceAll(message, "\x00", "\uFFFD"))
		if silent {
			err = Unknown{err}
		}
	}
	noting, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	if _, wrong := s.DB.Exec(noting, "UPDATE statements SET state = $2, finished_at = now() WHERE statement_id = $1 AND finished_at IS NULL", id, state); wrong != nil {
		slog.Error("could not note how a job's SQL ended", "statement", id, "error", wrong) // Tidy does it later
	}
	return err
}

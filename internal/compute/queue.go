package compute

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/runner"
)

const (
	// How long a cluster waits for room, and how long one must have been idle to make
	// room for another.
	longestWait = "interval '30 minutes'"
	makesRoom   = "interval '10 minutes'"
	// How often something that runs says so. Far less than the shortest idle time.
	beat = time.Minute
	// How long one query or cell may run if nothing else is set.
	usualRun = 24 * time.Hour
)

// Limits is what the administrator of the server sets.
type Limits struct {
	// IdleMinutes is after how long an unused cluster stops if it doesn't say so
	// itself. 0 means never.
	IdleMinutes int
	// MaxRun is how long one query or cell may take. 0 means 24 hours.
	MaxRun time.Duration
}

// enqueue is the change to a cluster that should start. One that waits already
// keeps its place. $2 is whether it had room until now, and so goes first.
const enqueue = `wanted = true, stopped_at = NULL, ended = '',
	waits_first = CASE WHEN waiting_since IS NULL THEN $2 ELSE waits_first END, waiting_since = coalesce(waiting_since, now())`

// fits says whether there will ever be room for a cluster of this size.
func (s *Service) fits(ctx context.Context, size string) error {
	all, err := s.Runner.Sizes(ctx)
	if err != nil {
		return failed(err)
	}
	if !slices.Contains(all, size) {
		return bad("This server is too small for a cluster of the size %s.", size)
	}
	return nil
}

// admit starts the clusters that wait, in order, until no more fit. One server does
// it at a time. The error is about the cluster named own, which the one who asks
// wants to start. Whatever happens to the others is tried again by Tidy.
func (s *Service) admit(ctx context.Context, own string) error {
	s.once.Do(s.prepare)
	ctx, done := detached(ctx)
	defer done()
	select {
	case s.admitting <- struct{}{}:
		defer func() { <-s.admitting }()
	case <-ctx.Done():
		return nil // it goes on waiting
	}
	var mine error
	err := s.locked(ctx, "queue", func(ctx context.Context, _ *pgxpool.Conn) error {
		for {
			var id string
			err := s.DB.QueryRow(ctx, `SELECT cluster_id FROM clusters WHERE wanted AND waiting_since IS NOT NULL
				ORDER BY waits_first DESC, waiting_since, cluster_id LIMIT 1`).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			err = s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error { return s.open(ctx, db, id, id == own) })
			if errors.Is(err, runner.ErrFull) {
				if made, err := s.makeRoom(ctx); err != nil || !made {
					return err
				}
				continue
			}
			if err != nil && id == own {
				mine = err
				own = "" // it doesn't wait any more
				continue
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		slog.Error("starting the clusters that wait", "error", err)
	}
	return mine
}

// open starts an environment for a cluster that waits. It never goes on with an old
// one, in which someone else's code may have run. Call it in alone.
func (s *Service) open(ctx context.Context, db *pgxpool.Conn, id string, own bool) error {
	found, err := read(ctx, db, "c.cluster_id = $1 AND c.wanted AND c.waiting_since IS NOT NULL", id)
	if err != nil || len(found) == 0 { // it was stopped or deleted
		return err
	}
	c := found[0]
	// Much can have changed while it waited.
	if !c.Active {
		_, err := s.close(ctx, db, id, "account", "true")
		return err
	}
	if err := access.Check(ctx, db, c.Person, clusters, id, attach); err != nil {
		if refused := (*httpapi.Error)(nil); !errors.As(err, &refused) {
			return err
		}
		_, err := s.close(ctx, db, id, "rights", "true")
		return err
	}
	if err = s.end(ctx, id); err == nil {
		_, err = s.Runner.Start(ctx, environment(id, c.Run), c.Size)
	}
	switch {
	case err == nil:
		_, err = db.Exec(ctx, "UPDATE clusters SET waiting_since = NULL, waits_first = false, started_at = now(), used_at = now() WHERE cluster_id = $1", id)
	case errors.Is(err, runner.ErrFull):
		return err
	case errors.Is(err, runner.ErrLarge):
		_, err = s.close(ctx, db, id, "size", "true")
	default:
		err = failed(err)
	}
	if err != nil && own {
		// Whoever asked is told, so it doesn't wait any longer.
		ctx, done := afterwards(ctx)
		defer done()
		if _, undo := db.Exec(ctx, "UPDATE clusters SET wanted = false, stopped_at = now(), waiting_since = NULL, waits_first = false WHERE cluster_id = $1", id); undo != nil {
			slog.Error("could not note that a cluster didn't start", "cluster", id, "error", undo)
		}
	}
	return err
}

// idle is true for a cluster that has room and that nobody uses. It doesn't include
// those that never stop by themselves. $3 is the server's default.
const idle = "waiting_since IS NULL AND coalesce(idle_minutes, $3) > 0"

// makeRoom stops the cluster that was idle for longest, if it was for long enough.
func (s *Service) makeRoom(ctx context.Context) (made bool, err error) {
	var id string
	err = s.DB.QueryRow(ctx, `SELECT cluster_id FROM clusters WHERE wanted AND waiting_since IS NULL AND coalesce(idle_minutes, $1) > 0
		AND used_at < now() - `+makesRoom+" ORDER BY used_at, cluster_id LIMIT 1", s.IdleMinutes).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error {
		closed, err := s.close(ctx, db, id, "room", idle+" AND used_at < now() - "+makesRoom)
		if err != nil || !closed { // it is used again, so the next try finds another
			return err
		}
		return s.end(ctx, id)
	})
}

// close notes that a cluster stops although nobody asked for it, if the condition
// still holds. It and Use change the same row, so one of them sees the other.
func (s *Service) close(ctx context.Context, db *pgxpool.Conn, id, why, condition string) (closed bool, err error) {
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		done, err := tx.Exec(ctx, `UPDATE clusters SET wanted = false, stopped_at = now(), waiting_since = NULL, waits_first = false, ended = $2
			WHERE cluster_id = $1 AND wanted AND $3::integer IS NOT NULL AND `+condition, id, why, s.IdleMinutes)
		if err != nil || done.RowsAffected() == 0 {
			return err
		}
		closed = true
		return event(ctx, tx, id, "TERMINATING", 0)
	})
	return closed && err == nil, err
}

// Use says that a query or cell of a person starts in their cluster, so that it
// isn't stopped as idle. Everything that runs code has to call it, use the context
// that it returns, and call done at the end. The context ends when the time for one
// query is up, or when the cluster stops. The environment is the one to connect to.
func (s *Service) Use(ctx context.Context, person int64, id string) (in context.Context, environment string, done func(), err error) {
	return s.use(ctx, person, id, beat)
}

// ErrTooLong and ErrStopped say why a context from Use ended.
var (
	ErrTooLong = errors.New("it ran for longer than this server allows")
	ErrStopped = errors.New("the cluster was stopped")
)

func (s *Service) use(ctx context.Context, person int64, id string, every time.Duration) (context.Context, string, func(), error) {
	if err := access.Check(ctx, s.DB, person, clusters, id, attach); err != nil {
		return nil, "", nil, err
	}
	var run int
	err := s.DB.QueryRow(ctx, `UPDATE clusters SET used_at = now() WHERE cluster_id = $1 AND person = $2 AND wanted AND waiting_since IS NULL
		AND EXISTS (SELECT FROM users WHERE user_id = $2 AND active) RETURNING run`, id, person).Scan(&run)
	if errors.Is(err, pgx.ErrNoRows) {
		err = &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "The cluster doesn't run, or someone else uses it."}
	}
	if err != nil {
		return nil, "", nil, err
	}
	most := s.MaxRun
	if most == 0 {
		most = usualRun
	}
	in, cancel := context.WithCancelCause(ctx)
	in, over := context.WithTimeoutCause(in, most, ErrTooLong)
	// It says so only for the environment in which this started.
	mark := func(ctx context.Context) error {
		done, err := s.DB.Exec(ctx, "UPDATE clusters SET used_at = now() WHERE cluster_id = $1 AND run = $2 AND wanted AND waiting_since IS NULL", id, run)
		if err == nil && done.RowsAffected() == 0 {
			err = ErrStopped
		}
		return err
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-in.Done():
				return
			case <-time.After(every):
			}
			if err := mark(in); errors.Is(err, ErrStopped) {
				cancel(err)
			} else if err != nil && in.Err() == nil {
				slog.Error("could not note that a cluster is used", "cluster", id, "error", err)
			}
		}
	}()
	return in, environment(id, run), func() {
		over()
		cancel(nil)
		<-ended
		ctx, done := afterwards(ctx)
		defer done()
		if err := mark(ctx); err != nil && !errors.Is(err, ErrStopped) {
			slog.Error("could not note that a cluster was used", "cluster", id, "error", err)
		}
	}, nil
}

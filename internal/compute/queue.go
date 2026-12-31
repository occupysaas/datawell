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
	// After how many beats without an answer from the database it gives up. That must be
	// well before another server may stop the cluster.
	patience = 5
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

// notStarted is an error of the runner about a cluster that doesn't wait any more.
type notStarted struct{ error }

func (e notStarted) Unwrap() error { return e.error }

// stillWaits is one about a cluster that will be tried again.
type stillWaits struct{ error }

func (e stillWaits) Unwrap() error { return e.error }

// admit starts the clusters that wait, in order, until no more fit. One server does
// it at a time. The error is about the environment named own, which the one who asks
// wants to start: the runner failed, and it doesn't wait any more. After any other
// error it goes on waiting, and Tidy tries again. One that the runner fails to start
// doesn't hold up those behind it.
//
// All of it uses one connection, so it can't wait for one that it holds itself.
func (s *Service) admit(ctx context.Context, own string) error {
	s.once.Do(s.prepare)
	ctx, done := detached(ctx)
	defer done()
	select {
	case s.admitting <- struct{}{}:
		defer func() { <-s.admitting }()
	case <-ctx.Done():
		return nil
	}
	var mine error
	refusedNow, wrong := []string{}, []error{}
	err := s.locked(ctx, "queue", func(ctx context.Context, db *pgxpool.Conn) error {
		for {
			var id string
			var since time.Time
			err := db.QueryRow(ctx, `SELECT cluster_id, waiting_since FROM clusters WHERE wanted AND waiting_since IS NOT NULL AND cluster_id <> ALL ($1)
				ORDER BY waits_first DESC, waiting_since, cluster_id LIMIT 1`, refusedNow).Scan(&id, &since)
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.Join(wrong...)
			}
			if err != nil {
				return err
			}
			err = hold(ctx, db, "cluster "+id, func(ctx context.Context, db *pgxpool.Conn) error {
				return s.open(ctx, db, id, since, own)
			})
			if errors.Is(err, runner.ErrFull) {
				if made, err := s.makeRoom(ctx, db, id, since); err != nil || !made {
					return errors.Join(append(wrong, err)...)
				}
				continue
			}
			if failure := (notStarted{}); errors.As(err, &failure) {
				mine = failure.error
				continue
			}
			if refused := (stillWaits{}); errors.As(err, &refused) && len(refusedNow) < 3 {
				refusedNow, wrong = append(refusedNow, id), append(wrong, refused.error)
				continue
			}
			if err != nil {
				return errors.Join(append(wrong, err)...)
			}
		}
	})
	if err != nil {
		slog.Error("starting the clusters that wait", "error", err)
	}
	return mine
}

// open starts an environment for a cluster that waits since then. It never goes on
// with an old one, in which someone else's code may have run. Call it in hold.
func (s *Service) open(ctx context.Context, db *pgxpool.Conn, id string, since time.Time, own string) error {
	// If it was stopped and started again in between, it has another place now.
	found, err := read(ctx, db, "c.cluster_id = $1 AND c.wanted AND c.waiting_since = $2", id, since)
	if err != nil || len(found) == 0 {
		return err
	}
	c := found[0]
	// Much can have changed while it waited.
	why := ""
	switch err := mayRun(ctx, db, c.Person, id, c.Warehouse); {
	case !c.Active:
		why = "account"
	case c.Waited:
		why = "queue"
	case err != nil:
		if refused := (*httpapi.Error)(nil); !errors.As(err, &refused) {
			return err
		}
		why = "rights"
	}
	if why != "" {
		_, err := s.close(ctx, db, id, why, "true")
		return err
	}
	if err = s.end(ctx, id); err == nil {
		_, err = s.Runner.Start(ctx, environment(id, c.Run), c.Size)
	}
	switch {
	case err == nil:
		_, err = db.Exec(ctx, `UPDATE clusters SET waiting_since = NULL, waits_first = false, started_at = now(), used_at = now(), library_turn = library_turn + 1,
			library_next = CASE WHEN EXISTS (SELECT FROM cluster_libraries l WHERE l.cluster_id = clusters.cluster_id) THEN now() END WHERE cluster_id = $1`, id)
		return err
	case errors.Is(err, runner.ErrFull):
		return err
	case errors.Is(err, runner.ErrLarge):
		_, err = s.close(ctx, db, id, "size", "true")
		return err
	}
	err = failed(err)
	if environment(id, c.Run) != own {
		return stillWaits{err}
	}
	// Whoever asked is told, so it doesn't wait any longer.
	ctx, done := afterwards(ctx)
	defer done()
	if _, undo := db.Exec(ctx, "UPDATE clusters SET wanted = false, stopped_at = now(), waiting_since = NULL, waits_first = false WHERE cluster_id = $1", id); undo != nil {
		return undo
	}
	return notStarted{err}
}

// idle is true for a cluster that has room and that nobody uses. It doesn't include
// those that never stop by themselves. $3 is the server's default.
const idle = "waiting_since IS NULL AND coalesce(idle_minutes, $3) > 0"

// makeRoom stops the cluster that was idle for longest, if it was for long enough and
// the other one still waits.
func (s *Service) makeRoom(ctx context.Context, db *pgxpool.Conn, waits string, since time.Time) (made bool, err error) {
	var id string
	err = db.QueryRow(ctx, `SELECT cluster_id FROM clusters WHERE wanted AND waiting_since IS NULL AND coalesce(idle_minutes, $1) > 0
		AND used_at < now() - `+makesRoom+" ORDER BY used_at, cluster_id LIMIT 1", s.IdleMinutes).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, hold(ctx, db, "cluster "+id, func(ctx context.Context, db *pgxpool.Conn) error {
		closed, err := s.close(ctx, db, id, "room",
			idle+" AND used_at < now() - "+makesRoom+" AND EXISTS (SELECT FROM clusters w WHERE w.cluster_id = $4 AND w.wanted AND w.waiting_since = $5 AND w.waiting_since > now() - "+longestWait+")", waits, since)
		if err != nil || !closed { // one of the two has changed, so look again
			return err
		}
		return s.end(ctx, id)
	})
}

// close notes that a cluster stops although nobody asked for it, if the condition
// still holds. $4 and so on in it are more. It and Use change the same row, so one of them sees the other.
func (s *Service) close(ctx context.Context, db *pgxpool.Conn, id, why, condition string, more ...any) (closed bool, err error) {
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		done, err := tx.Exec(ctx, `UPDATE clusters SET wanted = false, stopped_at = now(), waiting_since = NULL, waits_first = false, ended = $2
			WHERE cluster_id = $1 AND wanted AND $3::integer IS NOT NULL AND `+condition, append([]any{id, why, s.IdleMinutes}, more...)...)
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
// query is up, when the cluster stops, or when the database is away for so long that
// another server could soon take the cluster for idle. The environment is the one to
// connect to.
func (s *Service) Use(ctx context.Context, person int64, id string) (in context.Context, environment string, done func(), err error) {
	return s.use(ctx, person, id, beat)
}

// ErrTooLong and ErrStopped say why a context from Use ended.
var (
	ErrTooLong = errors.New("it ran for longer than this server allows")
	ErrStopped = errors.New("the cluster was stopped")
	ErrUnnoted = errors.New("the database couldn't be told that the cluster is used")
)

func (s *Service) use(ctx context.Context, person int64, id string, every time.Duration) (context.Context, string, func(), error) {
	var warehouse string
	err := s.DB.QueryRow(ctx, "SELECT coalesce(warehouse_id, '') FROM clusters WHERE cluster_id = $1", id).Scan(&warehouse)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil, err
	}
	if err := mayRun(ctx, s.DB, person, id, warehouse); err != nil {
		return nil, "", nil, err
	}
	var run int
	err = s.DB.QueryRow(ctx, `UPDATE clusters SET used_at = now() WHERE cluster_id = $1 AND person = $2 AND wanted AND waiting_since IS NULL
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
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		done, err := s.DB.Exec(ctx, "UPDATE clusters SET used_at = now() WHERE cluster_id = $1 AND run = $2 AND wanted AND waiting_since IS NULL", id, run)
		if err == nil && done.RowsAffected() == 0 {
			err = ErrStopped
		}
		return err
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		noted := time.Now()
		for {
			select {
			case <-in.Done():
				return
			case <-time.After(every):
			}
			asked := time.Now()
			switch err := mark(in); {
			case err == nil:
				noted = asked
			case errors.Is(err, ErrStopped):
				cancel(err)
			case in.Err() == nil:
				slog.Error("could not note that a cluster is used", "cluster", id, "error", err)
				if time.Since(noted) > patience*every {
					cancel(ErrUnnoted)
				}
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

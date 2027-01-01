package compute

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Behind a warehouse, everyone has a cluster of their own, because Spark has no sign-in
// and people must not share one. It has no row in objects, so the operations for
// clusters never find it. The rights are those of the warehouse.

// Warehouses is their kind of object.
const Warehouses = "warehouses"

// longestStart is a little more than a cluster may wait for room.
const longestStart = 40 * time.Minute

// MayQuery says whether someone may run SQL in a warehouse.
func MayQuery(ctx context.Context, db access.Querier, person int64, warehouse string) error {
	if err := access.Check(ctx, db, person, Warehouses, warehouse, compatible.IamPermissionLevelCANUSE); err != nil {
		return err
	}
	ok, err := access.Entitled(ctx, db, person, "databricks-sql-access")
	if err == nil && !ok {
		err = httpapi.Fail(http.StatusForbidden, "You may not run SQL. An administrator can allow it for you or your group.")
	}
	return err
}

func mayRun(ctx context.Context, db access.Querier, person int64, id, warehouse string) error {
	if warehouse != "" {
		return MayQuery(ctx, db, person, warehouse)
	}
	var job bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM clusters WHERE cluster_id=$1 AND job_run IS NOT NULL AND person=$2)", id, person).Scan(&job); err != nil {
		return err
	}
	if job {
		return MayCreate(ctx, db, person)
	}
	return access.Check(ctx, db, person, clusters, id, attach)
}

// Open starts someone's own cluster behind a warehouse, unless it runs or waits already.
func (s *Service) Open(ctx context.Context, person int64, warehouse string) (id string, err error) {
	return s.openSince(ctx, person, warehouse, nil)
}

// Stops makes sure that someone has a cluster of their own behind a warehouse, which
// needn't run, and says how often it was stopped. Ask in the transaction that accepts
// something for Enter: a stop then comes before that, or ends it.
func Stops(ctx context.Context, db access.Querier, person int64, warehouse string) (id string, stops int, err error) {
	err = db.QueryRow(ctx, `INSERT INTO clusters (cluster_id, spec, name, size, person, creator, wanted, warehouse_id)
		SELECT $1, '{}', name, size, $2, $2, false, warehouse_id FROM warehouses WHERE warehouse_id = $3
		ON CONFLICT (warehouse_id, person) DO UPDATE SET person = excluded.person RETURNING cluster_id, stops`,
		strings.ToLower(rand.Text()), person, warehouse).Scan(&id, &stops)
	// It can also go just before the new row refers to it.
	if gone := (*pgconn.PgError)(nil); errors.Is(err, pgx.ErrNoRows) || errors.As(err, &gone) && gone.ConstraintName == "clusters_warehouse_id_fkey" {
		err = httpapi.Fail(http.StatusNotFound, "The warehouse was deleted.")
	}
	return id, stops, err
}

// openSince gives ErrStopped if someone stopped the cluster since it had this many stops.
func (s *Service) openSince(ctx context.Context, person int64, warehouse string, stops *int) (id string, err error) {
	if err := MayQuery(ctx, s.DB, person, warehouse); err != nil {
		return "", err
	}
	if err := s.ready(); err != nil {
		return "", err
	}
	id, seen, err := Stops(ctx, s.DB, person, warehouse)
	if err != nil {
		return "", err
	}
	next := ""
	if err := s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error {
		states := s.states(ctx)
		if states == nil {
			return failed(context.DeadlineExceeded)
		}
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if err := MayQuery(ctx, tx, person, warehouse); err != nil { // it can have changed while this waited
				return err
			}
			if stops != nil {
				if err := tx.QueryRow(ctx, "SELECT stops FROM clusters WHERE cluster_id = $1", id).Scan(&seen); err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if seen != *stops {
					return ErrStopped
				}
			}
			found, err := read(ctx, tx, "c.cluster_id = $1", id)
			if err != nil {
				return err
			}
			if len(found) == 0 {
				return httpapi.Fail(http.StatusNotFound, "The warehouse was deleted.")
			}
			if found[0].settled(states) != compatible.ComputeStateTERMINATED {
				return nil
			}
			var size string
			if err := tx.QueryRow(ctx, "UPDATE clusters c SET run = run + 1, name = w.name, size = w.size, idle_minutes = w.idle_minutes, "+
				enqueue+" FROM warehouses w WHERE c.cluster_id = $1 AND w.warehouse_id = c.warehouse_id RETURNING c.size", id, false).Scan(&size); err != nil {
				return err
			}
			if err := s.fits(ctx, size); err != nil {
				return err
			}
			next = environment(id, found[0].Run+1)
			return event(ctx, tx, id, "STARTING", person)
		}); err != nil || next == "" {
			return err
		}
		return s.vacate(ctx, db, id)
	}); err != nil || next == "" {
		return id, err
	}
	return id, s.admit(ctx, next)
}

// Enter starts or finds someone's own cluster behind a warehouse, waits until it runs, and
// uses it, as Use does. note runs in the transaction that settles in which environment
// that is: from then on, Retire knows of it. stops is from Stops. If someone stopped the
// warehouse since, the error is ErrStopped, also if it was started again. If it only stopped to save
// room, it starts again.
func (s *Service) Enter(ctx context.Context, person int64, warehouse string, stops int, note func(ctx context.Context, tx pgx.Tx, environment string) error) (in context.Context, environment string, done func(), err error) {
	for try := 0; ; try++ {
		id, err := s.openSince(ctx, person, warehouse, &stops)
		if err != nil {
			return nil, "", nil, err
		}
		if err := s.wait(ctx, id, stops); err != nil {
			return nil, "", nil, err
		}
		in, environment, done, err := s.Use(ctx, person, id)
		if err == nil {
			if err = s.attach(ctx, id, environment, stops, note); err == nil {
				return in, environment, done, nil
			}
			done()
		}
		if e := (*httpapi.Error)(nil); try < 3 && errors.As(err, &e) && e.Code == "INVALID_STATE" {
			continue // it stopped just now, and openSince says whether someone wanted that
		}
		return nil, "", nil, err
	}
}

func (s *Service) attach(ctx context.Context, id, name string, stops int, note func(context.Context, pgx.Tx, string) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var runs bool
		err := tx.QueryRow(ctx, "SELECT wanted AND waiting_since IS NULL AND stops = $2 AND cluster_id || '-' || run = $3 FROM clusters WHERE cluster_id = $1 FOR SHARE", id, stops, name).Scan(&runs)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !runs {
			return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "The warehouse was stopped."}
		}
		if err != nil {
			return err
		}
		return note(ctx, tx, name)
	})
}

// Retire stops one environment, unless busy says that it is needed. It says whether the
// environment is gone. One that came after it stays.
func (s *Service) Retire(ctx context.Context, name string, busy func(ctx context.Context, tx pgx.Tx) (bool, error)) (gone bool, err error) {
	id := clusterOf(name)
	err = s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error {
		stopped := false
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			var now bool
			err := tx.QueryRow(ctx, "SELECT wanted AND cluster_id || '-' || run = $2 FROM clusters WHERE cluster_id = $1 FOR UPDATE", id, name).Scan(&now)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && !now {
				gone = true
				return nil
			}
			if err != nil {
				return err
			}
			// Nobody can settle in it from here on.
			if needed, err := busy(ctx, tx); err != nil || needed {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE clusters SET "+stop+" WHERE cluster_id = $1", id); err != nil {
				return err
			}
			stopped = true
			return event(ctx, tx, id, "TERMINATING", 0)
		}); err != nil || !stopped {
			return err
		}
		gone = true
		return s.end(ctx, id)
	})
	return gone && err == nil, err
}

var errSlow = errors.New("a warehouse took too long to start")

const stop = "wanted = false, stopped_at = now(), ended = '', waiting_since = NULL, waits_first = false"

// wait returns when a cluster runs. It gives up after longestStart, or when the runner
// doesn't answer.
func (s *Service) wait(ctx context.Context, id string, stops int) error {
	ctx, end := context.WithTimeoutCause(ctx, longestStart, errSlow)
	defer end()
	known := time.Now()
	for {
		found, err := read(ctx, s.DB, "c.cluster_id = $1", id)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return httpapi.Fail(http.StatusNotFound, "The warehouse was deleted.")
		}
		var now int
		if err := s.DB.QueryRow(ctx, "SELECT stops FROM clusters WHERE cluster_id = $1", id).Scan(&now); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		} else if err == nil && now != stops {
			return ErrStopped
		}
		state := found[0].state(s.states(ctx))
		if state != compatible.ComputeStateUNKNOWN {
			known = time.Now()
		}
		switch state {
		case compatible.ComputeStateUNKNOWN:
			if time.Since(known) > making {
				return failed(errors.New("the state of a warehouse is unknown"))
			}
		case compatible.ComputeStateRUNNING:
			return nil
		case compatible.ComputeStateTERMINATED:
			_, why := found[0].reason()
			if why == "" {
				why = "It was stopped."
			}
			return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "The warehouse didn't start. " + why}
		}
		select {
		case <-ctx.Done():
			if errors.Is(context.Cause(ctx), errSlow) {
				return failed(errSlow)
			}
			return context.Cause(ctx)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Own says how someone's own clusters are, by warehouse. One that isn't there never
// started. Nobody else's code runs in them.
func (s *Service) Own(ctx context.Context, person int64) (map[string]compatible.ComputeState, error) {
	found, err := read(ctx, s.DB, "c.warehouse_id IS NOT NULL AND c.person = $1", person)
	if err != nil {
		return nil, err
	}
	out, states := map[string]compatible.ComputeState{}, s.states(ctx)
	for _, c := range found {
		out[c.Warehouse] = c.state(states)
	}
	return out, nil
}

// Behind lists the clusters of a warehouse: someone's own, or everyone's for 0.
func (s *Service) Behind(ctx context.Context, warehouse string, person int64) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT cluster_id FROM clusters WHERE warehouse_id = $1 AND ($2::bigint = 0 OR person = $2)", warehouse, person)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Close stops clusters from Behind, also after their warehouse was deleted. user is
// whoever asked for it.
func (s *Service) Close(ctx context.Context, user int64, ids []string) error {
	for _, id := range ids {
		if err := s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error {
			if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				// This also ends what waits for one that doesn't run.
				if _, err := tx.Exec(ctx, "UPDATE clusters SET stops = stops + 1 WHERE cluster_id = $1", id); err != nil {
					return err
				}
				done, err := tx.Exec(ctx, "UPDATE clusters SET "+stop+" WHERE cluster_id = $1 AND wanted", id)
				if err != nil || done.RowsAffected() == 0 {
					return err
				}
				return event(ctx, tx, id, "TERMINATING", user)
			}); err != nil {
				return err
			}
			return s.end(ctx, id)
		}); err != nil {
			return err
		}
	}
	return nil
}

// MayRunCode says whether someone's code may run in a cluster now. The hidden ones behind
// warehouses are only for SQL.
func MayRunCode(ctx context.Context, db access.Querier, person int64, id string) error {
	if err := access.Check(ctx, db, person, clusters, id, attach); err != nil {
		return err
	}
	var own, hidden bool
	if err := db.QueryRow(ctx, "SELECT person = $2 AND (SELECT active FROM users WHERE user_id = $2), warehouse_id IS NOT NULL OR job_run IS NOT NULL FROM clusters WHERE cluster_id = $1", id, person).Scan(&own, &hidden); err != nil {
		return err
	}
	if !own || hidden {
		return httpapi.Fail(http.StatusForbidden, "Your code can't run in this cluster, because it belongs to someone else.")
	}
	return nil
}

// Environment names the one that a cluster has now, or nothing if it doesn't run.
func Environment(ctx context.Context, db access.Querier, id string) (name string, err error) {
	return name, db.QueryRow(ctx, "SELECT CASE WHEN wanted AND waiting_since IS NULL THEN cluster_id || '-' || run ELSE '' END FROM clusters WHERE cluster_id = $1", id).Scan(&name)
}

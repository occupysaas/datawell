package compute

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/store/storetest"
)

// used makes a person with a running cluster that nobody used for a while.
func used(t *testing.T, ago string) (db *pgxpool.Pool, person int64, service func(Limits) *Service) {
	t.Helper()
	db = storetest.New(t)
	if err := db.QueryRow(t.Context(), "INSERT INTO users (email, display_name, password_hash) VALUES ('mei@example.com', 'Mei Tanaka', '') RETURNING user_id").Scan(&person); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"INSERT INTO clusters (cluster_id, spec, name, size, person, creator, wanted, started_at) VALUES ('a', '{}', 'a', 'small', $1, $1, true, now())",
		"INSERT INTO objects (kind, id) SELECT 'clusters', 'a' WHERE $1::bigint > 0",
		"INSERT INTO object_grants (kind, id, level, user_id) VALUES ('clusters', 'a', 'CAN_MANAGE', $1)",
	} {
		if _, err := db.Exec(t.Context(), sql, person); err != nil {
			t.Fatal(err)
		}
	}
	unused(t, db, ago)
	return db, person, func(l Limits) *Service { return &Service{DB: db, Limits: l} }
}

func unused(t *testing.T, db *pgxpool.Pool, ago string) {
	t.Helper()
	if _, err := db.Exec(t.Context(), "UPDATE clusters SET used_at = now() - $1::interval", ago); err != nil {
		t.Fatal(err)
	}
}

func recent(t *testing.T, db *pgxpool.Pool) (is bool) {
	t.Helper()
	if err := db.QueryRow(t.Context(), "SELECT used_at > now() - interval '5 minutes' FROM clusters").Scan(&is); err != nil {
		t.Fatal(err)
	}
	return is
}

func TestAClusterInUseSaysSo(t *testing.T) {
	t.Parallel()
	db, person, service := used(t, "3 hours")
	s := service(Limits{})
	in, environment, done, err := s.use(t.Context(), person, "a", time.Millisecond)
	if err != nil || environment != "a-1" || !recent(t, db) {
		t.Fatalf("environment %q, error %v", environment, err)
	}
	// A silent query: only the mark says that it runs.
	unused(t, db, "3 hours")
	for !recent(t, db) {
		time.Sleep(time.Millisecond)
	}
	if in.Err() != nil {
		t.Error("the query was ended")
	}
	done()
	unused(t, db, "3 hours")
	time.Sleep(20 * time.Millisecond)
	if recent(t, db) {
		t.Error("it still says that it's used, after the end")
	}

	// The end counts as use too.
	if _, _, done, err = s.Use(t.Context(), person, "a"); err != nil {
		t.Fatal(err)
	}
	unused(t, db, "3 hours")
	done()
	if !recent(t, db) {
		t.Error("the end of a long query doesn't count")
	}
}

func TestAQueryEndsWithItsClusterOrItsTime(t *testing.T) {
	t.Parallel()
	db, person, service := used(t, "0")
	in, _, done, err := service(Limits{MaxRun: time.Millisecond}).Use(t.Context(), person, "a")
	if err != nil {
		t.Fatal(err)
	}
	<-in.Done()
	done()
	if !errors.Is(context.Cause(in), ErrTooLong) {
		t.Errorf("it ended because of %v", context.Cause(in))
	}
	// Started again in between: the new environment isn't the one of this query.
	if in, _, done, err = service(Limits{}).use(t.Context(), person, "a", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, err := db.Exec(t.Context(), "UPDATE clusters SET run = run + 1"); err != nil {
		t.Fatal(err)
	}
	<-in.Done()
	if !errors.Is(context.Cause(in), ErrStopped) {
		t.Errorf("it ended because of %v", context.Cause(in))
	}
}

func TestWhoMayRunSomething(t *testing.T) {
	t.Parallel()
	db, person, service := used(t, "0")
	s := service(Limits{})
	var admin int64
	if err := db.QueryRow(t.Context(), "INSERT INTO users (email, display_name, password_hash, administrator) VALUES ('ada@example.com', 'Ada Bello', '', true) RETURNING user_id").Scan(&admin); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Use(t.Context(), admin, "a"); err == nil {
		t.Error("an administrator may run code as someone else")
	}
	for _, sql := range []string{
		"UPDATE clusters SET waiting_since = now()",
		"UPDATE clusters SET waiting_since = NULL, wanted = false",
		"UPDATE clusters SET wanted = true; UPDATE users SET active = false WHERE NOT administrator",
		"UPDATE users SET active = true; DELETE FROM object_grants",
	} {
		if _, err := db.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.Use(t.Context(), person, "a"); err == nil {
			t.Errorf("may run something after %s", sql)
		}
	}
}

// Stopping an idle cluster and using it change the same row. Whoever comes second
// has to notice.
func TestAQueryThatStartsJustAsTheTimeIsUp(t *testing.T) {
	t.Parallel()
	db, person, service := used(t, "3 hours")
	s := service(Limits{IdleMinutes: 60})
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "UPDATE clusters SET used_at = now() WHERE person = $1", person); err != nil {
		t.Fatal(err)
	}
	closed := make(chan bool, 1)
	go func() {
		conn, err := db.Acquire(context.Background())
		if err != nil {
			t.Error(err)
			closed <- false
			return
		}
		defer conn.Release()
		did, err := s.close(context.Background(), conn, "a", "idle", idle+" AND used_at < now() - interval '60 minutes'")
		if err != nil {
			t.Error(err)
		}
		closed <- did
	}()
	for waits := false; !waits && len(closed) == 0; time.Sleep(time.Millisecond) {
		if err := db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if <-closed {
		t.Error("a cluster was stopped just after someone used it")
	}
}

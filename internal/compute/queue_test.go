package compute

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/runner"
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
	// PostgreSQL can still finish one mark that was cut off, but not one after another.
	late := 0
	for unused(t, db, "3 hours"); late < 10; unused(t, db, "3 hours") {
		if time.Sleep(20 * time.Millisecond); !recent(t, db) {
			break
		}
		late++
	}
	if late == 10 {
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

func TestAQueryEndsIfTheDatabaseCantBeTold(t *testing.T) {
	t.Parallel()
	db, person, service := used(t, "0")
	in, _, done, err := service(Limits{}).use(t.Context(), person, "a", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, err := db.Exec(t.Context(), "ALTER TABLE clusters RENAME TO away"); err != nil {
		t.Fatal(err)
	}
	<-in.Done()
	if !errors.Is(context.Cause(in), ErrUnnoted) {
		t.Errorf("it ended because of %v", context.Cause(in))
	}
}

// pretend starts whatever start allows.
type pretend struct {
	start func(id string) error
	asked []string
}

func (p *pretend) Sizes(context.Context) ([]string, error)                    { return []string{"small"}, nil }
func (p *pretend) List(context.Context) ([]runner.Environment, error)         { return nil, nil }
func (p *pretend) Dial(context.Context, string) (net.Conn, error)             { return nil, nil }
func (p *pretend) Notebook(context.Context, string, string) (net.Conn, error) { return nil, nil }
func (p *pretend) Stop(context.Context, string) error                         { return nil }
func (p *pretend) Start(_ context.Context, id, _ string) (runner.Environment, error) {
	p.asked = append(p.asked, id)
	return runner.Environment{}, p.start(id)
}

// another adds a cluster of the same person, which waits.
func another(t *testing.T, db *pgxpool.Pool, id, ago string) {
	t.Helper()
	for _, sql := range []string{
		"INSERT INTO clusters (cluster_id, spec, name, size, person, creator, wanted, waiting_since) SELECT $1, '{}', $1, 'small', person, person, true, now() - $2::interval FROM clusters WHERE cluster_id = 'a'",
		"INSERT INTO objects (kind, id) SELECT 'clusters', $1 WHERE $2 <> ''",
		"INSERT INTO object_grants (kind, id, level, user_id) SELECT 'clusters', $1, 'CAN_MANAGE', person FROM clusters WHERE cluster_id = 'a' AND $2 <> ''",
	} {
		if _, err := db.Exec(t.Context(), sql, id, ago); err != nil {
			t.Fatal(err)
		}
	}
}

func is(t *testing.T, db *pgxpool.Pool, condition string) {
	t.Helper()
	var ok bool
	if err := db.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM clusters WHERE "+condition+")").Scan(&ok); err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Errorf("no cluster has %s", condition)
	}
}

func TestTheQueueNeedsOneConnection(t *testing.T) {
	t.Parallel()
	db, _, _ := used(t, "20 minutes")
	another(t, db, "b", "1 minute")
	config := db.Config()
	config.MaxConns = 1
	small, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	p := &pretend{}
	p.start = func(string) error { // full until a makes room
		if len(p.asked) == 1 {
			return runner.ErrFull
		}
		return nil
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- (&Service{DB: small, Runner: p, Limits: Limits{IdleMinutes: 60}}).admit(ctx, "b-1") }()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("it waits for a connection that it holds itself")
	}
	is(t, db, "cluster_id = 'b' AND wanted AND waiting_since IS NULL")
	is(t, db, "cluster_id = 'a' AND ended = 'room'")
}

// While the runner says that it's full, the one that waits is cancelled, asks again
// and is behind another now, or has waited for too long.
func TestNobodyMakesRoomForAStartThatIsOver(t *testing.T) {
	t.Parallel()
	for _, change := range []string{
		"wanted = false, waiting_since = NULL",
		"waiting_since = now()",
		"waiting_since = now() - interval '31 minutes'",
	} {
		db, _, _ := used(t, "20 minutes")
		another(t, db, "b", "2 minutes")
		another(t, db, "c", "1 minute")
		p := &pretend{}
		p.start = func(id string) error {
			if id != "b-1" || len(p.asked) > 1 {
				return nil // the other one fits
			}
			if _, err := db.Exec(context.Background(), "UPDATE clusters SET "+change+" WHERE cluster_id = 'b'"); err != nil {
				return err
			}
			return runner.ErrFull
		}
		if err := (&Service{DB: db, Runner: p, Limits: Limits{IdleMinutes: 60}}).admit(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		is(t, db, "cluster_id = 'a' AND wanted")
		is(t, db, "cluster_id = 'c' AND wanted AND waiting_since IS NULL")
	}
}

func TestOneThatCantStartDoesntHoldUpOthers(t *testing.T) {
	t.Parallel()
	db, _, _ := used(t, "0")
	another(t, db, "b", "2 minutes")
	another(t, db, "c", "1 minute")
	p := &pretend{start: func(id string) error {
		if id == "b-1" {
			return errors.New("broken")
		}
		return nil
	}}
	s := &Service{DB: db, Runner: p}
	// Someone who asked for an earlier start of b isn't told about this one.
	if err := s.admit(t.Context(), "b-0"); err != nil {
		t.Errorf("the wrong one is told: %v", err)
	}
	is(t, db, "cluster_id = 'b' AND wanted AND waiting_since IS NOT NULL")
	is(t, db, "cluster_id = 'c' AND wanted AND waiting_since IS NULL")
	if err := s.admit(t.Context(), "b-1"); err == nil {
		t.Error("whoever asked isn't told that it failed")
	}
	is(t, db, "cluster_id = 'b' AND NOT wanted")
}

func TestAPlaceInTheQueueIsForOneWait(t *testing.T) {
	t.Parallel()
	db, _, _ := used(t, "0")
	another(t, db, "b", "31 minutes")
	p := &pretend{start: func(string) error { return nil }}
	s := &Service{DB: db, Runner: p}
	conn, err := db.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if err := s.open(t.Context(), conn, "b", time.Now().Add(-time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	is(t, db, "cluster_id = 'b' AND wanted AND waiting_since IS NOT NULL")
	// And one that waited for too long doesn't start, even if there is room now.
	if err := s.admit(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	is(t, db, "cluster_id = 'b' AND ended = 'queue'")
	if len(p.asked) != 0 {
		t.Errorf("the runner was asked for %s", strings.Join(p.asked, ", "))
	}
}

func TestADatabaseErrorDoesntLoseAStart(t *testing.T) {
	t.Parallel()
	db, _, _ := used(t, "0")
	another(t, db, "b", "1 minute")
	p := &pretend{start: func(string) error { return nil }}
	s := &Service{DB: db, Runner: p}
	if _, err := db.Exec(t.Context(), "ALTER TABLE users RENAME TO away"); err != nil {
		t.Fatal(err)
	}
	// It will start later, so whoever asked isn't told that it failed.
	if err := s.admit(t.Context(), "b-1"); err != nil || len(p.asked) != 0 {
		t.Errorf("error %v, asked for %v", err, p.asked)
	}
	if _, err := db.Exec(t.Context(), "ALTER TABLE away RENAME TO users"); err != nil {
		t.Fatal(err)
	}
	if err := s.admit(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	is(t, db, "cluster_id = 'b' AND wanted AND waiting_since IS NULL")
}

func TestAFailedCreateDoesntDeleteWhatSomeoneElseStarted(t *testing.T) {
	t.Parallel()
	db, person, _ := used(t, "0")
	another(t, db, "b", "0")
	another(t, db, "c", "0")
	if _, err := db.Exec(t.Context(), "UPDATE clusters SET run = 2, waiting_since = NULL, started_at = now() WHERE cluster_id = 'b'; UPDATE clusters SET wanted = false, waiting_since = NULL WHERE cluster_id = 'c'"); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, id := range []string{"b", "c"} {
		if err := forget(t.Context(), conn, person, id); err != nil {
			t.Fatal(err)
		}
	}
	is(t, db, "cluster_id = 'b' AND wanted AND EXISTS (SELECT FROM object_grants g WHERE g.id = 'b')")
	is(t, db, "NOT EXISTS (SELECT FROM clusters c WHERE c.cluster_id = 'c') AND NOT EXISTS (SELECT FROM objects o WHERE o.id = 'c')")
}

// A statement belongs to one environment. It never gets into one that was started after
// someone stopped the first, and an environment that it is in isn't retired.
func TestAStatementAndItsEnvironment(t *testing.T) {
	t.Parallel()
	db, _, service := used(t, "0")
	s := service(Limits{})
	settle := func(name string, stops int) error {
		return s.attach(t.Context(), "a", name, stops, func(context.Context, pgx.Tx, string) error { return nil })
	}
	if err := settle("a-1", 0); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"stops = 1", "stops = 0, wanted = false", "wanted = true, run = 2"} {
		if _, err := db.Exec(t.Context(), "UPDATE clusters SET "+change); err != nil {
			t.Fatal(err)
		}
		if err := settle("a-1", 0); err == nil {
			t.Errorf("it gets into one with %s", change)
		}
	}
	// Whoever settles first is seen by Retire, which waits.
	inside, asked := make(chan struct{}), make(chan bool, 1)
	var noted atomic.Bool
	go func() {
		<-inside
		gone, err := s.Retire(t.Context(), "a-2", func(context.Context, pgx.Tx) (bool, error) { return noted.Load(), nil })
		asked <- gone || err != nil
	}()
	if err := s.attach(t.Context(), "a", "a-2", 0, func(context.Context, pgx.Tx, string) error {
		close(inside)
		time.Sleep(50 * time.Millisecond)
		noted.Store(true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if <-asked {
		t.Error("an environment in use was retired")
	}
	if gone, err := s.Retire(t.Context(), "a-1", nil); !gone || err != nil {
		t.Errorf("an earlier one gives %v, %v", gone, err)
	}
	var wanted bool
	if err := db.QueryRow(t.Context(), "SELECT wanted FROM clusters").Scan(&wanted); err != nil || !wanted {
		t.Errorf("the later one was stopped, %v", err)
	}
}

// The stop can come before the work on an accepted statement has begun, and before the
// person ever had an environment.
func TestStoppingEndsWhatWaits(t *testing.T) {
	t.Parallel()
	db, person, service := used(t, "0")
	var warehouse string
	if err := db.QueryRow(t.Context(), "SELECT warehouse_id FROM warehouses").Scan(&warehouse); err != nil {
		t.Fatal(err)
	}
	p := &pretend{start: func(string) error { return nil }}
	s := service(Limits{})
	s.Runner = p
	id, stops, err := Stops(t.Context(), db, person, warehouse)
	if err != nil || stops != 0 {
		t.Fatalf("%d stops, %v", stops, err)
	}
	if err := s.Close(t.Context(), person, []string{id}); err != nil {
		t.Fatal(err)
	}
	enter := func() error {
		_, _, _, err := s.Enter(t.Context(), person, warehouse, stops, func(context.Context, pgx.Tx, string) error {
			t.Error("it runs")
			return nil
		})
		return err
	}
	if err := enter(); !errors.Is(err, ErrStopped) || len(p.asked) != 0 {
		t.Errorf("gives %v and starts %v", err, p.asked)
	}
	// Started again by someone: still not for the old one, and it doesn't wait for that.
	if _, err := s.Open(t.Context(), person, warehouse); err != nil || len(p.asked) != 1 {
		t.Fatalf("starts %v, %v", p.asked, err)
	}
	if err := enter(); !errors.Is(err, ErrStopped) {
		t.Errorf("gives %v", err)
	}
	if err := s.wait(t.Context(), id, stops); !errors.Is(err, ErrStopped) {
		t.Errorf("waiting gives %v", err)
	}
	if _, now, err := Stops(t.Context(), db, person, warehouse); err != nil || now != 1 {
		t.Errorf("%d stops, %v", now, err)
	}
}

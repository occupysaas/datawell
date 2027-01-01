// Package compute answers the compatible operations for clusters. A cluster is
// an environment: one container in which one person's code runs. The runner starts
// it. This package decides who may ask for that.
package compute

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/runner"
)

const (
	clusters = "clusters" // in object_kinds
	attach   = compatible.IamPermissionLevelCANATTACHTO
	restart  = compatible.IamPermissionLevelCANRESTART
	manage   = compatible.IamPermissionLevelCANMANAGE

	// How long one change may take, and until a missing environment counts as gone.
	making = 2 * time.Minute
	// How many changes run at once. Each holds a connection to the database.
	atOnce = 2
)

// Runner starts environments. runner.Client is the real one.
type Runner interface {
	Sizes(ctx context.Context) ([]string, error)
	List(ctx context.Context) ([]runner.Environment, error)
	Start(ctx context.Context, id, size string) (runner.Environment, error)
	Stop(ctx context.Context, id string) error
	// Dial connects to Spark in one. Trust nothing that comes from it.
	Dial(ctx context.Context, id string) (net.Conn, error)
	// Notebook starts a Python in one. packages names a folder in there.
	Notebook(ctx context.Context, id, packages string) (net.Conn, error)
}

// Service answers the operations for clusters.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
	// Runner is nil if running code isn't set up.
	Runner Runner
	// Libraries prepares Python packages. Nil means that it isn't set up.
	Libraries *libraries.Service
	Limits

	once      sync.Once
	slots     chan struct{}
	admitting chan struct{} // one at a time, or they would take all connections
	mu        sync.Mutex
	turns     map[string]*turn // by cluster
}

func (s *Service) prepare() {
	s.slots, s.admitting, s.turns = make(chan struct{}, atOnce), make(chan struct{}, 1), map[string]*turn{}
}

type turn struct {
	free    chan struct{}
	waiting int
}

// take waits for this server's turn to change a cluster, before that costs a slot
// and a connection to the database.
func (s *Service) take(ctx context.Context, id string) (give func(), err error) {
	s.mu.Lock()
	t := s.turns[id]
	if t == nil {
		t = &turn{free: make(chan struct{}, 1)}
		s.turns[id] = t
	}
	t.waiting++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if t.waiting--; t.waiting == 0 {
			delete(s.turns, id)
		}
	}
	select {
	case t.free <- struct{}{}:
		return func() { <-t.free; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// Routes adds the operations.
func (s *Service) Routes(mux *http.ServeMux) {
	s.libraryRoutes(mux)
	const base = "/api/2.1/clusters/"
	mux.HandleFunc("POST "+base+"create", s.Auth.Require(s.create))
	mux.HandleFunc("POST "+base+"edit", s.Auth.Require(s.edit))
	mux.HandleFunc("POST "+base+"update", s.Auth.Require(s.update))
	mux.HandleFunc("GET "+base+"get", s.Auth.Require(s.get))
	mux.HandleFunc("GET "+base+"list", s.Auth.Require(s.list))
	mux.HandleFunc("POST "+base+"events", s.Auth.Require(s.events))
	mux.HandleFunc("GET "+base+"list-node-types", s.Auth.Require(nodeTypes))
	mux.HandleFunc("GET "+base+"spark-versions", s.Auth.Require(versions))
	mux.HandleFunc("POST "+base+"start", s.Auth.Require(s.start))
	mux.HandleFunc("POST "+base+"restart", s.Auth.Require(s.restart))
	mux.HandleFunc("POST "+base+"delete", s.Auth.Require(s.stop))
	mux.HandleFunc("POST "+base+"permanent-delete", s.Auth.Require(s.remove))
}

func nodeTypes(w http.ResponseWriter, _ *http.Request, _ auth.User) error {
	all := make([]compatible.ComputeNodeType, len(sizes))
	for i, z := range sizes {
		all[i] = compatible.ComputeNodeType{
			NodeTypeId: z.name, InstanceTypeId: z.name, MemoryMb: z.memoryMB, NumCores: z.cores,
			Category: "General purpose", Description: z.name, DisplayOrder: &i,
		}
	}
	httpapi.JSON(w, http.StatusOK, compatible.ComputeListNodeTypesResponse{NodeTypes: &all})
	return nil
}

func versions(w http.ResponseWriter, _ *http.Request, _ auth.User) error {
	httpapi.JSON(w, http.StatusOK, compatible.ComputeGetSparkVersionsResponse{
		Versions: &[]compatible.ComputeSparkVersion{{Key: new(sparkVersion), Name: new(sparkName)}},
	})
	return nil
}

func (s *Service) ready() error {
	if s.Runner == nil {
		return bad("Running code isn't set up on this server.")
	}
	return nil
}

// failed says what went wrong with the runner, without details that only its log
// should have.
func failed(err error) error {
	slog.Error("the runner didn't do what was asked", "error", err)
	return &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "The program that runs code doesn't answer. Try again later."}
}

// detached goes on when the one who asked has gone, so that the database and the
// runner agree.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), making)
}

// afterwards is for what has to be put right even if the time for the change is up.
func afterwards(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// alone runs do while nothing else changes the cluster, on any server with this
// database. The database and the runner can't change together, so without this one
// request could undo half of another. do must use db and no other connection.
func (s *Service) alone(ctx context.Context, id string, do func(ctx context.Context, db *pgxpool.Conn) error) error {
	s.once.Do(s.prepare)
	ctx, done := detached(ctx)
	defer done()
	give, err := s.take(ctx, id)
	if err != nil {
		return failed(err)
	}
	defer give()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return failed(ctx.Err())
	}
	return s.locked(ctx, "cluster "+id, do)
}

// locked runs do while no other server holds the lock.
func (s *Service) locked(ctx context.Context, name string, do func(ctx context.Context, db *pgxpool.Conn) error) error {
	db, err := s.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer db.Release()
	return hold(ctx, db, name, do)
}

// hold is locked for whoever has a connection already.
func hold(ctx context.Context, db *pgxpool.Conn, name string, do func(ctx context.Context, db *pgxpool.Conn) error) error {
	if _, err := db.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", name); err != nil {
		return err
	}
	defer func() {
		ctx, done := afterwards(ctx)
		defer done()
		if _, err := db.Exec(ctx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", name); err != nil {
			_ = db.Conn().Close(ctx) // which ends the lock too
		}
	}()
	return do(ctx, db)
}

// person finds the one whose code will run.
func person(ctx context.Context, db access.Querier, u auth.User, name string) (id int64, err error) {
	if name == "" {
		return u.ID, nil
	}
	err = db.QueryRow(ctx, "SELECT user_id FROM users WHERE (email_matches(email, $1) OR application_id::text = lower($1)) AND active AND NOT removed", name).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	var administrator bool // as it is now, not when the request came in
	if err := db.QueryRow(ctx, "SELECT administrator FROM users WHERE user_id = $1", u.ID).Scan(&administrator); err != nil {
		return 0, err
	}
	if id != u.ID && !administrator {
		return 0, httpapi.Fail(http.StatusForbidden, "Only an administrator can make a cluster for someone else.")
	}
	if id == 0 {
		return 0, bad("The person in single_user_name doesn't exist.")
	}
	return id, nil
}

func event(ctx context.Context, tx pgx.Tx, id, kind string, user int64) error {
	_, err := tx.Exec(ctx, "INSERT INTO cluster_events (cluster_id, type, user_id) VALUES ($1, $2, nullif($3::bigint, 0))", id, kind, user)
	return err
}

func mayCreate(ctx context.Context, db access.Querier, user int64) error {
	ok, err := access.Entitled(ctx, db, user, "allow-cluster-create")
	if err == nil && !ok {
		err = httpapi.Fail(http.StatusForbidden, "You may not create clusters. An administrator can allow it for you or your group.")
	}
	return err
}

// MayCreate says whether someone may have environments of their own for code.
func MayCreate(ctx context.Context, db access.Querier, person int64) error {
	return mayCreate(ctx, db, person)
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	if err := mayCreate(ctx, s.DB, u.ID); err != nil {
		return err
	}
	in, err := httpapi.Read[spec](w, r)
	if err != nil {
		return err
	}
	wanted, err := in.read()
	if err != nil {
		return err
	}
	if err := s.ready(); err != nil {
		return err
	}
	if err := s.fits(ctx, wanted.size); err != nil {
		return err
	}
	id := strings.ToLower(rand.Text())
	if wanted.name == "" {
		wanted.name = id
	}
	if err := s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error {
		return s.make(ctx, db, u, id, in, wanted)
	}); err != nil {
		return err
	}
	if err := s.admit(ctx, environment(id, 1)); err != nil {
		if undo := s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error { return forget(ctx, db, u.ID, id) }); undo != nil {
			slog.Error("could not forget a cluster that didn't start", "cluster", id, "error", undo)
		}
		return err
	}
	httpapi.JSON(w, http.StatusOK, compatible.ComputeCreateClusterResponse{ClusterId: &id})
	return nil
}

func (s *Service) make(ctx context.Context, db *pgxpool.Conn, u auth.User, id string, in spec, wanted wish) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if err := mayCreate(ctx, tx, u.ID); err != nil { // it can have changed while this waited
			return err
		}
		owner, err := person(ctx, tx, u, wanted.person)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO clusters (cluster_id, spec, name, size, person, creator, wanted, idle_minutes, waiting_since) VALUES ($1, $2, $3, $4, $5, $6, true, $7, now())`,
			id, in, wanted.name, wanted.size, owner, u.ID, wanted.idle); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO objects (kind, id) VALUES ($1, $2)", clusters, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO object_grants (kind, id, level, user_id) SELECT $1, $2, $3, p FROM (SELECT DISTINCT unnest($4::bigint[])) x (p)",
			clusters, id, string(manage), []int64{u.ID, owner}); err != nil {
			return err
		}
		return event(ctx, tx, id, "CREATING", u.ID)
	})
}

// forget deletes a cluster that never started, unless someone else has seen it in the
// list and started it since. Then it stays.
func forget(ctx context.Context, db *pgxpool.Conn, user int64, id string) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, user, "api"); err != nil {
			return err
		}
		done, err := tx.Exec(ctx, "DELETE FROM clusters WHERE cluster_id = $1 AND run = 1 AND NOT wanted AND started_at IS NULL", id)
		if err != nil || done.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM objects WHERE kind = $1 AND id = $2", clusters, id)
		return err
	})
}

// cluster is a row, with the names of its people.
type cluster struct {
	ID, Name, Size      string
	Spec                spec
	Person              int64
	PersonName, Creator string
	Active, Wanted      bool
	Created             time.Time
	Started, Stopped    *time.Time
	Ended               string
	Run                 int
	IdleMinutes         *int
	Waits, Waited       bool   // for room, and for too long
	Warehouse           string // empty for an ordinary one
}

// environment is what the runner calls one. Each start has a name of its own, so
// one that is left over, after a crash for example, is never taken for the new one.
func environment(id string, run int) string { return id + "-" + strconv.Itoa(run) }

// clusterOf is the way back. Something unknown gives a cluster that doesn't exist.
func clusterOf(environment string) string {
	if at := strings.LastIndexByte(environment, '-'); at > 0 {
		return environment[:at]
	}
	return environment
}

const selectClusters = `SELECT c.cluster_id, c.name, c.size, c.spec, c.person, coalesce(p.email::text, p.application_id::text, ''),
		coalesce(m.email::text, m.application_id::text, ''), p.active, c.wanted, c.created_at, c.started_at, c.stopped_at, c.ended, c.run,
		c.idle_minutes, c.waiting_since IS NOT NULL, coalesce(c.waiting_since < now() - ` + longestWait + `, false), coalesce(c.warehouse_id, '')
	FROM clusters c JOIN users p ON p.user_id = c.person JOIN users m ON m.user_id = c.creator WHERE `

func read(ctx context.Context, db access.Querier, where string, args ...any) ([]cluster, error) {
	rows, err := db.Query(ctx, selectClusters+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[cluster])
}

// one returns a cluster if the person has the level on it.
func one(ctx context.Context, db access.Querier, user int64, id string, level access.Level) (cluster, error) {
	if err := access.Check(ctx, db, user, clusters, id, level); err != nil {
		return cluster{}, err
	}
	found, err := read(ctx, db, "c.cluster_id = $1", id)
	if err != nil {
		return cluster{}, err
	}
	if len(found) == 0 { // deleted since
		return cluster{}, httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	}
	return found[0], nil
}

// states asks the runner once for all environments. Nil means that it doesn't answer.
func (s *Service) states(ctx context.Context) map[string]string {
	if s.Runner == nil {
		return map[string]string{}
	}
	all, err := s.Runner.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("the runner doesn't answer", "error", err)
		}
		return nil
	}
	states := make(map[string]string, len(all))
	for _, e := range all {
		states[e.ID] = e.State
	}
	return states
}

func (c cluster) state(states map[string]string) compatible.ComputeState {
	switch now := states[environment(c.ID, c.Run)]; {
	case !c.Wanted:
		return compatible.ComputeStateTERMINATED
	case c.Waits:
		return compatible.ComputeStatePENDING
	case states == nil:
		return compatible.ComputeStateUNKNOWN
	case now == "running":
		return compatible.ComputeStateRUNNING
	case now == "starting", now == "" && c.Started != nil && time.Since(*c.Started) < making:
		return compatible.ComputeStatePENDING
	}
	return compatible.ComputeStateTERMINATED // it ended by itself
}

// settled is state for whoever asked for states in alone. Nothing is being started then,
// so an environment that isn't there is gone, however short ago it started.
func (c cluster) settled(states map[string]string) compatible.ComputeState {
	c.Started = nil
	return c.state(states)
}

func millis(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	return new(t.UnixMilli())
}

// reason says why a cluster doesn't run: a code and a sentence.
func (c cluster) reason() (reason, message string) {
	reason = "USER_REQUEST"
	switch {
	case c.Wanted, c.Ended == "lost":
		reason, message = "DRIVER_UNREACHABLE", "It ended by itself, for example because it ran out of memory."
	case c.Ended == "account":
		message = "The account of the person who uses it was turned off."
	case c.Ended == "rights":
		message = "The person who uses it lost their permission while it waited for room."
	case c.Ended == "idle":
		reason, message = "INACTIVITY", "Nobody used it for a while."
	case c.Ended == "room":
		reason, message = "INACTIVITY", "Nobody used it for 10 minutes or more, and someone else needed the room."
	case c.Ended == "queue":
		reason, message = "CLUSTER_OPERATION_TIMEOUT", "There was no room for it within 30 minutes. Start it again to try once more."
	case c.Ended == "size":
		reason, message = "INVALID_ARGUMENT", "This server is too small for its size."
	}
	return reason, message
}

func (s *Service) answer(c cluster, states map[string]string) map[string]any {
	minutes := s.IdleMinutes
	if c.IdleMinutes != nil {
		minutes = *c.IdleMinutes
	}
	state := c.state(states)
	z := sizes[slices.IndexFunc(sizes, func(z size) bool { return z.name == c.Size })]
	out := map[string]any{
		"cluster_id": c.ID, "cluster_name": c.Name, "spark_version": sparkVersion, "node_type_id": c.Size, "driver_node_type_id": c.Size,
		"num_workers": 0, "is_single_node": true, "data_security_mode": "SINGLE_USER", "single_user_name": c.PersonName,
		"creator_user_name": c.Creator, "cluster_source": "API", "cluster_cores": z.cores, "cluster_memory_mb": z.memoryMB,
		"autotermination_minutes": minutes, "state": state, "start_time": c.Created.UnixMilli(), "spec": c.Spec,
	}
	if tags, ok := c.Spec["custom_tags"]; ok {
		out["custom_tags"] = tags
	}
	if c.Started != nil {
		out["last_restarted_time"] = millis(c.Started)
	}
	if c.Wanted && c.Waits {
		out["state_message"] = "It waits for room, because no more clusters fit on this server now."
	}
	if state == compatible.ComputeStateTERMINATED {
		reason, message := c.reason()
		out["state_message"] = message
		out["termination_reason"] = map[string]any{"code": reason}
		if c.Stopped != nil {
			out["terminated_time"] = millis(c.Stopped)
		}
	}
	return out
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, u auth.User) error {
	c, err := one(r.Context(), s.DB, u.ID, r.URL.Query().Get("cluster_id"), attach)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, s.answer(c, s.states(r.Context())))
	return nil
}

// bounds reads where a page starts, which is what its token says, and its size.
func bounds(token string, size, usual, most int) (start, limit int, err error) {
	if token != "" {
		if start, err = strconv.Atoi(token); err != nil || start < 0 {
			return 0, 0, bad("page_token isn't one that was given out.")
		}
	}
	if size < 0 {
		return 0, 0, bad("page_size can't be negative.")
	}
	if size == 0 {
		size = usual
	}
	return start, min(size, most), nil
}

// around gives the tokens of the pages after and before one.
func around(start, size, total int) (next, previous string) {
	if start < total-size {
		next = strconv.Itoa(start + size)
	}
	if start > 0 {
		previous = strconv.Itoa(max(start-size, 0))
	}
	return next, previous
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	order := map[string]string{"": "c.created_at DESC", "CLUSTER_NAME": "lower(c.name)", "DEFAULT": "c.created_at DESC"}[q.Get("sort_by.field")]
	if order == "" {
		return bad("Clusters can be sorted by CLUSTER_NAME or DEFAULT.")
	}
	if q.Get("sort_by.direction") == "DESC" && !strings.HasSuffix(order, "DESC") {
		order += " DESC"
	}
	size := 0
	if text := q.Get("page_size"); text != "" {
		var err error
		if size, err = strconv.Atoi(text); err != nil {
			return bad("page_size must be a whole number.")
		}
	}
	found, err := read(r.Context(), s.DB, "access_rank($1, $2, c.cluster_id) > 0 ORDER BY "+order+", c.cluster_id", u.ID, clusters)
	if err != nil {
		return err
	}
	states := s.states(r.Context())
	in := func(name, value string) bool { return len(q[name]) == 0 || slices.Contains(q[name], value) }
	found = slices.DeleteFunc(found, func(c cluster) bool {
		return !in("filter_by.cluster_states", string(c.state(states))) || !in("filter_by.cluster_sources", "API") ||
			q.Get("filter_by.is_pinned") == "true" || q.Get("filter_by.policy_id") != ""
	})
	start, size, err := bounds(q.Get("page_token"), size, 20, 100)
	if err != nil {
		return err
	}
	next, previous := around(start, size, len(found))
	part := found[min(start, len(found)):]
	part = part[:min(size, len(part))]
	all := make([]any, len(part))
	for i, c := range part {
		all[i] = s.answer(c, states)
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"clusters": all, "next_page_token": next, "prev_page_token": previous})
	return nil
}

type named struct {
	ID string `json:"cluster_id"`
}

// change checks what the person may do with a cluster, and changes it. Call it in alone.
func change(ctx context.Context, db *pgxpool.Conn, u auth.User, id string, level access.Level, do func(tx pgx.Tx, c cluster) error) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		// Permissions change under this lock, so nobody loses theirs before this is done.
		if _, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind = $1 AND id = $2 FOR UPDATE", clusters, id); err != nil {
			return err
		}
		c, err := one(ctx, tx, u.ID, id, level)
		if err != nil {
			return err
		}
		return do(tx, c)
	})
}

// run starts a cluster. again is for one that runs already.
func (s *Service) run(ctx context.Context, u auth.User, id string, again bool) error {
	next := ""
	if err := s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error {
		states := s.states(ctx)
		if err := change(ctx, db, u, id, restart, func(tx pgx.Tx, c cluster) error {
			if err := s.ready(); err != nil {
				return err
			}
			state := c.settled(states)
			if again != (state == compatible.ComputeStateRUNNING || state == compatible.ComputeStatePENDING) && state != compatible.ComputeStateUNKNOWN {
				return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "The cluster is " + string(state) + "."}
			}
			if !c.Active {
				return bad("The account of the person who uses this cluster is turned off.")
			}
			if err := s.fits(ctx, c.Size); err != nil {
				return err
			}
			kind := "STARTING"
			if again {
				kind = "RESTARTING"
			}
			next = environment(id, c.Run+1)
			if _, err := tx.Exec(ctx, "UPDATE clusters SET run = run + 1, "+enqueue+" WHERE cluster_id = $1", id, again); err != nil {
				return err
			}
			return event(ctx, tx, id, kind, u.ID)
		}); err != nil {
			return err
		}
		return s.vacate(ctx, db, id)
	}); err != nil {
		return err
	}
	return s.admit(ctx, next)
}

// vacate stops the earlier environment of a cluster that starts again. Call it in alone.
func (s *Service) vacate(ctx context.Context, db *pgxpool.Conn, id string) error {
	err := s.end(ctx, id)
	if err == nil {
		return nil
	}
	ctx, done := afterwards(ctx)
	defer done()
	if _, undo := db.Exec(ctx, "UPDATE clusters SET wanted = false, stopped_at = now(), waiting_since = NULL, waits_first = false WHERE cluster_id = $1", id); undo != nil {
		// So it still waits, and will start.
		slog.Error("could not note that a cluster didn't start", "cluster", id, "error", undo)
		return nil
	}
	return err
}

func done(w http.ResponseWriter) error {
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

func (s *Service) start(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[named](w, r)
	if err != nil {
		return err
	}
	if err := s.run(r.Context(), u, in.ID, false); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) restart(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[named](w, r)
	if err != nil {
		return err
	}
	if err := s.run(r.Context(), u, in.ID, true); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) stop(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[named](w, r)
	if err != nil {
		return err
	}
	if err := s.alone(r.Context(), in.ID, func(ctx context.Context, db *pgxpool.Conn) error {
		if err := change(ctx, db, u, in.ID, restart, func(tx pgx.Tx, c cluster) error {
			if !c.Wanted {
				return nil
			}
			if _, err := tx.Exec(ctx, "UPDATE clusters SET wanted = false, stopped_at = now(), ended = '', waiting_since = NULL, waits_first = false WHERE cluster_id = $1", in.ID); err != nil {
				return err
			}
			return event(ctx, tx, in.ID, "TERMINATING", u.ID)
		}); err != nil {
			return err
		}
		return s.end(ctx, in.ID)
	}); err != nil {
		return err
	}
	return done(w)
}

// end stops every environment of a cluster. If the runner doesn't answer, Tidy does
// it later.
func (s *Service) end(ctx context.Context, id string) error { return s.endBut(ctx, id, "") }

func (s *Service) endBut(ctx context.Context, id, keep string) error {
	if s.Runner == nil {
		return nil
	}
	all, err := s.Runner.List(ctx)
	if err != nil {
		return failed(err)
	}
	for _, e := range all {
		if clusterOf(e.ID) != id || e.ID == keep {
			continue
		}
		if err := s.Runner.Stop(ctx, e.ID); err != nil && !errors.Is(err, runner.ErrMissing) {
			return failed(err)
		}
	}
	return nil
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[named](w, r)
	if err != nil {
		return err
	}
	if err := s.alone(r.Context(), in.ID, func(ctx context.Context, db *pgxpool.Conn) error {
		if err := change(ctx, db, u, in.ID, manage, func(tx pgx.Tx, _ cluster) error {
			if _, err := tx.Exec(ctx, "DELETE FROM objects WHERE kind = $1 AND id = $2", clusters, in.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "DELETE FROM clusters WHERE cluster_id = $1", in.ID)
			return err
		}); err != nil {
			return err
		}
		return s.end(ctx, in.ID)
	}); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) edit(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[spec](w, r)
	if err != nil {
		return err
	}
	id, err := field[string](in, "cluster_id")
	if err != nil {
		return err
	}
	delete(in, "cluster_id")
	return s.alter(w, r, u, id, func(spec) (spec, error) { return in, nil })
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[struct {
		named
		Mask    string `json:"update_mask"`
		Cluster spec   `json:"cluster"`
	}](w, r)
	if err != nil {
		return err
	}
	return s.alter(w, r, u, in.ID, func(now spec) (spec, error) {
		if strings.TrimSpace(in.Mask) == "" {
			return nil, bad("Name the fields to change in update_mask.")
		}
		if in.Mask == "*" {
			return in.Cluster, nil
		}
		for name := range strings.SplitSeq(in.Mask, ",") {
			name = strings.TrimSpace(name)
			if value, ok := in.Cluster[name]; ok {
				now[name] = value
			} else {
				delete(now, name)
			}
		}
		return now, nil
	})
}

// alter changes the settings of a cluster. One that runs starts again if it has to.
func (s *Service) alter(w http.ResponseWriter, r *http.Request, u auth.User, id string, next func(now spec) (spec, error)) error {
	again, started := false, ""
	if err := s.alone(r.Context(), id, func(ctx context.Context, db *pgxpool.Conn) error {
		if err := change(ctx, db, u, id, manage, func(tx pgx.Tx, c cluster) error {
			changed, err := next(c.Spec)
			if err != nil {
				return err
			}
			wanted, err := changed.read()
			if err != nil {
				return err
			}
			if wanted.name == "" {
				wanted.name = c.Name
			}
			owner := c.Person
			if wanted.person != "" && !strings.EqualFold(wanted.person, c.PersonName) {
				if owner, err = person(ctx, tx, u, wanted.person); err != nil {
					return err
				}
			}
			// Only these two need a new environment. Another person must never get the
			// one that someone's code ran in.
			again = c.Wanted && (wanted.size != c.Size || owner != c.Person)
			if again {
				if err := s.ready(); err != nil {
					return err
				}
			}
			if s.Runner != nil && wanted.size != c.Size {
				if err := s.fits(ctx, wanted.size); err != nil {
					return err
				}
			}
			if owner != c.Person {
				if _, err := tx.Exec(ctx, `INSERT INTO object_grants (kind, id, level, user_id) VALUES ($1, $2, $3, $4)
					ON CONFLICT (kind, id, user_id, group_id) DO UPDATE SET level = excluded.level`, clusters, id, string(manage), owner); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE clusters SET spec = $2, name = $3, size = $4, person = $5, idle_minutes = $6 WHERE cluster_id = $1`,
				id, changed, wanted.name, wanted.size, owner, wanted.idle); err != nil {
				return err
			}
			if again {
				started = environment(id, c.Run+1)
				if _, err := tx.Exec(ctx, "UPDATE clusters SET run = run + 1, "+enqueue+" WHERE cluster_id = $1", id, true); err != nil {
					return err
				}
			}
			return event(ctx, tx, id, "EDITED", u.ID)
		}); err != nil || !again {
			return err
		}
		return s.vacate(ctx, db, id)
	}); err != nil {
		return err
	}
	if again {
		if err := s.admit(r.Context(), started); err != nil {
			return err
		}
	}
	return done(w)
}

func (s *Service) events(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.ComputeGetEvents](w, r)
	if err != nil {
		return err
	}
	if _, err := one(r.Context(), s.DB, u.ID, in.ClusterId, attach); err != nil {
		return err
	}
	order := "DESC"
	if in.Order != nil && string(*in.Order) == "ASC" {
		order = "ASC"
	}
	types := []string{}
	if in.EventTypes != nil {
		for _, t := range *in.EventTypes {
			types = append(types, string(t))
		}
	}
	// Older programs use an offset and a limit, newer ones a token and a size.
	token, size := "", 0
	if in.Offset != nil && *in.Offset != 0 {
		token = strconv.FormatInt(*in.Offset, 10)
	}
	if in.PageToken != nil && *in.PageToken != "" {
		token = *in.PageToken
	}
	if in.Limit != nil {
		size = int(min(*in.Limit, 500))
	}
	if in.PageSize != nil && *in.PageSize != 0 {
		size = *in.PageSize
	}
	start, size, err := bounds(token, size, 50, 500)
	if err != nil {
		return err
	}
	const matching = ` FROM cluster_events e LEFT JOIN users u USING (user_id)
		WHERE e.cluster_id = $1 AND (cardinality($2::text[]) = 0 OR e.type = ANY ($2))
		  AND (coalesce($3::bigint, 0) = 0 OR e.at >= to_timestamp($3 / 1000.0)) AND (coalesce($4::bigint, 0) = 0 OR e.at <= to_timestamp($4 / 1000.0))`
	var total int
	if err := s.DB.QueryRow(r.Context(), "SELECT count(*)"+matching, in.ClusterId, types, in.StartTime, in.EndTime).Scan(&total); err != nil {
		return err
	}
	rows, err := s.DB.Query(r.Context(), "SELECT e.at, e.type, coalesce(u.email::text, u.application_id::text, '')"+matching+
		" ORDER BY e.at "+order+", e.event_id "+order+" LIMIT $5 OFFSET $6", in.ClusterId, types, in.StartTime, in.EndTime, size, start)
	if err != nil {
		return err
	}
	part, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var at time.Time
		var kind, who string
		if err := row.Scan(&at, &kind, &who); err != nil {
			return nil, err
		}
		details := map[string]any{}
		if who != "" {
			details["user"] = who
		}
		return map[string]any{"cluster_id": in.ClusterId, "timestamp": at.UnixMilli(), "type": kind, "details": details}, nil
	})
	if err != nil {
		return err
	}
	next, previous := around(start, size, total)
	answer := map[string]any{"events": part, "total_count": total, "next_page_token": next, "prev_page_token": previous}
	if next != "" {
		following := in
		start, _ := strconv.ParseInt(next, 10, 64)
		following.Offset, following.PageToken = &start, nil
		answer["next_page"] = following
	}
	httpapi.JSON(w, http.StatusOK, answer)
	return nil
}

// Tidy makes the runner and the database agree again. It stops environments that
// shouldn't run: of someone whose account was turned off, of a cluster that was
// deleted, that nobody uses, and those that couldn't be stopped when they should have
// been. It ends waits that took too long, and starts whatever fits now. And it
// notes which clusters ended by themselves, or never started because this server
// stopped in between.
func (s *Service) Tidy(ctx context.Context) error {
	if _, err := s.DB.Exec(ctx, "DELETE FROM clusters c WHERE job_run IS NOT NULL AND NOT EXISTS(SELECT FROM job_runs WHERE id=c.job_run AND ended IS NULL)"); err != nil {
		return err
	}
	if s.Runner == nil {
		return nil
	}
	states := s.states(ctx)
	if states == nil {
		return nil // it was logged
	}
	// And those whose account was turned off, that were idle or waited for too long.
	rows, err := s.DB.Query(ctx, `SELECT c.cluster_id, c.cluster_id || '-' || c.run, c.waiting_since IS NOT NULL,
			NOT u.active OR coalesce(c.waiting_since < now() - `+longestWait+`, false)
			OR c.waiting_since IS NULL AND coalesce(c.idle_minutes, $1) > 0 AND c.used_at < now() - make_interval(mins => coalesce(c.idle_minutes, $1))
		FROM clusters c JOIN users u ON u.user_id = c.person WHERE c.wanted`, s.IdleMinutes)
	if err != nil {
		return err
	}
	type row struct {
		ID, Environment string
		Waits, Over     bool
	}
	wanted, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return err
	}
	var suspects []string
	for id := range states {
		if !slices.ContainsFunc(wanted, func(w row) bool { return w.Environment == id }) {
			suspects = append(suspects, clusterOf(id))
		}
	}
	for _, w := range wanted {
		if state := states[w.Environment]; w.Over || !w.Waits && (state == "" || state == "stopped") {
			suspects = append(suspects, w.ID)
		}
	}
	slices.Sort(suspects)
	var wrong []error
	for _, id := range slices.Compact(suspects) {
		// What was seen above may be old by now.
		wrong = append(wrong, s.alone(ctx, id, func(ctx context.Context, db *pgxpool.Conn) error { return s.settle(ctx, db, id) }))
	}
	return errors.Join(append(wrong, s.admit(ctx, ""))...)
}

// settle looks at one cluster again and puts it right. Call it in alone.
func (s *Service) settle(ctx context.Context, db *pgxpool.Conn, id string) error {
	states := s.states(ctx)
	if states == nil {
		return nil
	}
	found, err := read(ctx, db, "c.cluster_id = $1", id)
	if err != nil {
		return err
	}
	if len(found) == 1 && found[0].Wanted {
		c, why, condition := found[0], "idle", idle+" AND used_at < now() - make_interval(mins => coalesce(idle_minutes, $3))"
		switch {
		case !c.Active:
			why, condition = "account", "true"
		case c.Waited:
			why, condition = "queue", "true"
		case c.state(states) == compatible.ComputeStateTERMINATED:
			why, condition = "lost", "true"
		}
		closed, err := s.close(ctx, db, id, why, condition)
		if err != nil {
			return err
		}
		if !closed {
			// It is as it should be. Only earlier environments go.
			return s.endBut(ctx, id, environment(id, c.Run))
		}
	}
	return s.end(ctx, id)
}

// Run tidies up until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if s.Runner == nil {
		return
	}
	for {
		if err := s.Tidy(ctx); err != nil && ctx.Err() == nil {
			slog.Error("stopping environments that shouldn't run", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}

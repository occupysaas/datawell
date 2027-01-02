package notebooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/secrets"
)

const (
	mostSessions = 10       // in one cluster
	mostQueued   = 500      // cells of one session
	mostSource   = 1 << 20  // of one cell
	mostAtOnce   = 8 << 20  // outputs in one answer, apart from the first
	keepBytes    = 50 << 20 // of someone's results. The oldest go first.
	resultsStay  = "interval '7 days'"
	lost         = "interval '1 minute'" // without a sign from the server that holds a session
)

// Service runs notebooks.
type Service struct {
	DialSQL   func(context.Context, string) (net.Conn, error)
	DB        *pgxpool.Pool
	Auth      *auth.Service
	Compute   *compute.Service
	Libraries *libraries.Service // nil if installing packages isn't set up
	Secrets   *secrets.Service   // nil if code can't ask for them
	// Dial starts a Python in an environment. Nil means that running code isn't set up.
	Dial func(ctx context.Context, environment, packages string) (net.Conn, error)
	// Settings lets a session use the catalog as a person. Nil means that there is none.
	Settings func(ctx context.Context, person int64) (map[string]string, error)

	pace    pace           // zero means the usual one
	holding sync.WaitGroup // sessions
}

// Routes adds the operations.
func (s *Service) Routes(mux *http.ServeMux) {
	const base = "/datawell/1/notebooks/{id}/"
	mux.HandleFunc("GET "+base+"runs", s.Auth.Require(s.list))
	mux.HandleFunc("POST "+base+"runs", s.Auth.Require(s.run))
	mux.HandleFunc("GET "+base+"runs/{run}/outputs", s.Auth.Require(s.outputs))
	mux.HandleFunc("POST "+base+"interrupt", s.Auth.Require(s.interrupt))
	mux.HandleFunc("POST "+base+"restart", s.Auth.Require(s.restart))
}

func bad(format string, a ...any) error {
	return httpapi.Fail(http.StatusBadRequest, fmt.Sprintf(format, a...))
}

// notebook reads which one a request is about, and checks the right to it.
func notebook(r *http.Request, db access.Querier, u auth.User, level access.Level) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	}
	return id, access.Check(r.Context(), db, u.ID, "notebooks", strconv.FormatInt(id, 10), level)
}

// may says whether a person's code may run for this notebook and cluster now.
func may(ctx context.Context, db access.Querier, person, notebook int64, cluster string) error {
	if err := access.Check(ctx, db, person, "notebooks", strconv.FormatInt(notebook, 10), compatible.IamPermissionLevelCANRUN); err != nil {
		return err
	}
	return compute.MayRunCode(ctx, db, person, cluster)
}

// live finds the session of a person, and holds it until the transaction ends. Without
// one, id is empty.
func live(ctx context.Context, tx pgx.Tx, person, notebook int64, cluster string) (id, environment string, err error) {
	// Nobody else makes one meanwhile.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('notebooks in ' || $1::text, 0))", cluster); err != nil {
		return "", "", err
	}
	err = tx.QueryRow(ctx, "SELECT session_id::text, environment FROM notebook_sessions WHERE person = $1 AND notebook = $2 AND cluster_id = $3 AND ended_at IS NULL FOR UPDATE", person, notebook, cluster).Scan(&id, &environment)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return id, environment, err
}

// end ends a session and what it still had to do. The server that holds it sees that.
func end(ctx context.Context, tx pgx.Tx, id, reason string) error {
	over, err := tx.Exec(ctx, "UPDATE notebook_sessions SET ended_at = now(), reason = $2 WHERE session_id = $1 AND ended_at IS NULL", id, reason)
	if err != nil || over.RowsAffected() == 0 {
		return err
	}
	// On its own, so that it sees cells that came while the line above waited.
	_, err = tx.Exec(ctx, "UPDATE notebook_runs SET state = CASE WHEN state = 'RUNNING' THEN 'FAILED' ELSE 'DROPPED' END, finished_at = now() WHERE session_id = $1 AND finished_at IS NULL", id)
	return err
}

type request struct {
	Cluster string `json:"cluster_id"`
	Cells   []struct {
		Cell     string `json:"cell"`
		Language string `json:"language"`
		Text     string `json:"text"`
	} `json:"cells"`
}

func (in request) check() error {
	if len(in.Cells) == 0 || len(in.Cells) > mostQueued {
		return bad("Between 1 and %d cells can run at once.", mostQueued)
	}
	for _, c := range in.Cells {
		switch {
		case c.Cell == "" || len(c.Cell) > 100:
			return bad("Each cell needs an ID of up to 100 characters.")
		case len(c.Text) > mostSource:
			return bad("A cell can have 1 MiB of text.")
		}
		switch c.Language {
		case "PYTHON", "SQL", "SCALA", "R":
		default:
			return bad("The language must be PYTHON, SQL, SCALA or R.")
		}
	}
	return nil
}

// run puts cells in the queue of the person's session, and starts one if there is none.
func (s *Service) run(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[request](w, r)
	if err != nil {
		return err
	}
	if err := in.check(); err != nil {
		return err
	}
	ctx, fresh, runs := r.Context(), "", []int64{}
	var id int64
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if id, err = notebook(r, tx, u, compatible.IamPermissionLevelCANRUN); err != nil {
			return err
		}
		if s.Dial == nil {
			return bad("Running code isn't set up on this server.")
		}
		if err := may(ctx, tx, u.ID, id, in.Cluster); err != nil {
			return err
		}
		session, environment, err := live(ctx, tx, u.ID, id, in.Cluster)
		if err != nil {
			return err
		}
		now, err := compute.Environment(ctx, tx, in.Cluster)
		if err != nil {
			return err
		}
		if now == "" {
			return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "The cluster doesn't run. Start it first."}
		}
		if session != "" && environment != now { // the cluster started again meanwhile
			if err := end(ctx, tx, session, "stopped"); err != nil {
				return err
			}
			session = ""
		}
		if session == "" {
			if session, err = open(ctx, tx, u.ID, id, in.Cluster, now, nil); err != nil {
				return err
			}
			fresh = session
		}
		var queued int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM notebook_runs WHERE session_id = $1 AND finished_at IS NULL", session).Scan(&queued); err != nil {
			return err
		}
		if queued+len(in.Cells) > mostQueued {
			return &httpapi.Error{Status: http.StatusTooManyRequests, Code: "RESOURCE_EXHAUSTED", Message: "Too many cells wait already."}
		}
		for _, c := range in.Cells {
			var run int64
			if err := tx.QueryRow(ctx, "INSERT INTO notebook_runs (session_id, cell, language, source) VALUES ($1, $2, $3, $4) RETURNING run_id", session, c.Cell, c.Language, c.Text).Scan(&run); err != nil {
				return err
			}
			runs = append(runs, run)
		}
		return nil
	}); err != nil {
		return err
	}
	if fresh != "" {
		s.holding.Go(func() { s.hold(context.WithoutCancel(ctx), fresh) })
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"runs": runs})
	return nil
}

func open(ctx context.Context, tx pgx.Tx, person, notebook int64, cluster, environment string, packages []string) (id string, err error) {
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM notebook_sessions WHERE cluster_id = $1 AND ended_at IS NULL", cluster).Scan(&n); err != nil {
		return "", err
	}
	if n >= mostSessions {
		return "", &httpapi.Error{Status: http.StatusTooManyRequests, Code: "RESOURCE_EXHAUSTED", Message: fmt.Sprintf("%d notebooks run in this cluster already. Restart the cluster, or use another one.", mostSessions)}
	}
	if packages == nil {
		packages = []string{}
	}
	return id, tx.QueryRow(ctx, "INSERT INTO notebook_sessions (person, notebook, cluster_id, environment, packages) VALUES ($1, $2, $3, $4, $5) RETURNING session_id::text", person, notebook, cluster, environment, packages).Scan(&id)
}

type session struct {
	ID       string     `json:"session_id"`
	Cluster  string     `json:"cluster_id"`
	Created  time.Time  `json:"created_at"`
	Ended    *time.Time `json:"ended_at,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Packages []string   `json:"packages"`
	Stale    bool       `json:"needs_restart"`
}

type cellRun struct {
	ID          int64      `json:"run_id"`
	Session     string     `json:"session_id"`
	Cell        string     `json:"cell"`
	Language    string     `json:"language"`
	Source      string     `json:"text"`
	Number      *int       `json:"number,omitempty"`
	State       string     `json:"state"`
	Interrupted *time.Time `json:"interrupted_at,omitempty"`
	Started     *time.Time `json:"started_at,omitempty"`
	Finished    *time.Time `json:"finished_at,omitempty"`
	Cleared     bool       `json:"cleared"`
	Outputs     int        `json:"outputs"`
}

// list gives the person's own sessions and, for each cell, its latest run.
func (s *Service) list(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id, err := notebook(r, s.DB, u, compatible.IamPermissionLevelCANREAD)
	if err != nil {
		return err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT DISTINCT ON (cluster_id) session_id::text, cluster_id, created_at, ended_at, reason, packages, stale
		FROM notebook_sessions WHERE person = $1 AND notebook = $2 ORDER BY cluster_id, created_at DESC`, u.ID, id)
	if err != nil {
		return err
	}
	sessions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[session])
	if err != nil {
		return err
	}
	rows, err = s.DB.Query(r.Context(), `SELECT DISTINCT ON (cell) run_id, r.session_id::text, cell, language, source, number, state, interrupted_at, started_at, finished_at, cleared,
		(SELECT count(*) FROM notebook_outputs o WHERE o.run_id = r.run_id)::integer
		FROM notebook_runs r JOIN notebook_sessions s USING (session_id) WHERE person = $1 AND notebook = $2 ORDER BY cell, run_id DESC`, u.ID, id)
	if err != nil {
		return err
	}
	runs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[cellRun])
	if err != nil {
		return err
	}
	// Only for what the page offers. Running checks it again.
	var refused *httpapi.Error
	err = access.Check(r.Context(), s.DB, u.ID, "notebooks", strconv.FormatInt(id, 10), compatible.IamPermissionLevelCANRUN)
	if err != nil && !errors.As(err, &refused) {
		return err
	}
	out := map[string]any{"sessions": sessions, "runs": runs, "may_run": err == nil && s.Dial != nil}
	if err == nil { // running it runs the code of whoever changed it last
		var version int
		var by *string
		var at time.Time
		err := s.DB.QueryRow(r.Context(), "SELECT version, display_name, saved_at FROM workspace_versions LEFT JOIN users ON user_id = saved_by WHERE object_id = $1 ORDER BY version DESC LIMIT 1", id).Scan(&version, &by, &at)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			out["version"], out["saved_at"] = version, at
			if by != nil {
				out["saved_by"] = *by
			}
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// outputs gives what a run showed, from one on. Only whoever ran it sees it.
func (s *Service) outputs(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id, err := notebook(r, s.DB, u, compatible.IamPermissionLevelCANREAD)
	if err != nil {
		return err
	}
	run, err := strconv.ParseInt(r.PathValue("run"), 10, 64)
	from, wrong := 0, error(nil)
	if text := r.URL.Query().Get("from"); text != "" {
		from, wrong = strconv.Atoi(text)
	}
	if err != nil || wrong != nil || from < 0 {
		return bad("The run and from must be whole numbers.")
	}
	var state string
	// The state first: if it has ended, nothing comes after what is read below.
	err = s.DB.QueryRow(r.Context(), "SELECT state FROM notebook_runs JOIN notebook_sessions USING (session_id) WHERE run_id = $1 AND person = $2 AND notebook = $3", run, u.ID, id).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpapi.Fail(http.StatusNotFound, "There is no such run, or someone else ran it.")
	}
	if err != nil {
		return err
	}
	rows, err := s.DB.Query(r.Context(), `SELECT n, data FROM (SELECT n, data, sum(length(data::text)) OVER (ORDER BY n) AS total FROM notebook_outputs WHERE run_id = $1 AND n >= $2) x
		WHERE total <= $3 OR n = (SELECT min(n) FROM notebook_outputs WHERE run_id = $1 AND n >= $2) ORDER BY n`, run, from, mostAtOnce)
	if err != nil {
		return err
	}
	all, next := []json.RawMessage{}, from
	for rows.Next() {
		var n int
		var data json.RawMessage
		if err := rows.Scan(&n, &data); err != nil {
			return err
		}
		all, next = append(all, data), n+1 // some can be missing, if they couldn't be stored
	}
	if err := rows.Err(); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"state": state, "outputs": all, "next": next})
	return nil
}

type chosen struct {
	Cluster string `json:"cluster_id"`
}

// interrupt stops the cell that runs, and drops those that wait.
func (s *Service) interrupt(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[chosen](w, r)
	if err != nil {
		return err
	}
	id, err := notebook(r, s.DB, u, compatible.IamPermissionLevelCANREAD) // also after the right to run is gone
	if err != nil {
		return err
	}
	if _, err := s.DB.Exec(r.Context(), `UPDATE notebook_runs SET interrupted_at = coalesce(interrupted_at, now()),
		state = CASE WHEN state = 'QUEUED' THEN 'DROPPED' ELSE state END, finished_at = CASE WHEN state = 'QUEUED' THEN now() END
		WHERE finished_at IS NULL AND session_id IN (SELECT session_id FROM notebook_sessions WHERE person = $1 AND notebook = $2 AND cluster_id = $3 AND ended_at IS NULL)`, u.ID, id, in.Cluster); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// restart ends the person's Python. The next one has the same packages.
func (s *Service) restart(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[chosen](w, r)
	if err != nil {
		return err
	}
	ctx, fresh := r.Context(), ""
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		id, err := notebook(r, tx, u, compatible.IamPermissionLevelCANRUN)
		if err != nil {
			return err
		}
		if s.Dial == nil {
			return bad("Running code isn't set up on this server.")
		}
		if err := may(ctx, tx, u.ID, id, in.Cluster); err != nil {
			return err
		}
		old, _, err := live(ctx, tx, u.ID, id, in.Cluster)
		if err != nil || old == "" {
			return err
		}
		var packages []string
		if err := tx.QueryRow(ctx, "SELECT packages FROM notebook_sessions WHERE session_id = $1", old).Scan(&packages); err != nil {
			return err
		}
		if err := end(ctx, tx, old, "restarted"); err != nil || len(packages) == 0 {
			return err
		}
		now, err := compute.Environment(ctx, tx, in.Cluster)
		if err != nil || now == "" {
			return err
		}
		fresh, err = open(ctx, tx, u.ID, id, in.Cluster, now, packages)
		return err
	}); err != nil {
		return err
	}
	if fresh != "" {
		s.holding.Go(func() { s.hold(context.WithoutCancel(ctx), fresh) })
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Tidy ends sessions whose server stopped, and deletes results that are too old.
func (s *Service) Tidy(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, "SELECT session_id::text FROM notebook_sessions WHERE ended_at IS NULL AND seen_at < now() - "+lost)
	if err != nil {
		return err
	}
	gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range gone {
		if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			var still bool
			if err := tx.QueryRow(ctx, "SELECT ended_at IS NULL AND seen_at < now() - "+lost+" FROM notebook_sessions WHERE session_id = $1 FOR UPDATE", id).Scan(&still); err != nil || !still {
				if errors.Is(err, pgx.ErrNoRows) {
					err = nil
				}
				return err
			}
			return end(ctx, tx, id, "lost")
		}); err != nil {
			return err
		}
	}
	_, err = s.DB.Exec(ctx, "DELETE FROM notebook_sessions WHERE ended_at < now() - "+resultsStay)
	return err
}

// Run tidies up until ctx ends.
func (s *Service) Run(ctx context.Context) {
	for {
		if err := s.Tidy(ctx); err != nil && ctx.Err() == nil {
			slog.Error("tidying up notebooks", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

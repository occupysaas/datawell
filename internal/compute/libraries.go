package compute

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/packages"
)

const (
	mostLibraries = 200 // of one cluster
	// How long one try may take, and when the next begins if the program that fetches
	// packages doesn't answer.
	fetching   = 20 * time.Minute
	fetchAgain = "interval '30 seconds'"
	// How long a server that stopped answering keeps others from trying.
	holds = "interval '3 minutes'"
)

func (s *Service) libraryRoutes(mux *http.ServeMux) {
	const base = "/api/2.0/libraries/"
	mux.HandleFunc("GET "+base+"all-cluster-statuses", s.Auth.Require(s.allLibraries))
	mux.HandleFunc("GET "+base+"cluster-status", s.Auth.Require(s.clusterLibraries))
	mux.HandleFunc("POST "+base+"install", s.Auth.Require(s.install))
	mux.HandleFunc("POST "+base+"uninstall", s.Auth.Require(s.uninstall))
}

type library struct {
	Cluster, Asked, Status, Message string
	Removed, Now                    bool // Now: it is about the environment that runs
}

const selectLibraries = `SELECT l.cluster_id, l.asked, l.status, l.message, l.removed, l.run = c.run AND c.wanted AND c.waiting_since IS NULL
	FROM cluster_libraries l JOIN clusters c USING (cluster_id)
	WHERE NOT (l.removed AND NOT (l.run = c.run AND c.wanted AND c.waiting_since IS NULL)) AND `

func (l library) answer() compatible.ComputeLibraryFullStatus {
	status := compatible.ComputeLibraryInstallStatus(l.Status)
	switch {
	case !l.Now: // it comes with the next start
		status, l.Message = compatible.ComputeLibraryInstallStatusPENDING, ""
	case l.Removed:
		status = compatible.ComputeLibraryInstallStatusUNINSTALLONRESTART
	}
	out := compatible.ComputeLibraryFullStatus{
		Library: &compatible.ComputeLibrary{Pypi: &compatible.ComputePythonPyPiLibrary{Package: l.Asked}},
		Status:  &status, IsLibraryForAllClusters: new(false),
	}
	if l.Message != "" {
		out.Messages = &[]string{l.Message}
	}
	return out
}

func (s *Service) clusterLibraries(w http.ResponseWriter, r *http.Request, u auth.User) error {
	c, err := one(r.Context(), s.DB, u.ID, r.URL.Query().Get("cluster_id"), attach)
	if err != nil {
		return err
	}
	rows, err := s.DB.Query(r.Context(), selectLibraries+"l.cluster_id = $1 ORDER BY l.name", c.ID)
	if err != nil {
		return err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[library])
	if err != nil {
		return err
	}
	all := make([]compatible.ComputeLibraryFullStatus, len(found))
	for i, l := range found {
		all[i] = l.answer()
	}
	httpapi.JSON(w, http.StatusOK, compatible.ComputeClusterLibraryStatuses{ClusterId: &c.ID, LibraryStatuses: &all})
	return nil
}

func (s *Service) allLibraries(w http.ResponseWriter, r *http.Request, u auth.User) error {
	rows, err := s.DB.Query(r.Context(), selectLibraries+"access_rank($1, $2, l.cluster_id) > 0 ORDER BY l.cluster_id, l.name", u.ID, clusters)
	if err != nil {
		return err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[library])
	if err != nil {
		return err
	}
	all := []compatible.ComputeClusterLibraryStatuses{}
	for part := range slices.Values(found) {
		if len(all) == 0 || *all[len(all)-1].ClusterId != part.Cluster {
			all = append(all, compatible.ComputeClusterLibraryStatuses{ClusterId: &part.Cluster, LibraryStatuses: &[]compatible.ComputeLibraryFullStatus{}})
		}
		last := all[len(all)-1].LibraryStatuses
		*last = append(*last, part.answer())
	}
	httpapi.JSON(w, http.StatusOK, compatible.ComputeListAllClusterLibraryStatusesResponse{Statuses: &all})
	return nil
}

type libraryRequest struct {
	ID        string                      `json:"cluster_id"`
	Libraries []compatible.ComputeLibrary `json:"libraries"`
}

// asked reads the names. The kinds that DataWell doesn't have are refused by name.
func (in libraryRequest) asked() (names, repos []string, err error) {
	if len(in.Libraries) == 0 || len(in.Libraries) > mostLibraries {
		return nil, nil, bad("Name 1 to %d libraries.", mostLibraries)
	}
	for _, l := range in.Libraries {
		for kind, set := range map[string]bool{"jar": l.Jar != nil, "egg": l.Egg != nil, "whl": l.Whl != nil, "maven": l.Maven != nil, "cran": l.Cran != nil, "requirements": l.Requirements != nil} {
			if set {
				return nil, nil, bad("DataWell can't install a library of the kind %s. It can install pypi ones.", kind)
			}
		}
		if l.Pypi == nil {
			return nil, nil, bad("Each library needs pypi with a package.")
		}
		names = append(names, l.Pypi.Package)
		if l.Pypi.Repo != nil && *l.Pypi.Repo != "" {
			repos = append(repos, *l.Pypi.Repo)
		}
	}
	return names, repos, nil
}

// chooses is change for someone who chooses what code runs in a cluster. That is
// only the person whose code runs there, or an administrator: anyone else could run
// code with that person's rights.
func chooses(ctx context.Context, db *pgxpool.Conn, u auth.User, id string, do func(tx pgx.Tx, c cluster) error) error {
	return change(ctx, db, u, id, manage, func(tx pgx.Tx, c cluster) error {
		var administrator bool // as it is now
		if err := tx.QueryRow(ctx, "SELECT administrator FROM users WHERE user_id = $1", u.ID).Scan(&administrator); err != nil {
			return err
		}
		if c.Person != u.ID && !administrator {
			return httpapi.Fail(http.StatusForbidden, "Only the person who uses this cluster, or an administrator, can choose its libraries.")
		}
		return do(tx, c)
	})
}

func (s *Service) install(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[libraryRequest](w, r)
	if err != nil {
		return err
	}
	if err := s.alone(r.Context(), in.ID, func(ctx context.Context, db *pgxpool.Conn) error {
		return chooses(ctx, db, u, in.ID, func(tx pgx.Tx, c cluster) error {
			if s.Libraries == nil {
				return bad("Installing libraries isn't set up on this server.")
			}
			names, repos, err := in.asked()
			if err != nil {
				return err
			}
			var source string
			if err := tx.QueryRow(ctx, "SELECT url FROM library_settings").Scan(&source); err != nil {
				return err
			}
			for _, repo := range repos {
				if source == "" || strings.TrimSuffix(repo, "/") != strings.TrimSuffix(source, "/") {
					return bad("Libraries can't have a repo of their own. An administrator sets where they come from.")
				}
			}
			wants, err := libraries.Read(ctx, tx, names)
			if said := (libraries.Refused{}); errors.As(err, &said) {
				return bad("%s", said.Message)
			}
			if err != nil {
				return err
			}
			if err := forgetRemoved(ctx, tx, c); err != nil {
				return err
			}
			for i, want := range wants {
				if i > 0 && slices.ContainsFunc(wants[:i], func(o packages.Want) bool { return o.Name == want.Name }) {
					return bad("The library %s is there twice, with different versions.", want.Name)
				}
				// Asking again for one that is there changes nothing, and tries one that failed again.
				if _, err := tx.Exec(ctx, `INSERT INTO cluster_libraries AS l (cluster_id, name, asked, run) VALUES ($1, $2, $3, $4)
					ON CONFLICT (cluster_id, name) DO UPDATE SET asked = excluded.asked, removed = false, refused = false, message = CASE WHEN l.asked = excluded.asked AND l.status = 'INSTALLED' THEN l.message ELSE '' END,
						status = CASE WHEN l.asked = excluded.asked AND l.status = 'INSTALLED' THEN l.status ELSE 'PENDING' END`,
					c.ID, want.Name, want.Line, c.Run); err != nil {
					return err
				}
			}
			var count int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM cluster_libraries WHERE cluster_id = $1", c.ID).Scan(&count); err != nil {
				return err
			}
			if count > mostLibraries {
				return bad("A cluster can have %d libraries.", mostLibraries)
			}
			return again(ctx, tx, c)
		})
	}); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) uninstall(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[libraryRequest](w, r)
	if err != nil {
		return err
	}
	if err := s.alone(r.Context(), in.ID, func(ctx context.Context, db *pgxpool.Conn) error {
		return chooses(ctx, db, u, in.ID, func(tx pgx.Tx, c cluster) error {
			asked, _, err := in.asked()
			if err != nil {
				return err
			}
			wants, err := packages.Read(asked)
			if err != nil {
				return bad("%s.", err)
			}
			names := make([]string, len(wants))
			for i, want := range wants {
				names[i] = want.Name
			}
			// Code that runs may have loaded it, so it stays until the cluster starts again.
			// That is what worked, also if a newer version was asked for since.
			kept, err := tx.Exec(ctx, "UPDATE cluster_libraries SET removed = true, asked = worked, status = 'INSTALLED', message = '' WHERE cluster_id = $1 AND name = ANY ($2) AND run = $3 AND $4 AND present",
				c.ID, names, c.Run, c.Wanted && !c.Waits)
			if err != nil {
				return err
			}
			gone, err := tx.Exec(ctx, "DELETE FROM cluster_libraries WHERE cluster_id = $1 AND name = ANY ($2) AND NOT removed", c.ID, names)
			if err != nil {
				return err
			}
			if err := forgetRemoved(ctx, tx, c); err != nil || gone.RowsAffected()+kept.RowsAffected() == 0 {
				return err
			}
			return again(ctx, tx, c)
		})
	}); err != nil {
		return err
	}
	return done(w)
}

// forgetRemoved deletes what waited for the end of an environment that has ended.
func forgetRemoved(ctx context.Context, tx pgx.Tx, c cluster) error {
	_, err := tx.Exec(ctx, "DELETE FROM cluster_libraries WHERE cluster_id = $1 AND removed AND NOT (run = $2 AND $3)", c.ID, c.Run, c.Wanted && !c.Waits)
	return err
}

// again ends a try that is under way, and asks for another. A cluster that doesn't
// run gets one when it starts.
func again(ctx context.Context, tx pgx.Tx, c cluster) error {
	_, err := tx.Exec(ctx, "UPDATE clusters SET library_turn = library_turn + 1, library_next = CASE WHEN wanted AND waiting_since IS NULL THEN now() END WHERE cluster_id = $1", c.ID)
	return err
}

// RunLibraries gives clusters their libraries until the context ends.
func (s *Service) RunLibraries(ctx context.Context) {
	if s.Runner == nil || s.Libraries == nil {
		return
	}
	for {
		more, err := s.FillOne(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("giving a cluster its libraries", "error", err)
		}
		wait := 2 * time.Second
		if more && err == nil {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// try is one attempt to give a cluster what it lacks. It counts only until something
// changes, or another server takes over: then library_turn has grown.
type try struct {
	id   string
	run  int
	turn int64
}

var errOver = errors.New("something changed, so another try follows")

// FillOne gives one cluster what it lacks, and says whether there was one.
func (s *Service) FillOne(ctx context.Context) (found bool, err error) {
	ctx, over := context.WithTimeout(ctx, fetching)
	defer over()
	var t try
	var before string
	err = s.DB.QueryRow(ctx, `UPDATE clusters SET library_turn = library_turn + 1, library_next = now() + `+holds+` WHERE cluster_id = (
			SELECT cluster_id FROM clusters WHERE library_next <= now() AND wanted AND waiting_since IS NULL
			ORDER BY library_next LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING cluster_id, run, library_turn, coalesce(library_list::text, '')`).Scan(&t.id, &t.run, &t.turn, &before)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	in, cancel := context.WithCancel(ctx)
	kept := make(chan struct{})
	go func() {
		defer close(kept)
		s.keep(in, cancel, t)
	}()
	err = s.fill(in, t, before)
	cancel()
	<-kept
	if err == nil || errors.Is(err, errOver) {
		return true, nil
	}
	// Also when the time was up.
	ctx, done := afterwards(ctx)
	defer done()
	return true, s.noteFailure(ctx, t, err)
}

// keep says that this server is still at it, and ends the work if it counts no more.
func (s *Service) keep(ctx context.Context, cancel func(), t try) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
		done, err := s.DB.Exec(ctx, "UPDATE clusters SET library_next = now() + "+holds+" WHERE cluster_id = $1 AND library_turn = $2", t.id, t.turn)
		if err == nil && done.RowsAffected() == 0 {
			cancel()
			return
		}
	}
}

// during changes what is known about the cluster if the try still counts.
func (s *Service) during(ctx context.Context, t try, do func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var same bool
		err := tx.QueryRow(ctx, "SELECT library_turn = $2 AND run = $3 AND wanted FROM clusters WHERE cluster_id = $1 FOR UPDATE", t.id, t.turn, t.run).Scan(&same)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !same {
			return errOver
		}
		if err != nil {
			return err
		}
		return do(tx)
	})
}

func (s *Service) fill(ctx context.Context, t try, before string) error {
	var asked []string
	if err := s.during(ctx, t, func(tx pgx.Tx) (err error) {
		asked, err = begin(ctx, tx, t)
		return err
	}); err != nil || len(asked) == 0 {
		return err
	}
	list, err := s.Libraries.Prepare(ctx, asked, before)
	if err != nil {
		return err
	}
	if err := s.during(ctx, t, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'INSTALLING' WHERE cluster_id = $1 AND status = 'RESOLVING'", t.id)
		return err
	}); err != nil {
		return err
	}
	folder, err := s.Libraries.Give(ctx, list, environment(t.id, t.run))
	if err != nil {
		return err
	}
	return s.during(ctx, t, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE clusters SET library_list = $2, library_folder = $3, library_run = run, library_next = NULL WHERE cluster_id = $1", t.id, list.ID, folder); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'INSTALLED', message = '', worked = asked WHERE cluster_id = $1 AND NOT refused AND (status = 'INSTALLING' OR status = 'FAILED' AND asked = worked)", t.id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE cluster_libraries SET present = worked <> '' AND NOT refused WHERE cluster_id = $1", t.id)
		return err
	})
}

// begin says what the environment should have. A new one forgets what was removed.
//
// What failed is left out, or the version that worked before stands in for it. In a
// new environment it is tried again only if nothing worked without it: otherwise it
// was the reason, and would take the others down too.
func begin(ctx context.Context, tx pgx.Tx, t try) (asked []string, err error) {
	if _, err := tx.Exec(ctx, "DELETE FROM cluster_libraries WHERE cluster_id = $1 AND run <> $2 AND removed", t.id, t.run); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE cluster_libraries l SET run = $2, present = false, refused = false, status = CASE WHEN blamed THEN 'FAILED' ELSE 'PENDING' END, message = CASE WHEN blamed THEN message ELSE '' END
		FROM (SELECT name AS n, status = 'FAILED' AND asked <> worked AND bool_or(worked <> '') OVER () AS blamed FROM cluster_libraries WHERE cluster_id = $1) b
		WHERE cluster_id = $1 AND run <> $2 AND name = n`, t.id, t.run); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'RESOLVING', message = '' WHERE cluster_id = $1 AND status IN ('PENDING', 'INSTALLING')", t.id); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT CASE WHEN status = 'FAILED' THEN worked ELSE asked END FROM cluster_libraries
		WHERE cluster_id = $1 AND NOT refused AND (status <> 'FAILED' OR worked <> '') ORDER BY name`, t.id)
	if err != nil {
		return nil, err
	}
	if asked, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || len(asked) > 0 {
		return asked, err
	}
	_, err = tx.Exec(ctx, "UPDATE clusters SET library_next = NULL, library_folder = '', library_run = run WHERE cluster_id = $1", t.id)
	return nil, err
}

// noteFailure tells people why, and decides whether there is another try. Its error
// is for the log.
func (s *Service) noteFailure(ctx context.Context, t try, why error) error {
	var said libraries.Refused
	if !errors.As(why, &said) {
		message := "The program that fetches libraries doesn't answer. DataWell tries again."
		if errors.Is(why, packages.ErrFull) {
			message = "There is no room for more libraries on this server now. DataWell tries again."
		}
		err := s.during(ctx, t, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE clusters SET library_next = now() + "+fetchAgain+" WHERE cluster_id = $1", t.id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'PENDING', message = $2 WHERE cluster_id = $1 AND status IN ('RESOLVING', 'INSTALLING')", t.id, message)
			return err
		})
		if errors.Is(err, errOver) {
			err = nil
		}
		return errors.Join(why, err)
	}
	err := s.during(ctx, t, func(tx pgx.Tx) error {
		// Those that the rules forbid fail alone, and the others are tried without them.
		// If another version worked before, that one gets a try first. What an environment
		// has already stays until it ends.
		forbidden, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'FAILED', refused = status = 'FAILED' OR worked IN ('', asked), message = $3 WHERE cluster_id = $1 AND name = ANY ($2) AND NOT refused AND NOT present", t.id, said.Names, said.Message)
		if err != nil {
			return err
		}
		if forbidden.RowsAffected() > 0 {
			if _, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'PENDING' WHERE cluster_id = $1 AND status IN ('RESOLVING', 'INSTALLING')", t.id); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE clusters SET library_next = now() WHERE cluster_id = $1", t.id)
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE cluster_libraries SET status = 'FAILED', message = $2 WHERE cluster_id = $1 AND status IN ('RESOLVING', 'INSTALLING')`, t.id, said.Message)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 { // it was about what worked before
			if _, err := tx.Exec(ctx, "UPDATE cluster_libraries SET message = $2 WHERE cluster_id = $1 AND status = 'FAILED' AND worked <> '' AND NOT refused", t.id, said.Message); err != nil {
				return err
			}
		}
		// What the environment has already stays. One that has nothing yet gets what
		// worked before. If this was that, only a change helps, such as removing the one
		// that the message names. Then the others come back.
		_, err = tx.Exec(ctx, "UPDATE clusters SET library_next = CASE WHEN library_run <> run AND $2 THEN now() END WHERE cluster_id = $1", t.id, tag.RowsAffected() > 0)
		return err
	})
	if errors.Is(err, errOver) {
		return nil
	}
	return err
}

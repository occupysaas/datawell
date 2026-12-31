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
	FROM cluster_libraries l JOIN clusters c USING (cluster_id) WHERE `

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
			if said := libraries.Refused(""); errors.As(err, &said) {
				return bad("%s", said)
			}
			if err != nil {
				return err
			}
			for i, want := range wants {
				if i > 0 && slices.ContainsFunc(wants[:i], func(o packages.Want) bool { return o.Name == want.Name }) {
					return bad("The library %s is there twice, with different versions.", want.Name)
				}
				// Asking again for one that is there changes nothing, and tries one that failed again.
				if _, err := tx.Exec(ctx, `INSERT INTO cluster_libraries AS l (cluster_id, name, asked, run) VALUES ($1, $2, $3, $4)
					ON CONFLICT (cluster_id, name) DO UPDATE SET asked = excluded.asked, removed = false, message = '',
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
			_, err = tx.Exec(ctx, "UPDATE clusters SET library_next = now() WHERE cluster_id = $1", c.ID)
			return err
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
			if _, err := tx.Exec(ctx, "UPDATE cluster_libraries SET removed = true WHERE cluster_id = $1 AND name = ANY ($2) AND run = $3 AND $4 AND status = 'INSTALLED'",
				c.ID, names, c.Run, c.Wanted && !c.Waits); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "DELETE FROM cluster_libraries WHERE cluster_id = $1 AND name = ANY ($2) AND NOT removed", c.ID, names)
			return err
		})
	}); err != nil {
		return err
	}
	return done(w)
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

// FillOne gives one cluster what it lacks, and says whether there was one. Two
// servers may do it for the same one, which does no harm: the result is the same.
func (s *Service) FillOne(ctx context.Context) (found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, fetching)
	defer cancel()
	var id, before string
	var run int
	err = s.DB.QueryRow(ctx, `UPDATE clusters SET library_next = now() + interval '5 minutes' WHERE cluster_id = (
			SELECT cluster_id FROM clusters c WHERE wanted AND waiting_since IS NULL AND library_next <= now() AND EXISTS (
				SELECT FROM cluster_libraries l WHERE l.cluster_id = c.cluster_id AND (l.run <> c.run OR l.status IN ('PENDING', 'RESOLVING', 'INSTALLING')))
			ORDER BY library_next LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING cluster_id, run, coalesce(library_list::text, '')`).Scan(&id, &run, &before)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	asked, err := s.beginLibraries(ctx, id, run)
	if err != nil || len(asked) == 0 {
		return true, err
	}
	list, err := s.Libraries.Prepare(ctx, asked, before)
	folder := ""
	if err == nil {
		if _, err := s.DB.Exec(ctx, "UPDATE cluster_libraries SET status = 'INSTALLING' WHERE cluster_id = $1 AND run = $2 AND status = 'RESOLVING'", id, run); err != nil {
			return true, err
		}
		folder, err = s.Libraries.Give(ctx, list, environment(id, run))
	}
	// Also when the time was up.
	ctx, done := afterwards(ctx)
	defer done()
	said := libraries.Refused("")
	switch {
	case err == nil:
		return true, s.endLibraries(ctx, id, run, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE clusters SET library_list = $2, library_folder = $3, library_run = run, library_next = now() WHERE cluster_id = $1", id, list.ID, folder); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'INSTALLED', message = '' WHERE cluster_id = $1 AND run = $2 AND status <> 'FAILED' AND asked = ANY ($3)", id, run, asked)
			return err
		})
	case errors.As(err, &said):
		return true, s.endLibraries(ctx, id, run, func(tx pgx.Tx) error {
			// What the environment has already stays.
			_, err := tx.Exec(ctx, `UPDATE cluster_libraries SET status = 'FAILED', message = $4 WHERE cluster_id = $1 AND run = $2
				AND status IN ('RESOLVING', 'INSTALLING') AND asked = ANY ($3)`, id, run, asked, string(said))
			return err
		})
	}
	message := "The program that fetches libraries doesn't answer. DataWell tries again."
	if errors.Is(err, packages.ErrFull) {
		message = "There is no room for more libraries on this server now. DataWell tries again."
	}
	return true, errors.Join(err, s.endLibraries(ctx, id, run, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE clusters SET library_next = now() + "+fetchAgain+" WHERE cluster_id = $1", id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'PENDING', message = $4 WHERE cluster_id = $1 AND run = $2 AND status IN ('RESOLVING', 'INSTALLING') AND asked = ANY ($3)", id, run, asked, message)
		return err
	}))
}

// beginLibraries says what an environment should have. For a new one, it forgets
// what was removed. What failed is tried again, unless others worked without it: then
// it was the reason, and would take them down too.
func (s *Service) beginLibraries(ctx context.Context, id string, run int) (asked []string, err error) {
	err = s.endLibraries(ctx, id, run, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM cluster_libraries WHERE cluster_id = $1 AND run <> $2 AND removed", id, run); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE cluster_libraries l SET run = $2, status = CASE WHEN blamed THEN 'FAILED' ELSE 'PENDING' END, message = CASE WHEN blamed THEN message ELSE '' END
			FROM (SELECT name AS n, status = 'FAILED' AND bool_or(status = 'INSTALLED') OVER () AS blamed FROM cluster_libraries WHERE cluster_id = $1) b
			WHERE cluster_id = $1 AND run <> $2 AND name = n`, id, run); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE cluster_libraries SET status = 'RESOLVING' WHERE cluster_id = $1 AND status IN ('PENDING', 'INSTALLING')", id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT asked FROM cluster_libraries WHERE cluster_id = $1 AND status <> 'FAILED' ORDER BY asked", id)
		if err != nil {
			return err
		}
		asked, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return asked, err
}

// endLibraries changes what is known about an environment, unless the cluster has
// another one or none by now.
func (s *Service) endLibraries(ctx context.Context, id string, run int, do func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var same bool
		err := tx.QueryRow(ctx, "SELECT run = $2 AND wanted FROM clusters WHERE cluster_id = $1 FOR UPDATE", id, run).Scan(&same)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !same {
			return nil
		}
		if err != nil {
			return err
		}
		return do(tx)
	})
}

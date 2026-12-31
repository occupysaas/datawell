// Package sql answers the operations for SQL warehouses, statements and saved queries. Each
// statement runs in an environment that only the person who asked has, and with their
// rights in the catalog.
package sql

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Service answers the operations.
type Service struct {
	DB      *pgxpool.Pool
	Auth    *auth.Service
	Compute *compute.Service
	// Dial connects to Spark in an environment.
	Dial func(ctx context.Context, environment string) (net.Conn, error)
	// Settings lets a session use the catalog as a person. Nil means that there is none.
	Settings func(ctx context.Context, person int64) (map[string]string, error)
}

// Routes adds the operations.
func (s *Service) Routes(mux *http.ServeMux) {
	const base = "/api/2.0/sql/"
	mux.HandleFunc("GET "+base+"warehouses", s.Auth.Require(s.listWarehouses))
	mux.HandleFunc("POST "+base+"warehouses", s.Auth.Require(s.createWarehouse))
	mux.HandleFunc("GET "+base+"warehouses/{id}", s.Auth.Require(s.getWarehouse))
	mux.HandleFunc("DELETE "+base+"warehouses/{id}", s.Auth.Require(s.deleteWarehouse))
	mux.HandleFunc("POST "+base+"warehouses/{id}/edit", s.Auth.Require(s.editWarehouse))
	mux.HandleFunc("POST "+base+"warehouses/{id}/start", s.Auth.Require(s.startWarehouse))
	mux.HandleFunc("POST "+base+"warehouses/{id}/stop", s.Auth.Require(s.stopWarehouse))
	mux.HandleFunc("POST "+base+"statements", s.Auth.Require(s.execute))
	mux.HandleFunc("GET "+base+"statements/{id}", s.Auth.Require(s.get))
	mux.HandleFunc("POST "+base+"statements/{id}/cancel", s.Auth.Require(s.cancel))
	mux.HandleFunc("GET "+base+"statements/{id}/result/chunks/{chunk}", s.Auth.Require(s.chunk))
	s.queryRoutes(mux)
}

func bad(format string, a ...any) error {
	return httpapi.Fail(http.StatusBadRequest, fmt.Sprintf(format, a...))
}

func done(w http.ResponseWriter) error {
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

const (
	// How long the rows of a result can be fetched, and how long a statement is kept.
	resultsStay    = "interval '1 hour'"
	statementsStay = "interval '30 days'"
	// A statement that no server has seen for so long isn't running any more.
	lost = "interval '1 minute'"
	// Ending the work in Spark takes less than this after the last time it was seen.
	ending = "interval '2 minutes'"
)

// Tidy ends statements whose server stopped, and deletes what is too old.
func (s *Service) Tidy(ctx context.Context) error {
	for _, change := range []string{
		`UPDATE statements SET state = 'FAILED', finished_at = now(), error_code = 'ABORTED',
			error = 'DataWell was restarted while this ran. It may have changed something already, so look before you run it again.'
			WHERE finished_at IS NULL AND seen_at < now() - ` + lost,
		"DELETE FROM statement_chunks c USING statements s WHERE s.statement_id = c.statement_id AND s.finished_at < now() - " + resultsStay,
		"DELETE FROM statements WHERE NOT loose AND finished_at < now() - " + statementsStay,
		// First the object, as every other change does. A query that is just being taken back can wait.
		`WITH old AS (SELECT id FROM objects JOIN queries ON query_id = id WHERE kind = 'queries' AND trashed_at < now() - ` + trashFor + ` FOR UPDATE OF objects SKIP LOCKED),
			gone AS (DELETE FROM queries USING old WHERE query_id = old.id AND trashed_at < now() - ` + trashFor + ` RETURNING query_id)
			DELETE FROM objects USING gone WHERE kind = 'queries' AND id = query_id`,
	} {
		if _, err := s.DB.Exec(ctx, change); err != nil {
			return err
		}
	}
	if s.Compute == nil {
		return nil
	}
	// If the server of a statement stopped before it had ended the work in Spark, or couldn't,
	// nobody can any more. So the environment stops, as soon as that person runs nothing else
	// in it. This also goes for a statement that was cancelled.
	rows, err := s.DB.Query(ctx, "SELECT DISTINCT environment FROM statements WHERE loose AND finished_at IS NOT NULL AND seen_at < now() - "+ending)
	if err != nil {
		return err
	}
	loose, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range loose {
		gone, err := s.Compute.Retire(ctx, name, func(ctx context.Context, tx pgx.Tx) (busy bool, err error) {
			err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM statements WHERE environment = $1 AND finished_at IS NULL)", name).Scan(&busy)
			return busy, err
		})
		if err != nil {
			return err
		}
		if !gone {
			continue
		}
		if _, err := s.DB.Exec(ctx, "UPDATE statements SET loose = false WHERE environment = $1 AND loose", name); err != nil {
			return err
		}
	}
	return nil
}

// Run tidies up until ctx ends.
func (s *Service) Run(ctx context.Context) {
	for {
		if err := s.Tidy(ctx); err != nil && ctx.Err() == nil {
			slog.Error("tidying up SQL statements", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

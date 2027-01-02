package workspace

import (
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

const mostFound = 20

// find looks for what the person may run in a job, by part of its name.
func (s *Service) find(w http.ResponseWriter, r *http.Request, u auth.User) error {
	kind, ending := "files", ""
	switch r.URL.Query().Get("kind") {
	case "notebook":
		kind = "notebooks"
	case "python":
		ending = ".py"
	case "sql":
		ending = ".sql"
	default:
		return bad("kind can be notebook, python or sql.")
	}
	ctx, out := r.Context(), api.WorkspaceFound{Paths: []string{}}
	if err := readTx(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT o.object_id FROM workspace_objects o
 JOIN workspace_versions v ON v.object_id=o.object_id AND v.version=o.current_version
 WHERE o.kind=$2 AND position(lower($3) in lower(o.name))>0 AND right(o.name,length($4))=$4
 AND ($2='files' OR v.language IN ('PYTHON','SQL'))
 AND access_rank($1,o.kind,o.object_id::text)>=(SELECT rank FROM object_levels WHERE kind=$2 AND level='CAN_RUN')
 ORDER BY o.modified_at DESC,o.object_id LIMIT $5`, u.ID, kind, r.URL.Query().Get("name"), ending, mostFound+1)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		if out.More = len(ids) > mostFound; out.More {
			ids = ids[:mostFound]
		}
		for _, id := range ids {
			path, err := buildPath(ctx, tx, id)
			if err != nil {
				return err
			}
			out.Paths = append(out.Paths, path)
		}
		return nil
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

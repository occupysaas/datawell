package jobs

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/libraries"
	"github.com/occupysaas/datawell/internal/workspace"
)

// what a task runs: a notebook, file or saved query as it is now.
type what struct {
	Kind, ID string
	Version  int
}

// confirm checks that the account may do everything that the tasks need, and writes down
// the versions that they have now. Whoever calls it has the say over what the job does.
// must is false if the tasks are the same as before. Then what is missing by now doesn't keep
// anyone from changing the rest of the job, but it isn't confirmed any more.
func confirm(ctx context.Context, tx pgx.Tx, job, account int64, s settings, must bool) error {
	keys := []string{}
	for _, t := range s.Tasks {
		found, err := t.find(ctx, tx, account)
		if err == nil && must {
			err = t.allowed(ctx, tx, account)
		}
		var known *httpapi.Error
		switch {
		case errors.As(err, &known) && !must:
			continue
		case errors.As(err, &known):
			return &httpapi.Error{Status: http.StatusBadRequest, Message: "Task " + t.Key + ": " + known.Message}
		case err != nil:
			return err
		}
		keys = append(keys, t.Key)
		if _, err := tx.Exec(ctx, `INSERT INTO job_sources (job_id, task_key, kind, object_id, version, content_hash)
			VALUES ($1, $2, $3, $4, $5, (SELECT content_hash FROM workspace_versions
				WHERE object_id = (CASE WHEN $3::text IN ('notebooks','files') THEN $4::text END)::bigint AND version = $5))
			ON CONFLICT (job_id, task_key) DO UPDATE SET kind = excluded.kind, object_id = excluded.object_id, version = excluded.version, content_hash = excluded.content_hash`,
			job, t.Key, found.Kind, found.ID, found.Version); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, "DELETE FROM job_sources WHERE job_id = $1 AND task_key <> ALL($2)", job, keys)
	return err
}

// find finds what a task runs, if the account may run it.
func (t task) find(ctx context.Context, tx pgx.Tx, account int64) (what, error) {
	if t.SQL != nil && t.SQL.Query != nil {
		found := what{Kind: "queries", ID: t.SQL.Query.ID}
		err := access.Check(ctx, tx, account, found.Kind, found.ID, compatible.IamPermissionLevelCANRUN)
		if err == nil {
			err = tx.QueryRow(ctx, "SELECT version FROM queries WHERE query_id = $1 AND trashed_at IS NULL", found.ID).Scan(&found.Version)
		}
		if known := (*httpapi.Error)(nil); errors.As(err, &known) || errors.Is(err, pgx.ErrNoRows) {
			err = bad("There is no query with this query_id, or the job's account may not run it.")
		}
		return found, err
	}
	path, wanted, ending := "", "files", ".py"
	switch {
	case t.Notebook != nil:
		path, wanted = t.Notebook.Path, "notebooks"
	case t.Python != nil:
		path = t.Python.File
	default:
		path, ending = t.SQL.File.Path, ".sql"
	}
	src, err := workspace.Source(ctx, tx, account, path)
	if known := (*httpapi.Error)(nil); errors.As(err, &known) && known.Status != http.StatusBadRequest {
		return what{}, bad("There is nothing at %s, or the job's account may not run it.", path)
	}
	if err != nil {
		return what{}, err
	}
	switch {
	case src.Kind != wanted && wanted == "notebooks":
		return what{}, bad("%s isn't a notebook.", path)
	case src.Kind != wanted || wanted == "files" && !strings.HasSuffix(path, ending):
		return what{}, bad("%s isn't a file that ends with %s.", path, ending)
	case wanted == "notebooks" && src.Language != "PYTHON" && src.Language != "SQL":
		return what{}, bad("DataWell runs only Python and SQL, and %s is in another language.", path)
	}
	return what{src.Kind, strconv.FormatInt(src.ID, 10), src.Version}, nil
}

// allowed checks where a task runs, and its packages.
func (t task) allowed(ctx context.Context, tx pgx.Tx, account int64) error {
	known := (*httpapi.Error)(nil)
	if t.SQL != nil {
		err := compute.MayQuery(ctx, tx, account, t.SQL.Warehouse)
		if errors.As(err, &known) {
			err = bad("There is no warehouse with this warehouse_id, or the job's account may not use it.")
		}
		return err
	}
	if err := compute.MayCreate(ctx, tx, account); errors.As(err, &known) {
		return bad("The job's account may not run code, because it may not create clusters. An administrator can allow it.")
	} else if err != nil {
		return err
	}
	if t.ExistingCluster != "" {
		if err := compute.MayRunCode(ctx, tx, account, t.ExistingCluster); errors.As(err, &known) {
			return bad("The cluster with this existing_cluster_id doesn't exist or doesn't belong to the job's account.")
		} else if err != nil {
			return err
		}
	}
	if len(t.Libraries) == 0 {
		return nil
	}
	asked := make([]string, len(t.Libraries))
	for i, l := range t.Libraries {
		asked[i] = l.PyPI.Package
	}
	_, err := libraries.Read(ctx, tx, asked)
	if refused := (libraries.Refused{}); errors.As(err, &refused) {
		return bad("%s", refused.Message)
	}
	return err
}

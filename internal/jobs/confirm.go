package jobs

import (
	"context"
	"errors"
	"net/http"
	"slices"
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
// before are the tasks until now, if only what is new to the job may be confirmed by the way.
// nil confirms everything.
func confirm(ctx context.Context, tx pgx.Tx, job, account int64, s settings, must bool, before []task) error {
	keys := []string{}
	old, err := earlier(ctx, tx, job, account, before)
	if err != nil {
		return err
	}
	for _, t := range s.Tasks {
		if slices.ContainsFunc(before, func(was task) bool { return was.Key == t.Key && was.source() == t.source() }) {
			keys = append(keys, t.Key)
			if must {
				if err := t.allowed(ctx, tx, account); err != nil {
					return inTask(t.Key, err)
				}
			}
			continue
		}
		found, err := t.find(ctx, tx, account)
		if err == nil && must {
			err = t.allowed(ctx, tx, account)
		}
		var known *httpapi.Error
		switch {
		case errors.As(err, &known) && !must:
			continue
		case err != nil:
			return inTask(t.Key, err)
		}
		kept, ran := old.of(t, found)
		if ran && kept == nil {
			continue // it waits for someone to confirm it, and still does
		}
		keys = append(keys, t.Key)
		if !ran {
			kept = &approval{what: found}
		}
		if err := confirmed(ctx, tx, job, t.Key, *kept); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, "DELETE FROM job_sources WHERE job_id = $1 AND task_key <> ALL($2)", job, keys)
	return err
}

// inTask puts the task's name before a problem that someone can solve.
func inTask(key string, err error) error {
	if known := (*httpapi.Error)(nil); errors.As(err, &known) {
		return &httpapi.Error{Status: http.StatusBadRequest, Message: "Task " + key + ": " + known.Message}
	}
	return err
}

// approval is what was confirmed for a task. Hash is nil for a query.
type approval struct {
	what
	Hash []byte
}

// past is what a job's tasks ran until now: what each leads to, and what was confirmed.
type past struct {
	leads     map[string]what
	confirmed map[string]approval
	missing   map[string]string // task.source of what leads nowhere, which someone may restore at any moment
}

func earlier(ctx context.Context, tx pgx.Tx, job, account int64, before []task) (h past, err error) {
	if before == nil {
		return h, nil
	}
	h = past{map[string]what{}, map[string]approval{}, map[string]string{}}
	for _, t := range before {
		found, err := t.find(ctx, tx, account)
		if known := (*httpapi.Error)(nil); errors.As(err, &known) {
			h.missing[t.Key] = t.source()
			continue
		}
		if err != nil {
			return h, err
		}
		h.leads[t.Key] = found
	}
	rows, err := tx.Query(ctx, "SELECT task_key,kind,object_id,version,content_hash FROM job_sources WHERE job_id=$1", job)
	if err != nil {
		return h, err
	}
	var key string
	var s approval
	_, err = pgx.ForEachRow(rows, []any{&key, &s.Kind, &s.ID, &s.Version, &s.Hash}, func() error {
		h.confirmed[key], s = s, approval{}
		return nil
	})
	return h, err
}

// of says whether the job ran the same thing already, and what was confirmed of it: by the
// task with this name, or else the oldest. It is nil if any of those tasks waits for its
// first confirmation. So neither another name nor another way to write a path confirms it.
func (h past) of(t task, now what) (kept *approval, ran bool) {
	same := func(w what) bool { return w.Kind == now.Kind && w.ID == now.ID }
	keys := map[string]bool{}
	for k, w := range h.leads {
		if same(w) {
			keys[k] = true
		}
	}
	for k, source := range h.missing {
		if source == t.source() {
			keys[k] = true
		}
	}
	for k, s := range h.confirmed {
		if same(s.what) {
			keys[k] = true
		}
	}
	if keys[t.Key] {
		keys = map[string]bool{t.Key: true}
	}
	for k := range keys {
		s, ok := h.confirmed[k]
		if !ok || !same(s.what) {
			return nil, true
		}
		if kept == nil || s.Version < kept.Version {
			kept = &s
		}
	}
	return kept, len(keys) > 0
}

// confirmed writes down what a job may run. Without a hash, it takes the version's.
func confirmed(ctx context.Context, tx pgx.Tx, job int64, key string, s approval) error {
	_, err := tx.Exec(ctx, `INSERT INTO job_sources (job_id, task_key, kind, object_id, version, content_hash)
		VALUES ($1, $2, $3, $4, $5, coalesce($6, (SELECT content_hash FROM workspace_versions
			WHERE object_id = (CASE WHEN $3::text IN ('notebooks','files') THEN $4::text END)::bigint AND version = $5)))
		ON CONFLICT (job_id, task_key) DO UPDATE SET kind = excluded.kind, object_id = excluded.object_id, version = excluded.version, content_hash = excluded.content_hash`,
		job, key, s.Kind, s.ID, s.Version, s.Hash)
	return err
}

// trust says whether a job may run what a task names now: what its account confirmed, or
// saved itself since. If not, problem is "replaced" or "changed", and by says who saved it.
func trust(ctx context.Context, tx pgx.Tx, job, account int64, key string, now what, hash []byte, savedBy int64) (problem, by string, err error) {
	var same, confirmed bool
	err = tx.QueryRow(ctx, `SELECT coalesce(s.kind=$3 AND s.object_id=$4,false),
 coalesce(s.version=$5 OR s.content_hash=$6,false),
 coalesce(u.email::text,u.application_id::text,u.display_name,'an unknown author')
 FROM (SELECT 1) x LEFT JOIN job_sources s ON s.job_id=$1 AND s.task_key=$2
 LEFT JOIN users u ON u.user_id=$7`, job, key, now.Kind, now.ID, now.Version, hash, savedBy).Scan(&same, &confirmed, &by)
	if err != nil || same && confirmed {
		return "", by, err
	}
	// A replacement at the same path may also have been saved by this account.
	if !same {
		return "replaced", by, nil
	}
	allowed, err := decides(ctx, tx, savedBy, account)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", by, err
	}
	if !allowed {
		return "changed", by, nil
	}
	return "", by, nil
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
	src, err := workspace.Find(ctx, tx, account, path)
	if known := (*httpapi.Error)(nil); errors.As(err, &known) && known.Status != http.StatusBadRequest {
		return what{}, bad("There is nothing at %s, or the job's account may not run it.", path)
	}
	if err != nil {
		return what{}, err
	}
	switch {
	case src.Kind != wanted && wanted == "notebooks":
		return what{}, bad("%s isn't a notebook.", path)
	case src.Kind != wanted || wanted == "files" && !strings.HasSuffix(workspace.SamePath(path), ending):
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

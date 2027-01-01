package jobs

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/notebooks"
)

type record struct {
	ID                     int64
	Phase, Result, Message string
	Started, Ended         *time.Time
}
type step struct {
	record
	Key, Object string
	Uncertain   bool
}

func steps(ctx context.Context, tx pgx.Tx, id int64) ([]step, error) {
	rows, err := tx.Query(ctx, "SELECT id,phase,result,message,started,ended,key,object_id,uncertain FROM job_steps WHERE run_id=$1 ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (t step, err error) {
		err = r.Scan(&t.ID, &t.Phase, &t.Result, &t.Message, &t.Started, &t.Ended, &t.Key, &t.Object, &t.Uncertain)
		return
	})
}

func (r record) answer() map[string]any {
	phase := r.Phase
	switch phase {
	case "WAITING":
		phase = "QUEUED"
	case "QUEUED", "STARTING":
		phase = "PENDING"
	}
	state := map[string]any{"life_cycle_state": phase, "state_message": r.Message}
	status := map[string]any{"state": phase}
	if r.Phase == "WAITING" {
		status["queue_details"] = map[string]any{"code": "MAX_CONCURRENT_RUNS_REACHED", "message": "The job already has as many runs as it allows."}
	}
	out := map[string]any{"run_id": r.ID, "run_page_url": "", "state": state, "status": status}
	if r.Started != nil {
		out["start_time"] = r.Started.UnixMilli()
	}
	if r.Ended != nil {
		out["end_time"] = r.Ended.UnixMilli()
		state["result_state"] = r.Result
		code, kind := "RUN_EXECUTION_ERROR", "CLIENT_ERROR"
		switch r.Result {
		case "SUCCESS", "SUCCESS_WITH_FAILURES":
			code, kind = r.Result, "SUCCESS"
		case "CANCELED":
			code = "USER_CANCELED"
		case "MAXIMUM_CONCURRENT_RUNS_REACHED":
			code = "MAX_CONCURRENT_RUNS_EXCEEDED"
		case "EXCLUDED", "UPSTREAM_FAILED", "UPSTREAM_CANCELED":
			code = "SKIPPED"
		}
		status["state"] = "TERMINATED"
		status["termination_details"] = map[string]any{"code": code, "type": kind, "message": r.Message}
	}
	return out
}

func output(ctx context.Context, tx pgx.Tx, t step, job, run int64) (map[string]any, error) {
	meta := t.answer()
	meta["job_id"] = job
	meta["job_run_id"] = run
	out := map[string]any{"metadata": meta}
	if t.Result == "FAILED" {
		out["error"] = t.Message
	}
	rows, err := tx.Query(ctx, "SELECT data FROM job_results WHERE step=$1 ORDER BY cell", t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cell []notebooks.Output
		if err = rows.Scan(&cell); err != nil {
			return nil, err
		}
		for _, o := range cell {
			switch o.Kind {
			case "exit":
				out["notebook_output"] = map[string]any{"result": o.Text, "truncated": o.More}
			case "error":
				out["error"] = o.Message
				out["error_trace"] = o.Trace
			}
		}
	}
	return out, rows.Err()
}

func (s *Service) readRun(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx, q := r.Context(), r.URL.Query()
	op := path.Base(r.URL.Path)
	n := map[string]int64{}
	for _, name := range []string{"job_id", "run_id", "offset", "limit", "page_token", "start_time_from", "start_time_to"} {
		v, err := number(q, name)
		if err != nil {
			return err
		}
		n[name] = v
	}
	limit, offset := n["limit"], n["offset"]
	if !q.Has("limit") {
		limit = 20
	}
	if limit < 1 || limit > 26 {
		return bad("limit must be from 1 to 26.")
	}
	if q.Has("page_token") {
		offset = n["page_token"]
	}
	active, completed := q.Get("active_only") == "true", q.Get("completed_only") == "true"
	if active && completed {
		return bad("Choose active_only or completed_only.")
	}
	var answer map[string]any
	err := pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var ids []int64
		if op == "list" {
			rows, err := tx.Query(ctx, `SELECT id FROM job_runs WHERE job_id IN (SELECT job_id FROM jobs WHERE access_rank($1,'jobs',job_id::text)>0) AND ($2::bigint=0 OR job_id=$2)
 AND (NOT $3 OR ended IS NULL) AND (NOT $4 OR ended IS NOT NULL)
 AND started>=to_timestamp($5::double precision/1000) AND ($6::double precision=0 OR started<=to_timestamp($6/1000))
 AND $7 IN ('','JOB_RUN') ORDER BY id DESC LIMIT $8 OFFSET $9`, u.ID, n["job_id"], active, completed, n["start_time_from"], n["start_time_to"], q.Get("run_type"), limit+1, offset)
			if err != nil {
				return err
			}
			ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
		} else {
			ids = []int64{n["run_id"]}
		}
		more := len(ids) > int(limit)
		runs := []map[string]any{}
		for _, id := range ids[:min(len(ids), int(limit))] {
			var row record
			var job int64
			var name string
			var config settings
			var in inputs
			err := tx.QueryRow(ctx, `SELECT r.id,r.phase,r.result,r.message,r.started,r.ended,r.job_id,j.name,coalesce(r.settings,j.settings),r.inputs
 FROM job_runs r JOIN jobs j USING(job_id) WHERE (r.id=$1 OR r.id=(SELECT run_id FROM job_steps WHERE id=$1)) AND access_rank($2,'jobs',r.job_id::text)>0`, id, u.ID).Scan(&row.ID, &row.Phase, &row.Result, &row.Message, &row.Started, &row.Ended, &job, &name, &config, &in)
			if errors.Is(err, pgx.ErrNoRows) {
				return missingRun
			}
			if err != nil {
				return err
			}
			out := row.answer()
			out["job_id"] = job
			if config.Name != "" {
				name = config.Name
			}
			out["run_name"] = name
			if len(config.Parameters) > 0 {
				params := []map[string]string{}
				for _, p := range config.Parameters {
					v, ok := in.Parameters[p.Name]
					if !ok {
						v = p.Default
					}
					params = append(params, map[string]string{"name": p.Name, "default": p.Default, "value": v})
				}
				out["job_parameters"] = params
			}
			out["run_type"] = "JOB_RUN"
			if op != "list" || q.Get("expand_tasks") == "true" {
				items, err := steps(ctx, tx, row.ID)
				if err != nil {
					return err
				}
				tasks := []map[string]any{}
				for i, t := range items {
					a := t.answer()
					a["task_key"] = t.Key
					if i < len(config.Tasks) {
						def := config.Tasks[i]
						a["notebook_task"] = def.Notebook
						if len(def.DependsOn) > 0 {
							a["depends_on"] = def.DependsOn
						}
						a["run_if"] = def.RunIf
					}
					tasks = append(tasks, a)
					if id == t.ID {
						if op == "get-output" {
							answer, err = output(ctx, tx, t, job, row.ID)
							return err
						}
						answer = t.answer()
						answer["job_id"] = job
						answer["job_run_id"] = row.ID
						return nil
					}
				}
				if op == "get-output" {
					return bad("Use the run_id of a task for runs/get-output.")
				}
				out["tasks"] = tasks
			}
			if op != "list" {
				answer = out
				return nil
			}
			runs = append(runs, out)
		}
		answer = map[string]any{"runs": runs, "has_more": more}
		if offset > 0 {
			answer["prev_page_token"] = strconv.FormatInt(max(0, offset-limit), 10)
		}
		if more {
			answer["next_page_token"] = strconv.FormatInt(offset+limit, 10)
		}
		return nil
	})
	if err == nil {
		httpapi.JSON(w, 200, answer)
	}
	return err
}

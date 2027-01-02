package jobs

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api/compatible"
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
	Key, Object      string
	Uncertain        bool
	Attempt          int
	Repair, Original int64
	Ready, Replace   bool
}

func steps(ctx context.Context, tx pgx.Tx, id int64) ([]step, error) {
	return tries(ctx, tx, id, 0)
}

func tries(ctx context.Context, tx pgx.Tx, id, wanted int64) ([]step, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM (
 SELECT DISTINCT ON (key) id,phase,result,message,started,ended,key,object_id,uncertain,attempt,repair,
 min(id) OVER (PARTITION BY key) AS original,
 (ready_at IS NULL OR ready_at<=now()) AND NOT EXISTS(SELECT FROM job_steps b JOIN statements q ON q.statement_id=b.statement
  WHERE b.run_id=job_steps.run_id AND b.key=job_steps.key AND b.id<job_steps.id AND (q.loose OR q.finished_at IS NULL)),replace_environment
 FROM job_steps WHERE run_id=$1 ORDER BY key,(id=$2) DESC,id DESC
 ) latest ORDER BY original`, id, wanted)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (t step, err error) {
		err = r.Scan(&t.ID, &t.Phase, &t.Result, &t.Message, &t.Started, &t.Ended, &t.Key, &t.Object, &t.Uncertain, &t.Attempt, &t.Repair, &t.Original, &t.Ready, &t.Replace)
		return
	})
}

func (t step) answer() map[string]any {
	a := t.record.answer()
	a["attempt_number"] = t.Attempt
	a["original_attempt_run_id"] = t.Original
	return a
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
	if phase == "WAITING_FOR_RETRY" {
		status["state"] = "WAITING"
	}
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

func output(ctx context.Context, tx pgx.Tx, t step, job, run int64, def task) (map[string]any, error) {
	meta := t.answer()
	if job != 0 {
		meta["job_id"] = job
	} else {
		meta["run_type"] = "SUBMIT_RUN"
	}
	meta["job_run_id"] = run
	out := map[string]any{"metadata": meta}
	if t.Result == "FAILED" {
		out["error"] = t.Message
	}
	var logs strings.Builder
	var truncated bool
	var file map[string]any
	if def.SQL != nil {
		var content []byte
		if err := tx.QueryRow(ctx, "SELECT content FROM job_steps WHERE id=$1", t.ID).Scan(&content); err != nil {
			return nil, err
		}
		detail := map[string]any{"warehouse_id": def.SQL.Warehouse, "query_text": string(content)}
		if def.SQL.Query != nil {
			out["sql_output"] = map[string]any{"query_output": detail}
			return out, nil
		}
		file = detail
		out["sql_output"] = map[string]any{"file_output": file}
	}
	query := "SELECT data FROM job_results WHERE step=$1 ORDER BY cell"
	if file != nil {
		query += " DESC LIMIT 1"
	}
	rows, err := tx.Query(ctx, query, t.ID)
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
			case "table":
				if file != nil && t.Result == "SUCCESS" {
					cols := make([]map[string]string, len(o.Columns))
					for i, c := range o.Columns {
						cols[i] = map[string]string{"name": c.Name}
					}
					rows := make([]map[string]any, len(o.Rows))
					for i, row := range o.Rows {
						values := make([]compatible.JobsSqlStatementQueryResultRowRowValue, len(row))
						for j, v := range row {
							values[j].StringValue = v
						}
						rows[i] = map[string]any{"values": values}
					}
					file["query_result"] = map[string]any{"columns": cols, "rows": rows, "truncated": o.More}
				}
			case "text":
				logs.WriteString(o.Text)
				truncated = truncated || o.More
			case "dropped":
				truncated = true
			case "exit":
				if def.Notebook == nil {
					continue
				}
				out["notebook_output"] = map[string]any{"result": o.Text, "truncated": o.More}
			case "error":
				out["error"] = o.Message
				out["error_trace"] = o.Trace
			}
		}
	}
	if def.Python != nil {
		out["logs"] = logs.String()
		out["logs_truncated"] = truncated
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
	if op == "messages" {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return missingRun
		}
		n["run_id"] = id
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
			rows, err := tx.Query(ctx, `SELECT id FROM job_runs WHERE job_id IN (SELECT job_id FROM jobs WHERE access_rank($1,'jobs',job_id::text)>0 AND (NOT submitted OR $2::bigint=0) AND ($7='' OR $7=CASE WHEN submitted THEN 'SUBMIT_RUN' ELSE 'JOB_RUN' END)) AND ($2::bigint=0 OR job_id=$2)
 AND (NOT $3 OR ended IS NULL) AND (NOT $4 OR ended IS NOT NULL)
 AND started>=to_timestamp($5::double precision/1000) AND ($6::double precision=0 OR started<=to_timestamp($6/1000))
 ORDER BY id DESC LIMIT $8 OFFSET $9`, u.ID, n["job_id"], active, completed, n["start_time_from"], n["start_time_to"], q.Get("run_type"), limit+1, offset)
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
			var submitted bool
			var job int64
			var name string
			var config settings
			var in inputs
			var due *time.Time
			var cause *cron
			err := tx.QueryRow(ctx, `SELECT r.id,r.phase,r.result,r.message,r.started,r.ended,r.job_id,j.name,coalesce(r.settings,j.settings),r.inputs,j.submitted,r.due_at,r.schedule
 FROM job_runs r JOIN jobs j USING(job_id) WHERE (r.id=$1 OR r.id=(SELECT run_id FROM job_steps WHERE id=$1)) AND access_rank($2,'jobs',r.job_id::text)>0`, id, u.ID).Scan(&row.ID, &row.Phase, &row.Result, &row.Message, &row.Started, &row.Ended, &job, &name, &config, &in, &submitted, &due, &cause)
			if errors.Is(err, pgx.ErrNoRows) {
				return missingRun
			}
			if err != nil {
				return err
			}
			if op == "messages" {
				if row.ID != id {
					return missingRun
				}
				answer, err = messages(ctx, tx, id)
				return err
			}
			out := row.answer()
			if submitted {
				job = 0
			} else {
				out["job_id"] = job
			}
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
			if submitted {
				out["run_type"] = "SUBMIT_RUN"
			}
			out["trigger"] = "ONE_TIME"
			if due != nil {
				out["trigger"] = "PERIODIC"
			}
			if cause != nil {
				out["schedule"] = cause
			}
			out["original_attempt_run_id"] = row.ID
			out["number_in_job"] = row.ID
			if op != "list" || q.Get("expand_tasks") == "true" {
				if op == "get" || op == "list" {
					history, err := history(ctx, tx, row.ID)
					if err != nil {
						return err
					}
					out["repair_history"] = history
				}
				items, err := tries(ctx, tx, row.ID, id)
				if err != nil {
					return err
				}
				if op == "export" {
					for i, t := range items {
						if (id == t.ID || len(items) == 1) && i < len(config.Tasks) && config.Tasks[i].Notebook != nil {
							answer, err = export(ctx, tx, t, q.Get("view_to_export"))
							return err
						}
					}
					return bad("Choose one notebook task for runs/export.")
				}
				tasks := []map[string]any{}
				for i, t := range items {
					a := t.answer()
					delete(a, "original_attempt_run_id")
					a["task_key"] = t.Key
					if i < len(config.Tasks) {
						def := config.Tasks[i]
						switch {
						case def.Notebook != nil:
							a["notebook_task"] = def.Notebook
						case def.SQL != nil:
							a["sql_task"] = def.SQL
						default:
							a["spark_python_task"] = def.Python
						}
						if len(def.Libraries) > 0 {
							a["libraries"] = def.Libraries
						}
						if len(def.DependsOn) > 0 {
							a["depends_on"] = def.DependsOn
						}
						a["run_if"] = def.RunIf
					}
					tasks = append(tasks, a)
					if id == t.ID {
						if op == "get-output" {
							answer, err = output(ctx, tx, t, job, row.ID, config.Tasks[i])
							return err
						}
						answer = t.answer()
						if !submitted {
							answer["job_id"] = job
						} else {
							answer["run_type"] = "SUBMIT_RUN"
						}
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

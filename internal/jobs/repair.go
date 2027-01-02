package jobs

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/httpapi"
)

type repairRequest struct {
	ID         int64             `json:"run_id"`
	Tasks      []string          `json:"rerun_tasks"`
	All        bool              `json:"rerun_all_failed_tasks"`
	Dependent  bool              `json:"rerun_dependent_tasks"`
	Latest     int64             `json:"latest_repair_id"`
	Parameters map[string]string `json:"job_parameters"`
	Notebook   map[string]string `json:"notebook_params"`
}

func (q repairRequest) choose(tasks []task, items []step) (map[string]bool, error) {
	if q.All == (q.Tasks != nil) {
		return nil, bad("Choose either rerun_tasks or rerun_all_failed_tasks.")
	}
	states := map[string]string{}
	selected := map[string]bool{}
	for _, t := range items {
		states[t.Key] = t.Result
		if q.All && (t.Result == "FAILED" || t.Result == "TIMEDOUT" || t.Result == "CANCELED") {
			selected[t.Key] = true
		}
	}
	for _, k := range q.Tasks {
		if _, ok := states[k]; !ok {
			return nil, bad("Unknown task %s.", k)
		}
		selected[k] = true
	}
	if len(selected) == 0 {
		return nil, bad("There are no tasks to repair.")
	}
	// A successful task can lie between a selected task and a skipped one.
	below := maps.Clone(selected)
	for changed := true; changed; {
		changed = false
		for _, t := range tasks {
			if below[t.Key] {
				continue
			}
			for _, p := range t.DependsOn {
				if below[p.Key] {
					below[t.Key] = true
					changed = true
					v := states[t.Key]
					if q.Dependent || v == "UPSTREAM_FAILED" || v == "UPSTREAM_CANCELED" || v == "EXCLUDED" {
						selected[t.Key] = true
					}
					break
				}
			}
		}
	}
	return selected, nil
}

func (q repairRequest) apply(ctx context.Context, tx pgx.Tx, jobID, caller int64, out map[string]any) error {
	jobs, err := read(ctx, tx, "j.job_id=$1", jobID)
	if err != nil {
		return err
	}
	j := jobs[0]
	r := run{id: q.ID, holder: rand.Text()}
	var ended, allowed, changed, began bool
	var old string
	err = tx.QueryRow(ctx, `SELECT ended IS NOT NULL,account,inputs,coalesce(r.settings,j.settings),repair,holder,NOT submitted OR creator=$2,coalesce(taken_over>=started,false),r.settings IS NOT NULL
FROM job_runs r JOIN jobs j USING(job_id) WHERE r.id=$1 FOR UPDATE OF r`, q.ID, caller).Scan(&ended, &r.account, &r.inputs, &r.config, &r.repair, &old, &allowed, &changed, &began)
	if err != nil {
		return err
	}
	if !allowed {
		return missingRun
	}
	if !ended {
		return bad("Only a finished run can be repaired.")
	}
	if !began { // nothing says what its steps were
		return bad("This run was skipped. Start a new one.")
	}
	if changed || j.RunAs != r.account {
		return bad("The job changed accounts. Start a new run.")
	}
	if q.Latest != r.repair {
		return bad("latest_repair_id must match the latest repair (%d).", r.repair)
	}
	busy, err := full(ctx, tx, j, math.MaxInt64)
	if err != nil {
		return err
	}
	if busy {
		return bad("The job has reached max_concurrent_runs.")
	}
	items, err := steps(ctx, tx, q.ID)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		for _, d := range r.config.Tasks {
			items = append(items, step{Key: d.Key, record: record{Result: "FAILED"}})
		}
	}
	r.selected, err = q.choose(r.config.Tasks, items)
	if err != nil {
		return err
	}
	if len(items) != 0 && items[0].ID == 0 && len(r.selected) != len(items) {
		return bad("Repair all tasks because the run never started.")
	}
	if r.Parameters == nil {
		r.Parameters = map[string]string{}
	}
	if r.Notebook == nil {
		r.Notebook = map[string]string{}
	}
	maps.Copy(r.Parameters, q.Parameters)
	maps.Copy(r.Notebook, q.Notebook)
	if err = r.inputs.check(r.config); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO job_history_entries SELECT id,repair,coalesce(repaired_at,started),ended,phase,result,message FROM job_runs WHERE id=$1 AND holder=$2`, q.ID, old)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `UPDATE job_runs SET repair=repair+1,repaired_at=now(),warned_at=NULL,holder=$3,heartbeat=NULL,phase='QUEUED',active_since=NULL,ended=NULL,cancelled=false,result='',message='',inputs=$4,settings=$5 WHERE id=$1 AND holder=$2 RETURNING repair`, q.ID, old, r.holder, text(r.inputs), text(r.config)).Scan(&r.repair)
	if err != nil {
		return err
	}
	out["repair_id"] = r.repair
	if _, err = tx.Exec(ctx, "UPDATE job_tokens SET ended=NULL WHERE run_id=$1", q.ID); err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error { return r.copySources(ctx, inner) })
	var known *httpapi.Error
	if errors.As(err, &known) {
		return finish(ctx, tx, q.ID, r.holder, 0, "FAILED", known.Message)
	}
	return err
}

func history(ctx context.Context, tx pgx.Tx, id int64) ([]map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT h.*,ARRAY(SELECT id FROM job_steps s WHERE s.run_id=$1 AND s.repair=h.repair ORDER BY id)
FROM (SELECT repair,started,ended,phase,result,message FROM job_history_entries WHERE run_id=$1
UNION ALL SELECT repair,coalesce(repaired_at,started),ended,phase,result,message FROM job_runs WHERE id=$1) h ORDER BY repair`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (map[string]any, error) {
		var r record
		var ids []int64
		if err := row.Scan(&r.ID, &r.Started, &r.Ended, &r.Phase, &r.Result, &r.Message, &ids); err != nil {
			return nil, err
		}
		a := r.answer()
		delete(a, "run_id")
		delete(a, "run_page_url")
		a["id"], a["type"], a["task_run_ids"] = r.ID, "REPAIR", ids
		if r.ID == 0 {
			a["type"] = "ORIGINAL"
		}
		return a, nil
	})
}

package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/workspace"
)

// What the job pages need and the compatible API doesn't have. Each operation has the rights
// of the compatible one that it stands beside.

func (s *Service) pageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /datawell/1/jobs", s.Auth.Require(s.listPage))
	mux.HandleFunc("GET /datawell/1/job-settings", s.Auth.Require(s.showKept))
	mux.HandleFunc("PUT /datawell/1/job-settings", s.Auth.Require(s.keep))
	mux.HandleFunc("GET /datawell/1/jobs/{id}", s.Auth.Require(s.page))
	mux.HandleFunc("PUT /datawell/1/jobs/{id}", s.Auth.Require(s.savePage))
	mux.HandleFunc("POST /datawell/1/jobs/{id}/confirm", s.Auth.Require(s.confirmOne))
	mux.HandleFunc("GET /datawell/1/jobs/{id}/runs", s.Auth.Require(s.runsPage))
	mux.HandleFunc("GET /datawell/1/jobs/runs/{id}/details", s.Auth.Require(s.runPage))
	mux.HandleFunc("GET /datawell/1/jobs/runs/{id}/steps/{step}/outputs", s.Auth.Require(s.stepOutputs))
	mux.HandleFunc("POST /datawell/1/jobs/times", s.Auth.Require(s.preview))
}

const pageSize = 100

var (
	missingJob = httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	conflict   = httpapi.Fail(http.StatusConflict, "Someone else changed this meanwhile. Look at it again before you save.")
)

// snapshot reads everything at one moment, so that nobody sees what was saved after they
// lost the right to it.
func (s *Service) snapshot(ctx context.Context, do func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, do)
}

func inPath(r *http.Request, name string) int64 {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0 // which nothing has
	}
	return id
}

// attention says why a job needs someone. It looks at the same things as trust, but for many
// jobs at once, and not at whether a path leads to something else by now. The job's own page
// and its next run do.
const attention = `CASE
 WHEN NOT a.active OR a.removed THEN 'account'
 WHEN json_array_length(j.settings->'tasks')<>(SELECT count(*) FROM job_sources WHERE job_id=j.job_id) OR EXISTS(SELECT FROM job_sources s
  LEFT JOIN workspace_objects o ON s.kind<>'queries' AND o.object_id::text=s.object_id
  LEFT JOIN workspace_versions v ON v.object_id=o.object_id AND v.version=o.current_version
  LEFT JOIN queries q ON s.kind='queries' AND q.query_id=s.object_id AND q.trashed_at IS NULL
  LEFT JOIN users p ON p.user_id=coalesce(v.saved_by,q.modifier)
  WHERE s.job_id=j.job_id AND (v.version IS NULL AND q.version IS NULL
   OR coalesce(v.version,q.version)<>s.version AND v.content_hash IS DISTINCT FROM coalesce(s.content_hash,'')
   AND NOT coalesce(CASE WHEN a.application_id IS NULL THEN p.user_id=a.user_id ELSE p.active AND p.administrator END,false))) THEN 'changed'
 WHEN j.next_at IS NULL AND coalesce(j.settings->'schedule'->>'pause_status',j.settings->'trigger'->>'pause_status')='UNPAUSED' THEN 'schedule'
 ELSE '' END`

const level = `(SELECT level FROM object_levels WHERE kind='jobs' AND rank=access_rank($1,'jobs',j.job_id::text))`

// runColumns are those that summary reads.
const runColumns = `r.id,CASE WHEN r.ended IS NULL THEN r.phase ELSE r.result END,r.message,r.due_at,r.started,r.ended,
 (SELECT key FROM (SELECT DISTINCT ON (key) key,id,result,ended FROM job_steps WHERE run_id=r.id ORDER BY key,id DESC) t WHERE result IN ('FAILED','TIMEDOUT') ORDER BY ended,id LIMIT 1)`

type summary struct {
	ID                  *int64
	State, Message      *string
	Due, Started, Ended *time.Time
	Failed              *string
}

func (r *summary) fields() []any {
	return []any{&r.ID, &r.State, &r.Message, &r.Due, &r.Started, &r.Ended, &r.Failed}
}

func (r summary) answer() api.JobRunSummary {
	out := api.JobRunSummary{RunId: *r.ID, State: *r.State, Message: *r.Message, Due: r.Due, Started: *r.Started, Ended: r.Ended, Failed: r.Failed, Trigger: "ONE_TIME"}
	if r.Due != nil {
		out.Trigger = "PERIODIC"
	}
	return out
}

func (s *Service) listPage(w http.ResponseWriter, r *http.Request, u auth.User) error {
	start, err := number(r.URL.Query(), "start")
	if err != nil {
		return err
	}
	ctx, out := r.Context(), api.JobList{}
	if err := s.snapshot(ctx, func(tx pgx.Tx) error {
		const mine = `FROM jobs j JOIN users a ON a.user_id=j.run_as WHERE NOT j.submitted
 AND ($2='' OR position(lower($2) in lower(j.name))>0) AND access_rank($1,'jobs',j.job_id::text)>0`
		if err := tx.QueryRow(ctx, "SELECT count(*) "+mine, u.ID, r.URL.Query().Get("name")).Scan(&out.Total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT j.job_id,j.name,coalesce(a.email::text,a.display_name),
 coalesce(j.settings->'schedule'->>'pause_status',j.settings->'trigger'->>'pause_status','')='PAUSED',j.next_at,`+attention+`,`+level+`,l.*
 FROM (SELECT j.job_id `+mine+` ORDER BY lower(j.name),j.job_id LIMIT $3 OFFSET $4) page
 JOIN jobs j USING(job_id) JOIN users a ON a.user_id=j.run_as
 LEFT JOIN LATERAL (SELECT `+runColumns+` FROM job_runs r WHERE r.job_id=j.job_id ORDER BY r.id DESC LIMIT 1) l ON true
 ORDER BY lower(j.name),j.job_id`, u.ID, r.URL.Query().Get("name"), pageSize, start)
		if err != nil {
			return err
		}
		out.Jobs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (j api.JobSummary, err error) {
			var last summary
			if err := row.Scan(append([]any{&j.JobId, &j.Name, &j.Account, &j.Paused, &j.Next, &j.Attention, &j.Level}, last.fields()...)...); err != nil {
				return j, err
			}
			if last.ID != nil {
				j.Last = new(last.answer())
			}
			return j, nil
		})
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// name stands for something that a person looked at, so that they can't act on another.
func name(of any) string {
	sum := sha256.Sum256([]byte(text(of)))
	return hex.EncodeToString(sum[:12])
}

func (j job) state() string { return name([]any{j.Settings, j.RunAs, j.Changed.UnixMicro()}) }

// details are those of a job. If next isn't nil, its sources are as that account would find
// them, so that whoever takes the job over sees what they confirm.
func (s *Service) details(ctx context.Context, tx pgx.Tx, u auth.User, id int64, next *runAs) (out api.JobDetails, err error) {
	needs := view
	if next != nil {
		needs = manage
	}
	j, err := one(ctx, tx, u.ID, id, needs)
	if err != nil {
		return out, err
	}
	account := j.RunAs
	if next != nil {
		if account, err = choose(ctx, tx, u, next, j.RunAs); err != nil {
			return out, err
		}
	}
	out = api.JobDetails{JobId: id, State: j.state(), Name: j.Settings.Name, Service: j.Service, Creator: j.Creator, Created: j.Created, Next: j.Next, Sources: []api.JobSource{}}
	if err := json.Unmarshal([]byte(text(j.answer(false, true)["settings"])), &out.Settings); err != nil {
		return out, err
	}
	if err := tx.QueryRow(ctx, `SELECT coalesce(a.email::text,a.display_name),a.active AND NOT a.removed,`+level+` FROM jobs j JOIN users a ON a.user_id=j.run_as WHERE j.job_id=$2`, u.ID, id).Scan(&out.Account, &out.AccountActive, &out.Level); err != nil {
		return out, err
	}
	if out.Decides, err = decides(ctx, tx, u.ID, j.RunAs); err != nil {
		return out, err
	}
	// Someone who may not manage the job can't change it, even if it runs as them.
	out.Decides = out.Decides && (out.Level == string(manage) || out.Level == "IS_OWNER")
	for _, t := range j.Settings.Tasks {
		one, err := t.now(ctx, tx, u.ID, id, account)
		if err != nil {
			return out, err
		}
		out.Sources = append(out.Sources, one)
	}
	out.SourcesState = versions(out.Sources)
	return out, nil
}

func versions(all []api.JobSource) string {
	seen := []any{}
	for _, s := range all {
		seen = append(seen, s.TaskKey, s.Kind, s.ObjectId, s.Version)
	}
	return name(seen)
}

// now is what a task runs now, as the next run will see it.
func (t task) now(ctx context.Context, tx pgx.Tx, person, job, account int64) (out api.JobSource, err error) {
	out.TaskKey = t.Key
	switch {
	case t.Notebook != nil:
		out.Label = t.Notebook.Path
	case t.Python != nil:
		out.Label = t.Python.File
	case t.SQL.File != nil:
		out.Label = t.SQL.File.Path
	default: // its name belongs to those who may see it
		out.Label = t.SQL.Query.ID
		may, err := access.Entitled(ctx, tx, person, "databricks-sql-access")
		if err != nil {
			return out, err
		}
		if may {
			if err := tx.QueryRow(ctx, "SELECT coalesce((SELECT name FROM queries WHERE query_id=$2 AND trashed_at IS NULL AND access_rank($1,'queries',$2)>0),$2)", person, t.SQL.Query.ID).Scan(&out.Label); err != nil {
				return out, err
			}
		}
	}
	found, err := t.find(ctx, tx, account)
	if known := (*httpapi.Error)(nil); errors.As(err, &known) {
		out.Problem = "missing"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Kind, out.ObjectId, out.Version = api.JobSourceKind(found.Kind), found.ID, found.Version
	var hash []byte
	var savedBy int64
	var at time.Time
	if found.Kind == "queries" {
		err = tx.QueryRow(ctx, "SELECT modifier,updated_at FROM queries WHERE query_id=$1", found.ID).Scan(&savedBy, &at)
	} else {
		err = tx.QueryRow(ctx, "SELECT content_hash,coalesce(saved_by,0),saved_at FROM workspace_versions WHERE object_id=$1::text::bigint AND version=$2", found.ID, found.Version).Scan(&hash, &savedBy, &at)
	}
	if err != nil {
		return out, err
	}
	problem, by, err := trust(ctx, tx, job, account, t.Key, found, hash, savedBy)
	if err == nil && problem != "" {
		out.Problem, out.By, out.At = api.JobSourceProblem(problem), &by, &at
	}
	return out, err
}

func (s *Service) page(w http.ResponseWriter, r *http.Request, u auth.User) error {
	var out api.JobDetails
	var next *runAs
	look := s.snapshot
	if service, asked := r.URL.Query()["service"]; asked || r.URL.Query().Get("take_over") == "true" {
		next = &runAs{UserName: u.Email}
		if asked {
			next = &runAs{ServicePrincipalName: service[0]}
		}
		// Choosing an account locks it, so this can't be read-only.
		look = func(ctx context.Context, do func(tx pgx.Tx) error) error {
			err := pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, do)
			if known := (*pgconn.PgError)(nil); errors.As(err, &known) && known.Code == "40001" {
				return conflict
			}
			return err
		}
	}
	if err := look(r.Context(), func(tx pgx.Tx) (err error) {
		out, err = s.details(r.Context(), tx, u, inPath(r, "id"), next)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// savePage changes a job as jobs/update does, or takes it over as jobs/reset does. It differs
// in two ways: nobody saves over what they haven't seen, and what someone else changed isn't
// confirmed by the way.
func (s *Service) savePage(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	var in struct {
		State    string                     `json:"state"`
		Set      map[string]json.RawMessage `json:"set"`
		Remove   []string                   `json:"remove"`
		TakeOver bool                       `json:"take_over"`
		Sources  string                     `json:"sources_state"`
	}
	if err := strict(raw, &in); err != nil {
		return err
	}
	if slices.Contains(in.Remove, "run_as") {
		return bad("run_as can't be removed.")
	}
	var out api.JobDetails
	if err := s.edit(ctx, u, inPath(r, "id"), func(tx pgx.Tx, j job) error {
		if j.state() != in.State {
			return conflict
		}
		next, err := merge(j.Settings, in.Set, in.Remove)
		if err != nil {
			return err
		}
		before := j.Settings.Tasks
		if in.TakeOver {
			before = nil
			if next.RunAs == nil {
				next.RunAs = &runAs{UserName: u.Email}
			}
		}
		if err := s.save(ctx, tx, u, j, next, in.TakeOver, before); err != nil {
			return err
		}
		// Whoever takes it over confirms everything, so they must have seen exactly that.
		if in.TakeOver {
			past, err := earlier(ctx, tx, j.ID, 0, []task{})
			if err != nil {
				return err
			}
			all := []api.JobSource{}
			for _, t := range next.Tasks {
				a := past.confirmed[t.Key]
				all = append(all, api.JobSource{TaskKey: t.Key, Kind: api.JobSourceKind(a.Kind), ObjectId: a.ID, Version: a.Version})
			}
			if versions(all) != in.Sources {
				return conflict
			}
		}
		out, err = s.details(ctx, tx, u, j.ID, nil)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// source names what a task runs, in the same way however its path is written.
func (t task) source() string {
	switch {
	case t.Notebook != nil:
		return "notebook " + workspace.SamePath(t.Notebook.Path)
	case t.Python != nil:
		return "python " + workspace.SamePath(t.Python.File)
	case t.SQL.File != nil:
		return "sql " + workspace.SamePath(t.SQL.File.Path)
	}
	return "query " + t.SQL.Query.ID
}

// confirmOne lets a job run one thing at the version that the person saw.
func (s *Service) confirmOne(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	in, err := httpapi.Read[api.JobConfirmation](w, r)
	if err != nil {
		return err
	}
	var out api.JobDetails
	if err := s.edit(ctx, u, inPath(r, "id"), func(tx pgx.Tx, j job) error {
		may, err := decides(ctx, tx, u.ID, j.RunAs)
		if err != nil {
			return err
		}
		if !may {
			return httpapi.Fail(http.StatusForbidden, "Only the account that this job runs as can confirm this, or an administrator if that is a service account.")
		}
		i := slices.IndexFunc(j.Settings.Tasks, func(t task) bool { return t.Key == in.TaskKey })
		if i < 0 {
			return conflict
		}
		found, err := j.Settings.Tasks[i].find(ctx, tx, j.RunAs)
		if err != nil {
			return inTask(in.TaskKey, err)
		}
		if found.ID != in.ObjectId || found.Version != in.Version {
			return conflict
		}
		if err := confirmed(ctx, tx, j.ID, in.TaskKey, approval{what: found}); err != nil {
			return err
		}
		// Which puts it into the history, with the person's name.
		if _, err := tx.Exec(ctx, "UPDATE jobs SET changed_at=now() WHERE job_id=$1", j.ID); err != nil {
			return err
		}
		out, err = s.details(ctx, tx, u, j.ID, nil)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) runsPage(w http.ResponseWriter, r *http.Request, u auth.User) error {
	start, err := number(r.URL.Query(), "start")
	if err != nil {
		return err
	}
	ctx, id, out := r.Context(), inPath(r, "id"), api.JobRunList{}
	if err := s.snapshot(ctx, func(tx pgx.Tx) error {
		if _, err := one(ctx, tx, u.ID, id, view); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM job_runs WHERE job_id=$1", id).Scan(&out.Total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+runColumns+" FROM job_runs r WHERE r.job_id=$1 ORDER BY r.id DESC LIMIT $2 OFFSET $3", id, pageSize, start)
		if err != nil {
			return err
		}
		out.Runs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.JobRunSummary, error) {
			var one summary
			if err := row.Scan(one.fields()...); err != nil {
				return api.JobRunSummary{}, err
			}
			return one.answer(), nil
		})
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) runPage(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx, id, out := r.Context(), inPath(r, "id"), api.JobRunDetails{Parameters: []api.JobRunParameter{}, Steps: []api.JobStep{}}
	if err := s.snapshot(ctx, func(tx pgx.Tx) error {
		if err := seeRun(ctx, tx, u.ID, id); err != nil {
			return err
		}
		var one summary
		var config settings
		var in inputs
		if err := tx.QueryRow(ctx, `SELECT r.job_id,coalesce(nullif(r.settings->>'name',''),j.name),j.submitted,r.repair,coalesce(a.email::text,a.display_name),`+level+`,coalesce(r.settings,j.settings),r.inputs,`+runColumns+`
 FROM job_runs r JOIN jobs j USING(job_id) JOIN users a ON a.user_id=r.account WHERE r.id=$2`, u.ID, id).
			Scan(append([]any{&out.JobId, &out.Name, &out.Submitted, &out.LatestRepair, &out.Account, &out.Level, &config, &in}, one.fields()...)...); err != nil {
			return err
		}
		a := one.answer()
		out.RunId, out.State, out.Message, out.Trigger, out.Due, out.Started, out.Ended = id, a.State, a.Message, api.JobRunDetailsTrigger(a.Trigger), a.Due, a.Started, a.Ended
		for _, p := range config.Parameters {
			v, ok := in.Parameters[p.Name]
			if !ok {
				v = p.Default
			}
			out.Parameters = append(out.Parameters, api.JobRunParameter{Name: p.Name, Value: v})
		}
		rows, err := tx.Query(ctx, `SELECT key,id,attempt,repair,CASE WHEN ended IS NULL THEN phase ELSE result END,message,started,ended
 FROM (SELECT *,row_number() OVER (PARTITION BY key ORDER BY id DESC) AS n FROM job_steps WHERE run_id=$1) t WHERE n<=20 ORDER BY id`, id)
		if err != nil {
			return err
		}
		tries := map[string][]api.JobTry{}
		var key string
		var t api.JobTry
		if _, err := pgx.ForEachRow(rows, []any{&key, &t.StepId, &t.Attempt, &t.Repair, &t.State, &t.Message, &t.Started, &t.Ended}, func() error {
			tries[key] = append(tries[key], t)
			t = api.JobTry{}
			return nil
		}); err != nil {
			return err
		}
		for _, t := range config.Tasks {
			step := api.JobStep{TaskKey: t.Key, DependsOn: []string{}, Tries: tries[t.Key]}
			if step.Tries == nil {
				step.Tries = []api.JobTry{}
			}
			for _, d := range t.DependsOn {
				step.DependsOn = append(step.DependsOn, d.Key)
			}
			if t.RunIf != "" {
				step.RunIf = &t.RunIf
			}
			switch {
			case t.Notebook != nil:
				step.Kind, step.Label = "notebook", &t.Notebook.Path
			case t.Python != nil:
				step.Kind, step.Label = "python", &t.Python.File
			case t.SQL.File != nil:
				step.Kind, step.Label = "sql", &t.SQL.File.Path
			default:
				step.Kind = "query"
			}
			out.Steps = append(out.Steps, step)
		}
		return nil
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// seeRun says whether someone may see a run. One that they may not see is missing.
func seeRun(ctx context.Context, tx pgx.Tx, person, run int64) error {
	var may bool
	err := tx.QueryRow(ctx, "SELECT access_rank($1,'jobs',job_id::text)>0 FROM job_runs WHERE id=$2", person, run).Scan(&may)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !may {
		return missingRun
	}
	return err
}

// mostOutput is how much stored output one answer has, unless its first cell alone has more. A cell is
// never split.
const mostOutput = 4 << 20

func (s *Service) stepOutputs(w http.ResponseWriter, r *http.Request, u auth.User) error {
	after := int64(-1)
	if r.URL.Query().Has("after") {
		var err error
		if after, err = number(r.URL.Query(), "after"); err != nil {
			return err
		}
	}
	ctx, run, step, out := r.Context(), inPath(r, "id"), inPath(r, "step"), api.StepOutputs{}
	if err := s.snapshot(ctx, func(tx pgx.Tx) error {
		if err := seeRun(ctx, tx, u.ID, run); err != nil {
			return err
		}
		var there bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM job_steps WHERE id=$1 AND run_id=$2)", step, run).Scan(&there); err != nil {
			return err
		}
		if !there {
			return missingRun
		}
		rows, err := tx.Query(ctx, `SELECT cell,data FROM (
 SELECT cell,data,sum(octet_length(data::text)) OVER (ORDER BY cell) AS size,row_number() OVER (ORDER BY cell) AS n
 FROM (SELECT cell,data FROM job_results WHERE step=$1 AND cell>$2 ORDER BY cell LIMIT 101) next) sized WHERE n=1 OR size<=$3 AND n<=100 ORDER BY cell`, step, after, mostOutput)
		if err != nil {
			return err
		}
		if out.Cells, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (c api.StepCell, err error) {
			return c, row.Scan(&c.Cell, &c.Outputs)
		}); err != nil || len(out.Cells) == 0 {
			return err
		}
		return tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM job_results WHERE step=$1 AND cell>$2)", step, out.Cells[len(out.Cells)-1].Cell).Scan(&out.More)
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// preview says when a schedule that isn't saved would start a job.
func (s *Service) preview(w http.ResponseWriter, r *http.Request, _ auth.User) error {
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	var in struct {
		Schedule *cron    `json:"schedule"`
		Trigger  *trigger `json:"trigger"`
	}
	if err := strict(raw, &in); err != nil {
		return err
	}
	timing := settings{Schedule: in.Schedule, Trigger: in.Trigger}
	if err := timing.checkTimes(); err != nil {
		return err
	}
	var now time.Time
	if err := s.DB.QueryRow(r.Context(), "SELECT now()").Scan(&now); err != nil {
		return err
	}
	first, err := timing.next(now, now)
	if err != nil {
		return err
	}
	out, err := timing.coming(first, now)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

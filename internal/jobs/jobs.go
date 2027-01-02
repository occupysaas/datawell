// Package jobs keeps jobs: work in steps that runs without anyone who clicks. A job runs
// with the rights of one account, and only that person changes what it does. For service
// accounts, only administrators do. docs/superpowers/specs/2027-01-01-j1-jobs-runs-design.md says why.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/notifications"
)

const (
	kind   = "jobs" // in object_kinds
	view   = compatible.IamPermissionLevel("CAN_VIEW")
	manage = compatible.IamPermissionLevelCANMANAGE
)

// Service answers the operations for jobs.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
}

// Routes adds the operations. Client libraries use either of the two versions.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /datawell/1/jobs/runs/{id}/messages", s.Auth.Require(s.readRun))
	mux.HandleFunc("GET /datawell/1/jobs/{id}/schedule", s.Auth.Require(s.times))
	s.pageRoutes(mux)
	for _, base := range []string{"/api/2.1/jobs/", "/api/2.2/jobs/"} {
		for _, op := range []string{"run-now", "runs/cancel", "runs/cancel-all", "runs/repair", "runs/delete"} {
			mux.HandleFunc("POST "+base+op, s.Auth.Require(s.changeRun))
		}
		for _, op := range []string{"get", "get-output", "list", "export"} {
			mux.HandleFunc("GET "+base+"runs/"+op, s.Auth.Require(s.readRun))
		}
		mux.HandleFunc("POST "+base+"runs/submit", s.Auth.Require(s.create))
		mux.HandleFunc("POST "+base+"create", s.Auth.Require(s.create))
		mux.HandleFunc("GET "+base+"get", s.Auth.Require(s.get))
		mux.HandleFunc("GET "+base+"list", s.Auth.Require(s.list))
		mux.HandleFunc("POST "+base+"update", s.Auth.Require(s.update))
		mux.HandleFunc("POST "+base+"reset", s.Auth.Require(s.reset))
		mux.HandleFunc("POST "+base+"delete", s.Auth.Require(s.remove))
	}
}

type job struct {
	ID               int64
	Settings         settings
	RunAs            int64
	Account, Creator string // names
	Service          bool   // whether RunAs is a service account
	Created, Changed time.Time
	Next             *time.Time // when it starts by itself
}

const selectJobs = `SELECT j.job_id, j.settings, j.run_as, coalesce(a.email::text, a.application_id::text, ''), coalesce(c.email::text, c.application_id::text, ''),
	a.application_id IS NOT NULL, j.created_at, j.changed_at, j.next_at FROM jobs j JOIN users a ON a.user_id = j.run_as JOIN users c ON c.user_id = j.creator WHERE `

func read(ctx context.Context, db access.Querier, where string, args ...any) ([]job, error) {
	rows, err := db.Query(ctx, selectJobs+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (j job, err error) {
		var raw []byte
		if err := row.Scan(&j.ID, &raw, &j.RunAs, &j.Account, &j.Creator, &j.Service, &j.Created, &j.Changed, &j.Next); err != nil {
			return j, err
		}
		return j, json.Unmarshal(raw, &j.Settings)
	})
}

// one returns a job if the person has the level on it.
func one(ctx context.Context, db access.Querier, person, id int64, level access.Level) (job, error) {
	found, err := read(ctx, db, "NOT j.submitted AND j.job_id = $1", id)
	if err == nil && len(found) == 0 {
		err = httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	}
	if err != nil {
		return job{}, err
	}
	if err := access.Check(ctx, db, person, kind, strconv.FormatInt(id, 10), level); err != nil {
		return job{}, err
	}
	return found[0], nil
}

// answer is a job as the compatible API shows it, in a list or alone. It always says which
// account runs it.
func (j job) answer(list, tasks bool) map[string]any {
	s := j.Settings
	s.Format = "MULTI_TASK"
	if s.RunAs = (&runAs{UserName: j.Account}); j.Service {
		s.RunAs = &runAs{ServicePrincipalName: j.Account}
	}
	if !tasks {
		s.Tasks, s.JobClusters = nil, nil
	}
	out := map[string]any{"job_id": j.ID, "created_time": j.Created.UnixMilli(), "creator_user_name": j.Creator, "settings": s}
	if t := s.Trigger; t != nil {
		state := map[string]any{"pause_status": t.Pause}
		if j.Next != nil {
			state["periodic"] = map[string]any{"next_run_time": j.Next.UnixMilli()}
		}
		out["trigger_details"] = []any{map[string]any{"state": state}}
	}
	if !list {
		out["run_as_user_name"] = j.Account
	}
	return out
}

func number(q url.Values, name string) (n int64, err error) {
	if v := q.Get(name); v != "" {
		if n, err = strconv.ParseInt(v, 10, 64); err != nil || n < 0 {
			return 0, bad("%s must be a whole number that isn't negative.", name)
		}
	}
	return n, nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id, err := number(r.URL.Query(), "job_id")
	if err != nil {
		return err
	}
	var j job
	// In one snapshot, so that nobody reads what was saved after they lost the right to it.
	if err := pgx.BeginTxFunc(r.Context(), s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		j, err = one(r.Context(), tx, u.ID, id, view)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, j.answer(false, true))
	return nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	limit, err := number(q, "limit")
	if err != nil {
		return err
	}
	if limit == 0 {
		limit = 20
	}
	limit = min(limit, 100)
	from := "offset"
	if q.Get("page_token") != "" { // as next_page_token gave it
		from = "page_token"
	}
	start, err := number(q, from)
	if err != nil {
		return err
	}
	found, err := read(r.Context(), s.DB, `NOT j.submitted AND ($2 = '' OR lower(j.name) = lower($2)) AND access_rank($1, 'jobs', j.job_id::text) > 0
		ORDER BY j.job_id DESC LIMIT $3 OFFSET $4`, u.ID, q.Get("name"), limit+1, start)
	if err != nil {
		return err
	}
	more := len(found) > int(limit)
	if more {
		found = found[:limit]
	}
	jobs := make([]map[string]any, len(found))
	for i, j := range found {
		jobs[i] = j.answer(true, q.Get("expand_tasks") == "true")
	}
	out := map[string]any{"jobs": jobs, "has_more": more}
	if more {
		out["next_page_token"] = strconv.FormatInt(start+limit, 10)
	}
	if start > 0 {
		out["prev_page_token"] = strconv.FormatInt(max(start-limit, 0), 10)
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	var in struct {
		settings
		Access []compatible.IamAccessControlRequest `json:"access_control_list"`
	}
	submit := strings.HasSuffix(r.URL.Path, "/runs/submit")
	var token *string
	if submit {
		var request struct {
			EmailNotifications   *emails                              `json:"email_notifications"`
			WebhookNotifications *webhooks                            `json:"webhook_notifications"`
			NotificationSettings *quiet                               `json:"notification_settings"`
			Name                 string                               `json:"run_name"`
			Tasks                []task                               `json:"tasks"`
			RunAs                *runAs                               `json:"run_as"`
			Queue                *queue                               `json:"queue"`
			Health               *health                              `json:"health"`
			Token                *string                              `json:"idempotency_token"`
			Access               []compatible.IamAccessControlRequest `json:"access_control_list"`
		}
		if err := strict(raw, &request); err != nil {
			return err
		}
		in.settings = settings{
			Name: request.Name, Tasks: request.Tasks, RunAs: request.RunAs, Queue: request.Queue, Health: request.Health,
			EmailNotifications: request.EmailNotifications, WebhookNotifications: request.WebhookNotifications,
			NotificationSettings: request.NotificationSettings,
		}
		in.Access, token = request.Access, request.Token
	} else if err := strict(raw, &in); err != nil {
		return err
	}
	if err := in.check(); err != nil {
		return err
	}
	var id int64
	if err := s.change(ctx, u, func(tx pgx.Tx) error {
		if token != nil {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('job tokens of ' || $1::bigint, 0))", u.ID); err != nil {
				return err
			}
			var submitted bool
			err := tx.QueryRow(ctx, "SELECT run_id,submitted FROM job_tokens WHERE caller=$1 AND token=$2", u.ID, *token).Scan(&id, &submitted)
			if err == nil && !submitted {
				return bad("This idempotency_token belongs to another job.")
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		account, err := choose(ctx, tx, u, in.RunAs, u.ID)
		if err != nil {
			return err
		}
		if may, err := decides(ctx, tx, u.ID, account); err != nil {
			return err
		} else if !may {
			return onlyAdministrators
		}
		in.RunAs = nil
		if err := tell(ctx, tx, in.settings); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "INSERT INTO jobs (name, settings, run_as, creator,submitted) VALUES ($1, $2, $3, $4,$5) RETURNING job_id", in.Name, text(in.settings), account, u.ID, submit).Scan(&id); err != nil {
			return err
		}
		if err := plan(ctx, tx, id, in.settings); err != nil {
			return err
		}
		if err := access.New(ctx, tx, kind, strconv.FormatInt(id, 10), u.ID, in.Access); err != nil {
			return err
		}
		if err := confirm(ctx, tx, id, account, in.settings, true, nil); err != nil {
			return err
		}
		if submit {
			// An ACL can give ownership to someone else. The submitter keeps access.
			if _, err := tx.Exec(ctx, `INSERT INTO object_grants(kind,id,level,user_id)
 VALUES ('jobs',$1,'CAN_MANAGE',$2) ON CONFLICT DO NOTHING`, strconv.FormatInt(id, 10), u.ID); err != nil {
				return err
			}
			id, err = (inputs{Job: id, Token: token}).admit(ctx, tx, job{ID: id, Settings: in.settings, RunAs: account}, u.ID, nil)
			if err == nil && token != nil {
				_, err = tx.Exec(ctx, "UPDATE job_tokens SET submitted=true WHERE run_id=$1", id)
			}
		}
		return err
	}); err != nil {
		return err
	}
	key := "job_id"
	if submit {
		key = "run_id"
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{key: id})
	return nil
}

// change runs do in a transaction that the history can name u for.
func (s *Service) change(ctx context.Context, u auth.User, do func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		// Notebooks can't move or change hands until this is done.
		if err := access.LockWorkspace(ctx, tx, false); err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRow(ctx, "SELECT active AND NOT removed FROM users WHERE user_id = $1 FOR SHARE", u.ID).Scan(&active); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !active {
			return httpapi.Fail(http.StatusForbidden, "Your account was turned off.")
		}
		return do(tx)
	})
}

// edit changes one job while nobody else does.
func (s *Service) edit(ctx context.Context, u auth.User, id int64, do func(tx pgx.Tx, j job) error) error {
	return s.change(ctx, u, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind = $1 AND id = $2 FOR UPDATE", kind, strconv.FormatInt(id, 10)); err != nil {
			return err
		}
		// Before its runs, as everywhere.
		if _, err := tx.Exec(ctx, "SELECT FROM jobs WHERE job_id = $1 FOR UPDATE", id); err != nil {
			return err
		}
		j, err := one(ctx, tx, u.ID, id, manage)
		if err != nil {
			return err
		}
		return do(tx, j)
	})
}

// choose finds the account that a job is to run as. Nobody can choose another person,
// and only administrators a service account other than the job's own. usual is the
// account if the request doesn't name one.
func choose(ctx context.Context, tx pgx.Tx, u auth.User, asked *runAs, usual int64) (account int64, err error) {
	if asked == nil {
		return usual, nil
	}
	if (asked.UserName == "") == (asked.ServicePrincipalName == "") {
		return 0, bad("run_as needs either user_name or service_principal_name.")
	}
	var service, active, administrator bool
	if err := tx.QueryRow(ctx, "SELECT active AND administrator FROM users WHERE user_id = $1", u.ID).Scan(&administrator); err != nil {
		return 0, err
	}
	err = tx.QueryRow(ctx, `SELECT user_id, application_id IS NOT NULL, active FROM users WHERE NOT removed AND CASE WHEN $1 <> '' THEN email_matches(email, $1) ELSE application_id::text = lower($2) END FOR SHARE`,
		asked.UserName, asked.ServicePrincipalName).Scan(&account, &service, &active)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	switch {
	case err == nil && (account == usual || account == u.ID):
		return account, nil
	case asked.UserName != "": // whether that person exists is nobody's business
		return 0, httpapi.Fail(http.StatusForbidden, "A job can't run as another person. Use yourself or a service account as run_as.")
	case !administrator:
		return 0, onlyAdministrators
	case err != nil || !service || !active:
		return 0, bad("There is no service account with this service_principal_name that is turned on.")
	}
	return account, nil
}

// decides says whether someone may change what a job with this account does: that person,
// or an administrator if it is a service account.
func decides(ctx context.Context, db access.Querier, person, account int64) (ok bool, err error) {
	return ok, db.QueryRow(ctx, `SELECT CASE WHEN a.application_id IS NULL THEN a.user_id = p.user_id ELSE p.active AND p.administrator END
		FROM users a, users p WHERE a.user_id = $2 AND p.user_id = $1`, person, account).Scan(&ok)
}

var onlyAdministrators = httpapi.Fail(http.StatusForbidden, "Only administrators can let a job run as a service account.")

// tell checks who is to hear of the job.
func tell(ctx context.Context, tx pgx.Tx, s settings) error {
	for _, to := range s.told() {
		if err := notifications.Check(ctx, tx, to); err != nil {
			return err
		}
	}
	return nil
}

// save gives a job new settings. whole says that they came complete, which taking over needs.
// keep is for confirm.
func (s *Service) save(ctx context.Context, tx pgx.Tx, u auth.User, j job, next settings, whole bool, keep map[string]string) error {
	if err := next.check(); err != nil {
		return err
	}
	account, err := choose(ctx, tx, u, next.RunAs, j.RunAs)
	if err != nil {
		return err
	}
	next.RunAs = nil
	moves, changes := account != j.RunAs, next.work() != j.Settings.work()
	if moves && !whole {
		return bad("To let a job run as another account, send all of its settings with jobs/reset. That way, whoever takes it over confirms what it does.")
	}
	may, err := decides(ctx, tx, u.ID, account)
	if err != nil {
		return err
	}
	if (moves || changes) && !may {
		return httpapi.Fail(http.StatusForbidden, "Only the account that this job runs as can change what it does, or an administrator if that is a service account. "+
			"You can change its name, description, tags, schedule, messages and access, or take it over by sending all of its settings with yourself as run_as.")
	}
	if moves || text(next.told()) != text(j.Settings.told()) {
		if err := tell(ctx, tx, next); err != nil {
			return err
		}
	}
	if account != j.RunAs {
		if _, err := tx.Exec(ctx, "UPDATE job_runs SET cancelled=true WHERE job_id=$1 AND ended IS NULL", j.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE jobs SET name = $2, settings = $3, taken_over = CASE WHEN run_as <> $4 THEN now() ELSE taken_over END, run_as = $4, changed_at = now() WHERE job_id = $1", j.ID, next.Name, text(next), account); err != nil {
		return err
	}
	// Only then, so that other changes don't delay a job.
	if text([]any{next.Schedule, next.Trigger}) != text([]any{j.Settings.Schedule, j.Settings.Trigger}) {
		if err := plan(ctx, tx, j.ID, next); err != nil {
			return err
		}
	}
	if !may {
		return nil
	}
	return confirm(ctx, tx, j.ID, account, next, moves || changes, keep)
}

func (s *Service) reset(w http.ResponseWriter, r *http.Request, u auth.User) error {
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	var in struct {
		ID       int64     `json:"job_id"`
		Settings *settings `json:"new_settings"`
	}
	if err := strict(raw, &in); err != nil {
		return err
	}
	if err := s.edit(r.Context(), u, in.ID, func(tx pgx.Tx, j job) error {
		if in.Settings == nil {
			return bad("new_settings is missing.")
		}
		return s.save(r.Context(), tx, u, j, *in.Settings, true, nil)
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, u auth.User) error {
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	var in struct {
		ID       int64                      `json:"job_id"`
		Settings map[string]json.RawMessage `json:"new_settings"`
		Remove   []string                   `json:"fields_to_remove"`
	}
	if err := strict(raw, &in); err != nil {
		return err
	}
	if slices.Contains(in.Remove, "run_as") {
		return bad("run_as can't be removed. Name another account with jobs/reset.")
	}
	if err := s.edit(r.Context(), u, in.ID, func(tx pgx.Tx, j job) error {
		next, err := merge(j.Settings, in.Settings, in.Remove)
		if err != nil {
			return err
		}
		return s.save(r.Context(), tx, u, j, next, false, nil)
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	var in compatible.JobsDeleteJSONRequestBody
	if err := strict(raw, &in); err != nil {
		return err
	}
	if err := s.edit(ctx, u, in.JobId, func(tx pgx.Tx, j job) error {
		if _, err := tx.Exec(ctx, "DELETE FROM jobs WHERE job_id = $1", j.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM objects WHERE kind = $1 AND id = $2", kind, strconv.FormatInt(j.ID, 10))
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, struct{}{})
	return nil
}

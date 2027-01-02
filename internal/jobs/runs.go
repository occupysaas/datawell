package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

type inputs struct {
	Job        int64             `json:"job_id"`
	Token      *string           `json:"idempotency_token,omitempty"`
	Parameters map[string]string `json:"job_parameters,omitempty"`
	Notebook   map[string]string `json:"notebook_params,omitempty"`
}

func (in inputs) check(s settings) error {
	known := func(name string) bool {
		return slices.ContainsFunc(s.Parameters, func(p parameter) bool { return p.Name == name })
	}
	for k, v := range in.Parameters {
		if !known(k) {
			return bad("There is no job parameter %s.", k)
		}
		if strings.ContainsRune(v, 0) {
			return bad("A parameter contains a character that can't be stored.")
		}
	}
	for k, v := range in.Notebook {
		if strings.ContainsRune(k+v, 0) {
			return bad("A parameter contains a character that can't be stored.")
		}
		if why := unknownIn(v, known); why != "" {
			return bad("%s", why)
		}
	}

	for _, t := range s.Tasks {
		if err := t.checkPackages(); err != nil {
			return bad("%s", err)
		}
	}
	return nil
}

var missingRun = httpapi.Fail(404, "There is no such run, or you may not see it.")

const starter = compatible.IamPermissionLevel("CAN_MANAGE_RUN")

func (s *Service) changeRun(w http.ResponseWriter, r *http.Request, u auth.User) error {
	raw, err := httpapi.Read[json.RawMessage](w, r)
	if err != nil {
		return err
	}
	op := path.Base(r.URL.Path)
	ctx := r.Context()
	var in inputs
	var repair repairRequest
	var single struct {
		ID int64 `json:"run_id"`
	}
	var all struct {
		Job    int64 `json:"job_id"`
		Queued bool  `json:"all_queued_runs"`
	}
	switch op {
	case "repair":
		err = strict(raw, &repair)
		single.ID = repair.ID
	case "run-now":
		err = strict(raw, &in)
	case "cancel-all":
		err = strict(raw, &all)
		in.Job = all.Job
	default:
		err = strict(raw, &single)
	}
	if err != nil {
		return err
	}
	out := map[string]any{}
	// A concurrent admission can win the token or the last free place
	// after this snapshot was taken. In that case read everything again.
	for {
		err = pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
			level := starter
			if op == "delete" {
				level = manage
			}
			if op == "repair" || op == "delete" || op == "cancel" {
				if err := tx.QueryRow(ctx, "SELECT job_id FROM job_runs WHERE id=$1", single.ID).Scan(&in.Job); err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						return missingRun
					}
					return err
				}
			}
			if _, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind='jobs' AND id=$1 FOR UPDATE", strconv.FormatInt(in.Job, 10)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "SELECT FROM jobs WHERE job_id=$1 FOR UPDATE", in.Job); err != nil {
				return err
			}
			var j job
			var err error
			if single.ID != 0 {
				err = access.Check(ctx, tx, u.ID, kind, strconv.FormatInt(in.Job, 10), level)
			} else {
				j, err = one(ctx, tx, u.ID, in.Job, level)
			}
			if hidden := (*httpapi.Error)(nil); single.ID != 0 && errors.As(err, &hidden) && hidden.Status == 404 {
				return missingRun // as if there were no such run
			}
			if err != nil {
				return err
			}
			switch op {
			case "repair":
				return repair.apply(ctx, tx, in.Job, u.ID, out)
			case "run-now":
				if in.Token != nil {
					if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('job tokens of ' || $1::bigint, 0))", u.ID); err != nil {
						return err
					}
				}
				id, err := in.admit(ctx, tx, j, u.ID, nil)
				out["run_id"] = id
				return err
			case "delete":
				tag, err := tx.Exec(ctx, "DELETE FROM job_runs WHERE id=$1 AND ended IS NOT NULL", single.ID)
				if err == nil && tag.RowsAffected() == 0 {
					return bad("Only a finished run can be deleted.")
				}
				return err
			case "cancel-all":
				_, err = tx.Exec(ctx, "UPDATE job_runs SET cancelled=true WHERE job_id=$1 AND ended IS NULL AND ($2 OR phase<>'WAITING')", j.ID, all.Queued)
			default:
				_, err = tx.Exec(ctx, "UPDATE job_runs SET cancelled=true WHERE id=$1 AND ended IS NULL", single.ID)
			}
			return err
		})
		var conflict *pgconn.PgError
		if !errors.As(err, &conflict) || (conflict.Code != "40001" && !(conflict.Code == "23505" && conflict.ConstraintName == "job_tokens_pkey")) {
			break
		}
	}
	if err == nil {
		httpapi.JSON(w, 200, out)
	}
	return err
}

// full says whether a run has to wait: for those that are active, and for those that
// waited before it.
func full(ctx context.Context, tx pgx.Tx, j job, run int64) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, "SELECT count(*) FROM job_runs WHERE job_id=$1 AND ended IS NULL AND (phase<>'WAITING' OR id<$2)", j.ID, run).Scan(&n)
	return n >= *j.Settings.MaxConcurrentRuns, err
}

// admit makes a run. due is when its schedule wanted it, or nil if someone starts it.
func (in inputs) admit(ctx context.Context, tx pgx.Tx, j job, caller int64, due *time.Time) (int64, error) {
	var id, previous int64
	if in.Token != nil {
		if utf8.RuneCountInString(*in.Token) > 64 {
			return 0, bad("idempotency_token allows up to 64 characters.")
		}
		err := tx.QueryRow(ctx, "SELECT run_id,job_id FROM job_tokens WHERE caller=$1 AND token=$2", caller, *in.Token).Scan(&id, &previous)
		if err == nil {
			if previous != j.ID {
				return 0, bad("This idempotency_token belongs to another job.")
			}
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
	}
	if err := in.check(j.Settings); err != nil {
		return 0, err
	}
	busy, err := full(ctx, tx, j, math.MaxInt64)
	if err != nil {
		return 0, err
	}
	phase := "QUEUED"
	if busy {
		phase = "WAITING"
	}
	wait := j.Settings.Queue != nil && j.Settings.Queue.Enabled
	var cause *string
	if due != nil {
		if j.Settings.Schedule != nil {
			cause = new(text(j.Settings.Schedule))
		}
		if busy && wait { // One is enough. Otherwise a slow job would pile them up.
			if err := tx.QueryRow(ctx, "SELECT NOT EXISTS(SELECT FROM job_runs WHERE job_id=$1 AND ended IS NULL AND phase='WAITING' AND due_at IS NOT NULL)", j.ID).Scan(&wait); err != nil {
				return 0, err
			}
		}
	}
	token := in.Token
	in.Token = nil
	if err = tx.QueryRow(ctx, "INSERT INTO job_runs(job_id,account,inputs,phase,due_at,schedule) VALUES($1,$2,$3,$4,$5,$6) RETURNING id", j.ID, j.RunAs, text(in), phase, due, cause).Scan(&id); err != nil {
		return 0, err
	}
	if token != nil {
		if _, err = tx.Exec(ctx, "INSERT INTO job_tokens(caller,token,job_id,run_id) VALUES($1,$2,$3,$4)", caller, *token, j.ID, id); err != nil {
			return 0, err
		}
	}
	if busy && !wait {
		err = finish(ctx, tx, id, "", 0, "MAXIMUM_CONCURRENT_RUNS_REACHED", "The job already has as many runs as it allows.")
	}
	return id, err
}

// finish records every terminal transition under the same lock as its consequences.
func finish(ctx context.Context, tx pgx.Tx, id int64, holder string, step int64, result, message string) error {
	return endAttempt(ctx, tx, id, holder, step, result, message, false)
}

func endAttempt(ctx context.Context, tx pgx.Tx, id int64, holder string, step int64, result, message string, again bool) error {
	// It may have passed its limit since anyone looked.
	tag, err := tx.Exec(ctx, "SELECT FROM job_runs WHERE id=$1 AND holder=$2 FOR UPDATE", id, holder)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := warn(ctx, tx, id, step); err != nil {
		return err
	}
	phase := "TERMINATED"
	switch result {
	case "MAXIMUM_CONCURRENT_RUNS_REACHED", "EXCLUDED", "UPSTREAM_FAILED", "UPSTREAM_CANCELED":
		phase = "SKIPPED"
	}
	if step != 0 {
		tag, err := tx.Exec(ctx, `UPDATE job_steps SET phase=$3,result=$4,message=$5,ended=now() WHERE run_id=$1 AND id=$6 AND ended IS NULL AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2 FOR UPDATE)`, id, holder, phase, result, message, step)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
	} else {
		tag, err := tx.Exec(ctx, "UPDATE job_runs SET phase=$3,result=$4,message=$5,ended=now() WHERE id=$1 AND holder=$2 AND ended IS NULL", id, holder, phase, result, message)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err = tx.Exec(ctx, "UPDATE job_tokens SET ended=now() WHERE run_id=$1", id); err != nil {
			return err
		}
	}
	return notify(ctx, tx, id, step, result, again, nil)
}

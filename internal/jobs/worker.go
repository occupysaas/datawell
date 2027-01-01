package jobs

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/notebooks"
	"github.com/occupysaas/datawell/internal/workspace"
)

type run struct {
	*notebooks.Service
	id, account int64
	holder      string
	inputs
	config settings
	size   string
}

func Tidy(ctx context.Context, s *notebooks.Service) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM job_tokens t WHERE ended<now()-interval '60 days' OR ended IS NULL AND NOT EXISTS(SELECT FROM job_runs WHERE id=t.run_id);
 DELETE FROM job_runs WHERE ended<now()-interval '60 days';
 WITH oldest AS (SELECT step,cell,sum(octet_length(data::text)) OVER(PARTITION BY job_id ORDER BY o.created DESC,step DESC,cell DESC) AS bytes
 FROM job_results o JOIN job_steps t ON t.id=o.step JOIN job_runs r ON r.id=t.run_id)
 DELETE FROM job_results o USING oldest a WHERE a.step=o.step AND a.cell=o.cell AND a.bytes>524288000`)
	return err
}

// Run looks for new work and holders that stopped answering.
func Run(ctx context.Context, s *notebooks.Service) {
	var workers sync.WaitGroup
	defer workers.Wait()
	var next time.Time
	for ctx.Err() == nil {
		if time.Now().After(next) {
			if err := Tidy(ctx, s); err != nil {
				slog.Error("tidying job runs", "error", err)
			}
			next = time.Now().Add(time.Hour)
		}
		rows, err := s.DB.Query(ctx, `SELECT r.id FROM job_runs r JOIN jobs j USING(job_id)
 WHERE r.ended IS NULL AND (heartbeat IS NULL OR heartbeat<now()-interval '1 minute')
 AND (phase<>'WAITING' OR cancelled OR started<now()-interval '48 hours' OR
 (SELECT count(*) FROM job_runs a WHERE a.job_id=r.job_id AND a.ended IS NULL AND a.phase<>'WAITING') < coalesce((j.settings->>'max_concurrent_runs')::int,1))
 ORDER BY r.id`)
		if err == nil {
			var ids []int64
			ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
			for _, id := range ids {
				workers.Go(func() {
					if err := Hold(ctx, s, id); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, pgx.ErrNoRows) {
						slog.Error("holding a job run", "id", id, "error", err)
					}
				})
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Error("looking for job runs", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// Claim and snapshot together. A serialization conflict leaves this run
// available for the next pass, with a fresh count of concurrent runs.
func (r *run) claim(ctx context.Context) (bool, error) {
	ok := false
	err := pgx.BeginTxFunc(ctx, r.DB, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(tx pgx.Tx) error {
		jobs, err := read(ctx, tx, "j.job_id=(SELECT job_id FROM job_runs WHERE id=$1) FOR UPDATE OF j", r.id)
		if err != nil || len(jobs) == 0 {
			return err
		}
		j := jobs[0]
		var phase string
		var expired, cancelled, saved bool
		err = tx.QueryRow(ctx, `SELECT phase,started<now()-interval '48 hours',cancelled,account,inputs,settings IS NOT NULL,coalesce(settings,'{}'::json)
 FROM job_runs WHERE id=$1 AND ended IS NULL AND (heartbeat IS NULL OR heartbeat<now()-interval '1 minute') FOR UPDATE`, r.id).Scan(&phase, &expired, &cancelled, &r.account, &r.inputs, &saved, &r.config)
		if err != nil {
			return err
		}
		if phase == "WAITING" && !expired && !cancelled {
			busy, err := full(ctx, tx, j, r.id)
			if err != nil || busy {
				return err
			}
			var later bool // the one before it starts first, also if there is room for both
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM job_runs WHERE job_id=$1 AND ended IS NULL AND phase='WAITING' AND id<$2)", j.ID, r.id).Scan(&later); err != nil || later {
				return err
			}
		}
		if _, err = tx.Exec(ctx, "UPDATE job_runs SET holder=$2,heartbeat=now() WHERE id=$1", r.id, r.holder); err != nil {
			return err
		}
		if !saved {
			if cancelled || j.RunAs != r.account {
				return finish(ctx, tx, r.id, r.holder, 0, "CANCELED", "The run was cancelled.")
			}
			if expired && phase == "WAITING" {
				return finish(ctx, tx, r.id, r.holder, 0, "MAXIMUM_CONCURRENT_RUNS_REACHED", "The run waited for 48 hours.")
			}
			r.config = j.Settings
			// The savepoint discards partial copies if a later notebook isn't confirmed.
			err = pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error { return r.copySources(ctx, inner) })
			var known *httpapi.Error
			if errors.As(err, &known) {
				return finish(ctx, tx, r.id, r.holder, 0, "FAILED", known.Message)
			}
			if err != nil {
				return err
			}
		}
		ok = true
		_, err = tx.Exec(ctx, "UPDATE job_runs SET phase='RUNNING',heartbeat=clock_timestamp(),settings=$3 WHERE id=$1 AND holder=$2", r.id, r.holder, text(r.config))
		return err
	})
	if conflict := (*pgconn.PgError)(nil); errors.As(err, &conflict) && conflict.Code == "40001" {
		return false, nil
	}
	return ok && err == nil, err
}

// patiently tries again while the database doesn't answer, as long as nobody else can
// have taken the run over.
func patiently(ctx context.Context, do func(ctx context.Context) error) error {
	ctx, stop := context.WithTimeout(ctx, notebooks.Patience-10*time.Second)
	defer stop()
	for {
		err := do(ctx)
		var refused *httpapi.Error
		var said *pgconn.PgError
		switch {
		case err == nil, ctx.Err() != nil, errors.Is(err, context.Canceled), errors.Is(err, pgx.ErrNoRows), errors.As(err, &refused):
			return err
		case errors.As(err, &said) && !slices.Contains([]string{"08", "40", "53", "57"}, said.Code[:2]):
			return err // it did answer
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

func (r *run) copySources(ctx context.Context, tx pgx.Tx) error {
	var active bool
	if err := tx.QueryRow(ctx, "SELECT active AND NOT removed FROM users WHERE user_id=$1", r.account).Scan(&active); err != nil {
		return err
	}
	if !active {
		return bad("The account that runs the job is turned off.")
	}
	if err := r.inputs.check(r.config); err != nil {
		return err
	}
	for _, t := range r.config.Tasks {
		src, err := workspace.Source(ctx, tx, r.account, t.Notebook.Path)
		if err != nil {
			return err
		}
		if src.Kind != "notebooks" || (src.Language != "PYTHON" && src.Language != "SQL") {
			return bad("Can't run %s as a notebook.", t.Notebook.Path)
		}
		var confirmed bool
		var by string
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM job_sources s
 WHERE s.job_id=$1 AND s.task_key=$2 AND s.object_id=$3::bigint::text AND (s.version=$4 OR s.content_hash=(SELECT content_hash FROM workspace_versions WHERE object_id=$3 AND version=$4))),
 coalesce((SELECT coalesce(email::text,application_id::text,display_name) FROM users WHERE user_id=$5),'an unknown author')`, r.Job, t.Key, src.ID, src.Version, src.SavedBy).Scan(&confirmed, &by)
		if err != nil {
			return err
		}
		if !confirmed {
			// Another notebook may have been moved there, with an older version by this account.
			var same bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM job_sources WHERE job_id=$1 AND task_key=$2 AND kind='notebooks' AND object_id=$3::bigint::text)", r.Job, t.Key, src.ID).Scan(&same); err != nil {
				return err
			}
			if !same {
				return bad("%s isn't the notebook that was there when the job was saved. Save the job again to confirm it.", t.Notebook.Path)
			}
			allowed, err := decides(ctx, tx, src.SavedBy, r.account)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if !allowed {
				return bad("%s was changed by %s. Save the job again to confirm it.", t.Notebook.Path, by)
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO job_steps(run_id,key,object_id,version,language,content) SELECT id,$3,$4,$5,$6,$7 FROM job_runs WHERE id=$1 AND holder=$2`, r.id, r.holder, t.Key, strconv.FormatInt(src.ID, 10), src.Version, src.Language, src.Content)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *run) allowed(ctx context.Context, db access.Querier, t task, object string) error {
	if err := access.Check(ctx, db, r.account, "notebooks", object, compatible.IamPermissionLevelCANRUN); err != nil {
		return err
	}
	if t.ExistingCluster != "" {
		return compute.MayRunCode(ctx, db, r.account, t.ExistingCluster)
	}
	return compute.MayCreate(ctx, db, r.account)
}

func (r *run) parameters(t task) map[string]string {
	values := map[string]string{}
	for _, p := range r.config.Parameters {
		values[p.Name] = p.Default
	}
	maps.Copy(values, r.Parameters)
	out := map[string]string{}
	maps.Copy(out, t.Notebook.Parameters)
	maps.Copy(out, r.Notebook)
	for k, v := range out {
		out[k] = filledIn.ReplaceAllStringFunc(v, func(m string) string {
			key := m[2 : len(m)-2]
			switch key {
			case "job.id":
				return strconv.FormatInt(r.Job, 10)
			case "job.run_id":
				return strconv.FormatInt(r.id, 10)
			case "task.name":
				return t.Key
			}
			return values[strings.TrimPrefix(key, "job.parameters.")]
		})
	}
	maps.Copy(out, values)
	return out
}

// Hold takes one available run and waits for its tasks.
func Hold(parent context.Context, s *notebooks.Service, id int64) error {
	r := &run{Service: s, id: id, holder: rand.Text()}

	ok, err := r.claim(parent)
	if err != nil || !ok {
		return err
	}
	ctx, stop := context.WithCancel(parent)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer stop()
	workers.Go(func() { r.watch(ctx, stop) })
	for _, t := range r.config.Tasks {
		spec := t.NewCluster
		for _, c := range r.config.JobClusters {
			if c.Key == t.JobCluster {
				spec = c.NewCluster
			}
		}
		if spec != nil {
			r.size, err = compute.ForRun(spec)
			if err != nil {
				return err
			}
			break
		}
	}
	if r.size == "" {
		r.size = "small"
	}
	if err = r.Compute.EndJob(ctx, r.id, r.holder); err != nil {
		return err
	}
	recovering := true
	// If the answer to a commit is lost, a step is STARTING and nobody has started it.
	launched := map[int64]bool{}
	wake := make(chan struct{}, 4)
	for {
		var start []step
		var result string
		var again bool // while some steps of an earlier holder aren't settled
		err = patiently(ctx, func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
				start, result, again = nil, "", recovering
				var cancelled bool
				if err := tx.QueryRow(ctx, "SELECT cancelled FROM job_runs WHERE id=$1 AND holder=$2 AND ended IS NULL FOR UPDATE", r.id, r.holder).Scan(&cancelled); err != nil {
					return err
				}
				items, err := steps(ctx, tx, r.id)
				if err != nil {
					return err
				}
				if again {
					for i, t := range items {
						// No code could have reached Python before RUNNING.
						if t.Phase == "STARTING" {
							if _, err = tx.Exec(ctx, "UPDATE job_steps SET phase='PENDING' WHERE id=$3 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2)", r.id, r.holder, t.ID); err != nil {
								return err
							}
							items[i].Phase = "PENDING"
						}
						if t.Phase == "RUNNING" {
							if _, err = tx.Exec(ctx, "UPDATE job_steps SET uncertain=true WHERE id=$3 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2)", r.id, r.holder, t.ID); err != nil {
								return err
							}
							if err = finish(ctx, tx, r.id, r.holder, t.ID, "FAILED", "The server lost contact. Nobody knows how far this task got."); err != nil {
								return err
							}
							return nil
						}
					}
					again = false
				}
				states := map[string]string{}
				blocked := map[string]bool{}
				parents := map[string]bool{}
				running, left := 0, 0
				for i, t := range items {
					d := r.config.Tasks[i]
					for _, p := range d.DependsOn {
						parents[p.Key] = true
					}
					states[t.Key] = t.Result
					if t.Uncertain && d.ExistingCluster != "" {
						blocked[d.ExistingCluster] = true
					}
					if t.Phase == "RUNNING" || t.Phase == "STARTING" {
						running++
						if !launched[t.ID] {
							start = append(start, t)
						}
					}
					if t.Ended == nil {
						left++
					}
				}
				if left == 0 {
					result = "SUCCESS"
					failed, leaves := false, true
					for _, t := range items {
						failed = failed || t.Result == "FAILED"
						if !parents[t.Key] && t.Result != "SUCCESS" {
							leaves = false
						}
					}
					if failed {
						result = "FAILED"
						if leaves {
							result = "SUCCESS_WITH_FAILURES"
						}
					}
					if cancelled {
						result = "CANCELED"
					}
					return nil
				}
				for i, t := range items {
					if t.Phase != "PENDING" {
						continue
					}
					d := r.config.Tasks[i]
					var before []string
					reason := "EXCLUDED"
					for _, p := range d.DependsOn {
						v := states[p.Key]
						if v == "" {
							break
						}
						before = append(before, v)
						if v == "CANCELED" || v == "UPSTREAM_CANCELED" {
							reason = "UPSTREAM_CANCELED"
						} else if reason == "EXCLUDED" && (v == "FAILED" || v == "TIMEDOUT" || v == "UPSTREAM_FAILED") {
							reason = "UPSTREAM_FAILED"
						}
					}
					result, message := "", ""
					switch {
					case cancelled:
						result = "CANCELED"
					case len(before) != len(d.DependsOn):
						continue
					case !condition(d.RunIf, before):
						result = reason
					case blocked[d.ExistingCluster]:
						result, message = "FAILED", "A previous session in this cluster may still be running."
					case running >= 4:
						continue
					default:
						if err = r.allowed(ctx, tx, d, t.Object); err != nil {
							var e *httpapi.Error
							if !errors.As(err, &e) {
								return err
							}
							result, message = "FAILED", e.Message
						}
					}
					if result != "" {
						if err = finish(ctx, tx, r.id, r.holder, t.ID, result, message); err != nil {
							return err
						}
						continue
					}
					if _, err = tx.Exec(ctx, "UPDATE job_steps SET phase='STARTING' WHERE id=$3 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2)", r.id, r.holder, t.ID); err != nil {
						return err
					}
					start = append(start, t)
					running++
				}
				return nil
			})
		})
		if err != nil {
			return err
		}
		if result != "" {
			// The run is over when its environment is, so that nothing of it goes on unseen.
			if err := r.Compute.EndJob(ctx, r.id, r.holder); err != nil {
				return err
			}
			return patiently(ctx, func(ctx context.Context) error {
				return pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
					var cancelled bool
					if err := tx.QueryRow(ctx, "SELECT cancelled FROM job_runs WHERE id=$1 AND holder=$2 FOR UPDATE", r.id, r.holder).Scan(&cancelled); err != nil {
						return err
					}
					if cancelled {
						result = "CANCELED"
					}
					return finish(ctx, tx, r.id, r.holder, 0, result, "")
				})
			})
		}
		if recovering = again; recovering {
			continue
		}
		for _, t := range start {
			launched[t.ID] = true
			workers.Go(func() {
				if err := r.execute(ctx, t); err != nil {
					stop()
				}
				select {
				case wake <- struct{}{}:
				case <-ctx.Done():
				}
			})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-time.After(time.Second):
		}
	}
}

func (r *run) watch(ctx context.Context, stop context.CancelFunc) {
	defer stop()
	for {
		if err := patiently(ctx, func(ctx context.Context) error {
			tag, err := r.DB.Exec(ctx, "UPDATE job_runs SET heartbeat=now() WHERE id=$1 AND holder=$2 AND ended IS NULL", r.id, r.holder)
			if err == nil && tag.RowsAffected() != 1 {
				err = pgx.ErrNoRows
			}
			return err
		}); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (r *run) execute(ctx context.Context, t step) error {
	var d task
	for _, v := range r.config.Tasks {
		if v.Key == t.Key {
			d = v
			break
		}
	}
	in, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	check := func() error {
		return patiently(in, func(ctx context.Context) error {
			var cancelled bool
			if err := r.DB.QueryRow(ctx, "SELECT cancelled FROM job_runs WHERE id=$1 AND holder=$2 AND ended IS NULL", r.id, r.holder).Scan(&cancelled); err != nil {
				return err
			}
			if cancelled {
				return context.Canceled
			}
			return r.allowed(ctx, r.DB, d, t.Object)
		})
	}
	go func() {
		for {
			select {
			case <-in.Done():
				return
			case <-time.After(5 * time.Second):
				if err := check(); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	work := func() error {
		if err := check(); err != nil {
			return err
		}
		cluster, err := r.Compute.JobCluster(in, r.account, r.id, r.holder, d.ExistingCluster, r.size)
		if err != nil {
			return err
		}
		var content []byte
		var language string
		if err = r.DB.QueryRow(in, "SELECT content,language FROM job_steps WHERE id=$1", t.ID).Scan(&content, &language); err != nil {
			return err
		}
		if err = check(); err != nil {
			return err
		}
		tag, err := r.DB.Exec(in, `UPDATE job_steps SET phase='RUNNING',started=now() WHERE id=$3 AND phase='STARTING'
 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2 AND NOT cancelled AND ended IS NULL FOR UPDATE)`, r.id, r.holder, t.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return context.Canceled
		}
		return r.RunNotebook(in, r.account, cluster, language, content, r.parameters(d), func(cell int, out []notebooks.Output) error {
			// Not with in: what a cancelled step showed is kept too.
			return patiently(ctx, func(ctx context.Context) error {
				tag, err := r.DB.Exec(ctx, `INSERT INTO job_results(step,cell,data) SELECT $3,$4,$5 FROM job_runs WHERE id=$1 AND holder=$2 AND ended IS NULL FOR SHARE
 ON CONFLICT (step,cell) DO UPDATE SET data=excluded.data`, r.id, r.holder, t.ID, cell, text(out))
				if err == nil && tag.RowsAffected() != 1 {
					return context.Canceled
				}
				return err
			})
		})
	}
	err := work()
	if cause := context.Cause(in); cause != nil {
		err = cause
	}
	result, message := "SUCCESS", ""
	if err != nil {
		result, message = "FAILED", "The task could not run."
		var known *httpapi.Error
		if msg := notebooks.JobError(err); msg != "" {
			message = msg
		}
		if errors.As(err, &known) {
			message = known.Message
		}
		if errors.Is(err, context.Canceled) {
			result, message = "CANCELED", ""
		}
	}
	return patiently(ctx, func(ctx context.Context) error {
		return pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
			var cancelled bool
			if err := tx.QueryRow(ctx, "SELECT cancelled FROM job_runs WHERE id=$1 AND holder=$2 FOR UPDATE", r.id, r.holder).Scan(&cancelled); err != nil {
				return err
			}
			if cancelled {
				result, message = "CANCELED", ""
			}
			return finish(ctx, tx, r.id, r.holder, t.ID, result, message)
		})
	})
}

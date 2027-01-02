package jobs

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/notebooks"
	"github.com/occupysaas/datawell/internal/sql"
	"github.com/occupysaas/datawell/internal/workspace"
)

type run struct {
	*notebooks.Service
	id, account int64
	holder      string
	inputs
	repair   int64
	selected map[string]bool
	config   settings
	size     string
}

func Tidy(ctx context.Context, s *notebooks.Service) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM job_tokens t WHERE ended<now()-interval '60 days' OR ended IS NULL AND NOT EXISTS(SELECT FROM job_runs WHERE id=t.run_id);
 DELETE FROM job_runs WHERE ended<now()-interval '60 days';
 DELETE FROM job_message_failures WHERE happened_at<now()-interval '7 days';
 WITH gone AS (DELETE FROM jobs j WHERE submitted AND NOT EXISTS(SELECT FROM job_runs WHERE job_id=j.job_id) RETURNING job_id)
 DELETE FROM objects USING gone WHERE kind='jobs' AND id=gone.job_id::text;
 WITH oldest AS (SELECT step,cell,sum(octet_length(data::text)) OVER(PARTITION BY job_id ORDER BY o.created DESC,step DESC,cell DESC) AS bytes
 FROM job_results o JOIN job_steps t ON t.id=o.step JOIN job_runs r ON r.id=t.run_id)
 DELETE FROM job_results o USING oldest a WHERE a.step=o.step AND a.cell=o.cell AND a.bytes>524288000`)
	return err
}

// Run looks for new work and holders that stopped answering.
func Run(ctx context.Context, s *notebooks.Service) {
	var workers sync.WaitGroup
	defer workers.Wait()
	// Each in a loop of its own, so that none waits for another.
	for what, look := range map[string]func(context.Context, *pgxpool.Pool) error{"jobs that are due": Due, "late runs": Late} {
		workers.Go(func() {
			for ctx.Err() == nil {
				if err := look(ctx, s.DB); err != nil && ctx.Err() == nil {
					slog.Error("looking for "+what, "error", err)
				}
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
				}
			}
		})
	}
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
		err = tx.QueryRow(ctx, `SELECT repair,phase,started<now()-interval '48 hours',cancelled,account,inputs,settings IS NOT NULL,coalesce(settings,'{}'::json)
 FROM job_runs WHERE id=$1 AND ended IS NULL AND (heartbeat IS NULL OR heartbeat<now()-interval '1 minute') FOR UPDATE`, r.id).Scan(&r.repair, &phase, &expired, &cancelled, &r.account, &r.inputs, &saved, &r.config)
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
			if _, err = tx.Exec(ctx, "UPDATE job_runs SET settings=$3 WHERE id=$1 AND holder=$2", r.id, r.holder, text(j.Settings)); err != nil {
				return err
			}
			if cancelled || j.RunAs != r.account {
				return finish(ctx, tx, r.id, r.holder, 0, "CANCELED", "The run was cancelled.")
			}
			if expired && phase == "WAITING" {
				return finish(ctx, tx, r.id, r.holder, 0, "MAXIMUM_CONCURRENT_RUNS_REACHED", "The run waited for 48 hours.")
			}
			r.config = j.Settings
			// The savepoint discards partial copies if a later source isn't confirmed.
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
		tag, err := tx.Exec(ctx, "UPDATE job_runs SET phase='RUNNING',active_since=coalesce(active_since,now()),heartbeat=clock_timestamp() WHERE id=$1 AND holder=$2", r.id, r.holder)
		if err == nil && tag.RowsAffected() == 1 && phase != "RUNNING" {
			return notify(ctx, tx, r.id, 0, "", false, nil)
		}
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
		case err == nil, ctx.Err() != nil, errors.Is(err, context.Canceled), errors.Is(err, errTimeLimit), errors.Is(err, pgx.ErrNoRows), errors.As(err, &refused):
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
		if r.selected != nil && !r.selected[t.Key] {
			continue
		}
		var src workspace.SourceVersion
		var object, label string
		var base, hash []byte
		if t.SQL != nil && t.SQL.Query != nil {
			found, err := t.find(ctx, tx, r.account)
			if err != nil {
				return err
			}
			object, label = found.ID, found.ID
			src.Kind, src.Version = found.Kind, found.Version
			var statement string
			if err := tx.QueryRow(ctx, `SELECT sql,modifier,json_build_object('catalog',catalog,'schema',schema,'parameters',parameters) FROM queries WHERE query_id=$1`, object).Scan(&statement, &src.SavedBy, &base); err != nil {
				return err
			}
			src.Content = []byte(statement)
		} else {
			switch {
			case t.Notebook != nil:
				label = t.Notebook.Path
			case t.Python != nil:
				label = t.Python.File
			default:
				label = t.SQL.File.Path
			}
			var err error
			src, err = workspace.Source(ctx, tx, r.account, label)
			if err != nil {
				return err
			}
			object = strconv.FormatInt(src.ID, 10)
			if t.Notebook != nil && (src.Kind != "notebooks" || src.Language != "PYTHON" && src.Language != "SQL") {
				return bad("Can't run %s as a notebook.", label)
			}
			if t.Notebook == nil && src.Kind != "files" {
				return bad("Can't run %s as a file.", label)
			}
			if err = tx.QueryRow(ctx, "SELECT content_hash FROM workspace_versions WHERE object_id=$1 AND version=$2", src.ID, src.Version).Scan(&hash); err != nil {
				return err
			}
		}
		if err := r.allowed(ctx, tx, t, object); err != nil {
			return err
		}
		var same, confirmed bool
		var by string
		err := tx.QueryRow(ctx, `SELECT coalesce(s.kind=$3 AND s.object_id=$4,false),
 coalesce(s.version=$5 OR s.content_hash=$6,false),
 coalesce(u.email::text,u.application_id::text,u.display_name,'an unknown author')
 FROM (SELECT 1) x LEFT JOIN job_sources s ON s.job_id=$1 AND s.task_key=$2
 LEFT JOIN users u ON u.user_id=$7`, r.Job, t.Key, src.Kind, object, src.Version, hash, src.SavedBy).Scan(&same, &confirmed, &by)
		if err != nil {
			return err
		}
		// A replacement at the same path may also have been saved by this account.
		if !same {
			return bad("%s isn't the same object the job confirmed. Save the job again to confirm it.", label)
		}
		if !confirmed {
			allowed, err := decides(ctx, tx, src.SavedBy, r.account)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if !allowed {
				return bad("%s was changed by %s. Save the job again to confirm it.", label, by)
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO job_steps(repair,run_id,key,object_id,version,language,content,kind,content_hash,query_defaults) SELECT repair,id,$3,$4,$5,$6,$7,$8,$9,$10 FROM job_runs WHERE id=$1 AND holder=$2`, r.id, r.holder, t.Key, object, src.Version, src.Language, src.Content, src.Kind, hash, base)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *run) allowed(ctx context.Context, db access.Querier, t task, object string) error {
	var active bool
	if err := db.QueryRow(ctx, "SELECT active AND NOT removed FROM users WHERE user_id=$1", r.account).Scan(&active); err != nil {
		return err
	}
	if !active {
		return bad("The account that runs the job is turned off.")
	}
	kind := "files"
	if t.Notebook != nil {
		kind = "notebooks"
	} else if t.SQL != nil && t.SQL.Query != nil {
		kind = "queries"
		var live bool
		if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM queries WHERE query_id=$1 AND trashed_at IS NULL)", object).Scan(&live); err != nil {
			return err
		}
		if !live {
			return bad("The saved query is no longer available.")
		}
	}
	if err := access.Check(ctx, db, r.account, kind, object, compatible.IamPermissionLevelCANRUN); err != nil {
		return err
	}
	if t.SQL != nil {
		return compute.MayQuery(ctx, db, r.account, t.SQL.Warehouse)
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
	if t.SQL != nil {
		maps.Copy(out, t.SQL.Parameters)
	}
	if t.Notebook != nil {
		maps.Copy(out, t.Notebook.Parameters)
		maps.Copy(out, r.Notebook)
	}
	for k, v := range out {
		out[k] = r.fill(t, v, values)
	}
	maps.Copy(out, values)
	return out
}

func (r *run) fill(t task, v string, values map[string]string) string {
	return filledIn.ReplaceAllStringFunc(v, func(m string) string {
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
		var replace bool
		var again bool // while some steps of an earlier holder aren't settled
		err = patiently(ctx, func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
				replace = false
				start, result, again = nil, "", recovering
				var cancelled, expired bool
				if err := tx.QueryRow(ctx, runLimits+" FOR UPDATE OF r", r.id, r.holder).Scan(&cancelled, &expired); err != nil {
					return err
				}
				items, err := steps(ctx, tx, r.id)
				if err != nil {
					return err
				}
				if again {
					for i, t := range items {
						// A task starts executing only after RUNNING.
						if t.Phase == "STARTING" && expired && !cancelled {
							if err = finish(ctx, tx, r.id, r.holder, t.ID, "TIMEDOUT", "The run reached its time limit."); err != nil {
								return err
							}
							return nil
						}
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
							outcome := "FAILED"
							if expired && !cancelled {
								outcome = "TIMEDOUT"
							}
							if err = finish(ctx, tx, r.id, r.holder, t.ID, outcome, "The server lost contact. Nobody knows how far this task got."); err != nil {
								return err
							}
							return nil
						}
					}
					again = false
				}
				states := map[string]string{}
				blocked := map[string]bool{}
				// Code of an earlier try may still be at work there, until the cluster restarts.
				rows, err := tx.Query(ctx, `SELECT DISTINCT c.cluster_id FROM job_steps s JOIN clusters c ON c.wanted AND s.environment=c.cluster_id||'-'||c.run WHERE s.run_id=$1 AND s.uncertain`, r.id)
				if err != nil {
					return err
				}
				busy, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					return err
				}
				for _, c := range busy {
					blocked[c] = true
				}
				parents := map[string]bool{}
				running, left := 0, 0
				for i, t := range items {
					d := r.config.Tasks[i]
					for _, p := range d.DependsOn {
						parents[p.Key] = true
					}
					states[t.Key] = t.Result
					if expired && (t.Phase == "STARTING" || t.Phase == "RUNNING") {
						states[t.Key] = "TIMEDOUT"
					}
					if t.Replace && !cancelled && !expired {
						replace = true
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
				if replace {
					if running > 0 {
						replace = false
					}
					return nil
				}
				if left == 0 {
					result = r.outcome(items, parents, cancelled, expired)
					return nil
				}
				for i, t := range items {
					if t.Phase != "PENDING" && t.Phase != "WAITING_FOR_RETRY" {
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
					case expired:
						result = "CANCELED"
						if downstreamTimeout(d, r.config.Tasks, states, map[string]bool{}) {
							result = "UPSTREAM_FAILED"
						}
					case !t.Ready:
						continue
					case len(before) != len(d.DependsOn):
						continue
					case !condition(d.RunIf, before):
						result = reason
					case blocked[d.ExistingCluster]:
						result, message = "FAILED", "Python of an earlier try may still run in this cluster. Restart the cluster, then repair the run."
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
					if _, err = tx.Exec(ctx, "UPDATE job_steps SET phase='STARTING',started=coalesce(started,now()) WHERE id=$3 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2)", r.id, r.holder, t.ID); err != nil {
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
		if replace {
			if err := r.Compute.EndJob(ctx, r.id, r.holder); err != nil {
				return err
			}
			if err := patiently(ctx, func(ctx context.Context) error {
				_, err := r.DB.Exec(ctx, `UPDATE job_steps SET replace_environment=false WHERE run_id=$1 AND replace_environment AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2 FOR UPDATE)`, r.id, r.holder)
				return err
			}); err != nil {
				return err
			}
			continue
		}
		if result != "" {
			// The run is over when its environment is, so that nothing of it goes on unseen.
			if err := r.Compute.EndJob(ctx, r.id, r.holder); err != nil {
				return err
			}
			return patiently(ctx, func(ctx context.Context) error {
				return pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
					var cancelled, expired bool
					if err := tx.QueryRow(ctx, runLimits+" FOR UPDATE OF r", r.id, r.holder).Scan(&cancelled, &expired); err != nil {
						if errors.Is(err, pgx.ErrNoRows) {
							return nil
						}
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

var errTimeLimit = errors.New("task or run time limit reached")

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
	var refused atomic.Bool // the account may no longer do it
	check := func() error {
		return patiently(in, func(ctx context.Context) error {
			return pgx.BeginTxFunc(ctx, r.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
				var cancelled, expired bool
				var limit bool
				if err := tx.QueryRow(ctx, stepLimits, r.id, r.holder, t.ID, d.TimeoutSeconds).Scan(&cancelled, &expired, &limit); err != nil {
					return err
				}
				if cancelled {
					return context.Canceled
				}
				if expired || limit {
					return errTimeLimit
				}
				err := r.allowed(ctx, tx, d, t.Object)
				if known := (*httpapi.Error)(nil); errors.As(err, &known) {
					refused.Store(true)
				}
				return err
			})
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
		var cluster string
		var err error
		if d.SQL == nil {
			cluster, err = r.Compute.JobCluster(in, r.account, r.id, r.holder, d.ExistingCluster, r.size)
			if err != nil {
				return err
			}
		}
		var base defaults
		var content []byte
		var language string
		if err = r.DB.QueryRow(in, "SELECT content,language,coalesce(query_defaults,'{}'::json) FROM job_steps WHERE id=$1", t.ID).Scan(&content, &language, &base); err != nil {
			return err
		}
		if err = check(); err != nil {
			return err
		}
		var environment string
		tried := false
		err = patiently(in, func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
				// First the run, so that an earlier commit whose answer was lost is over.
				var cancelled bool
				if err := tx.QueryRow(ctx, "SELECT cancelled FROM job_runs WHERE id=$1 AND holder=$2 AND ended IS NULL FOR UPDATE", r.id, r.holder).Scan(&cancelled); err != nil {
					return err
				}
				if cancelled {
					return context.Canceled
				}
				if tried { // only the answer may have been lost, and nobody else begins this step
					err := tx.QueryRow(ctx, "SELECT coalesce(environment,'') FROM job_steps WHERE id=$1 AND phase='RUNNING'", t.ID).Scan(&environment)
					if !errors.Is(err, pgx.ErrNoRows) {
						return err
					}
				}
				tried = true
				err := tx.QueryRow(ctx, `UPDATE job_steps SET phase='RUNNING',started=coalesce(started,now()),environment=(SELECT cluster_id||'-'||run FROM clusters WHERE cluster_id=$2)
 WHERE id=$1 AND phase='STARTING' RETURNING coalesce(environment,'')`, t.ID, cluster).Scan(&environment)
				if err != nil {
					return err
				}
				return notify(ctx, tx, r.id, t.ID, "", false, nil)
			})
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return context.Canceled
		}
		if err != nil {
			return err
		}
		save := func(cell int, out []notebooks.Output) error {
			// Not with in: what a cancelled step showed is kept too.
			return patiently(ctx, func(ctx context.Context) error {
				tag, err := r.DB.Exec(ctx, `INSERT INTO job_results(step,cell,data) SELECT $3,$4,$5 FROM job_runs WHERE id=$1 AND holder=$2 AND ended IS NULL FOR SHARE
 ON CONFLICT (step,cell) DO UPDATE SET data=excluded.data`, r.id, r.holder, t.ID, cell, text(out))
				if err == nil && tag.RowsAffected() != 1 {
					return context.Canceled
				}
				return err
			})
		}
		if d.SQL != nil {
			return r.runSQL(in, t.ID, d, string(content), base, check, save)
		}
		params := r.parameters(d)
		var argv, packages []string
		if d.Python != nil {
			argv = []string{path.Base(d.Python.File)}
			for _, v := range d.Python.Parameters {
				argv = append(argv, r.fill(d, v, params))
			}
		}
		for _, l := range d.Libraries {
			packages = append(packages, l.PyPI.Package)
		}
		return r.RunStep(in, r.account, cluster, environment, language, content, params, argv, packages, save)
	}
	err := work()
	// Nobody knows how far it got, or whether it still runs.
	var silent sql.Unknown
	var python notebooks.Unconfirmed
	lost := errors.As(err, &python) || errors.As(err, &silent)
	if cause := context.Cause(in); err != nil && cause != nil && (!lost || python.Stopped) {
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
			var cancelled, expired bool
			if err := tx.QueryRow(ctx, runLimits+" AND EXISTS(SELECT FROM job_steps WHERE id=$3 AND ended IS NULL) FOR UPDATE OF r", r.id, r.holder, t.ID).Scan(&cancelled, &expired); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
			v, msg := result, message
			switch {
			case cancelled:
				v, msg = "CANCELED", ""
			case errors.Is(err, errTimeLimit): // not if it ended by itself just before
				v, msg = "TIMEDOUT", "The time limit was reached."
			}
			again := !expired && !refused.Load() && d.retry(v, t.Attempt)
			// A step that was stopped at its limit, in an environment that can be replaced, wasn't done.
			replace := lost && d.SQL == nil && d.ExistingCluster == "" && python.Stopped && errors.Is(err, errTimeLimit)
			if lost && !replace {
				if again {
					msg = strings.TrimSpace(msg + " It wasn't tried again, because nobody knows how far it got.")
				}
				again = false
				if _, err := tx.Exec(ctx, "UPDATE job_steps SET uncertain=true WHERE id=$3 AND EXISTS(SELECT FROM job_runs WHERE id=$1 AND holder=$2)", r.id, r.holder, t.ID); err != nil {
					return err
				}
			}
			if again {
				if err := r.allowed(ctx, tx, d, t.Object); err != nil {
					var known *httpapi.Error
					if !errors.As(err, &known) {
						return err
					}
					again = false
				}
			}
			if err := endAttempt(ctx, tx, r.id, r.holder, t.ID, v, msg, again); err != nil || !again {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO job_steps(run_id,key,repair,attempt,object_id,version,language,content,kind,content_hash,query_defaults,phase,ready_at,replace_environment)
SELECT run_id,key,s.repair,attempt+1,object_id,version,language,content,kind,content_hash,query_defaults,'WAITING_FOR_RETRY',s.ended+$4*interval '1 millisecond',$5
FROM job_steps s JOIN job_runs r ON r.id=s.run_id WHERE r.id=$1 AND holder=$2 AND s.id=$3 AND NOT s.uncertain AND s.result IN ('FAILED','TIMEDOUT')
ON CONFLICT(run_id,key,repair,attempt) DO NOTHING`, r.id, r.holder, t.ID, d.RetryWait, replace)
			return err
		})
	})
}

// outcome is the result of a run whose steps have all ended. What ended in time counts,
// however late it is now.
func (r *run) outcome(items []step, parents map[string]bool, cancelled, expired bool) string {
	result, ends, cut := "SUCCESS", true, false
	for _, t := range items {
		switch t.Result {
		case "TIMEDOUT":
			result = "TIMEDOUT"
		case "FAILED", "CANCELED":
			if result == "SUCCESS" {
				result = "FAILED"
			}
		}
		ends = ends && (parents[t.Key] || t.Result == "SUCCESS")
		cut = cut || t.Repair == r.repair && t.Result == "CANCELED"
	}
	switch {
	case cancelled:
		return "CANCELED"
	case expired && cut:
		return "TIMEDOUT"
	case result != "SUCCESS" && ends:
		return "SUCCESS_WITH_FAILURES"
	}
	return result
}

func (d task) retry(result string, attempt int) bool {
	return attempt < d.MaxRetries && (result == "FAILED" || result == "TIMEDOUT" && d.RetryOnTimeout)
}

const limits = `SELECT cancelled,coalesce(active_since+nullif((j.settings->>'timeout_seconds')::int,0)*interval '1 second'<=now(),false)`
const runLimits = limits + `
FROM job_runs r JOIN jobs j USING(job_id) WHERE r.id=$1 AND holder=$2 AND r.ended IS NULL`
const stepLimits = limits + `,
coalesce(s.started+nullif($4::int,0)*interval '1 second'<=now(),false)
FROM job_runs r JOIN jobs j USING(job_id) JOIN job_steps s ON s.run_id=r.id WHERE r.id=$1 AND holder=$2 AND r.ended IS NULL AND s.id=$3 AND s.ended IS NULL`

func downstreamTimeout(d task, tasks []task, states map[string]string, seen map[string]bool) bool {
	if seen[d.Key] {
		return false
	}
	seen[d.Key] = true
	for _, p := range d.DependsOn {
		if states[p.Key] == "TIMEDOUT" {
			return true
		}
		for _, parent := range tasks {
			if parent.Key == p.Key && downstreamTimeout(parent, tasks, states, seen) {
				return true
			}
		}
	}
	return false
}

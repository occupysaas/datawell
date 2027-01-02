package jobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type (
	health struct {
		Rules []rule `json:"rules,omitempty"`
	}
	rule struct {
		Metric string `json:"metric"`
		Op     string `json:"op"`
		Value  int64  `json:"value"`
	}
)

func (h *health) check() error {
	if h == nil || len(h.Rules) == 0 {
		return nil
	}
	r := h.Rules[0]
	switch {
	case len(h.Rules) > 1:
		return bad("health can have one rule.")
	case r.Metric != "RUN_DURATION_SECONDS" || r.Op != "GREATER_THAN":
		return bad("DataWell supports only RUN_DURATION_SECONDS with GREATER_THAN in health.")
	case r.Value < 1 || r.Value > mostSeconds:
		return bad("The value of a rule in health must be between 1 and %d seconds.", mostSeconds)
	}
	return nil
}

const (
	// A run also counts the time that it waits. The settings are those of now, as for all messages.
	lateRun = `FROM jobs j WHERE j.job_id=r.job_id AND r.ended IS NULL AND r.warned_at IS NULL
 AND coalesce(r.repaired_at,r.started)+(j.settings->'health'->'rules'->0->>'value')::bigint*interval '1 second'<now()`
	lateStep = `FROM job_runs r JOIN jobs j USING(job_id) CROSS JOIN json_array_elements(j.settings->'tasks') d
 WHERE r.id=t.run_id AND r.ended IS NULL AND d->>'task_key'=t.key AND t.ended IS NULL AND t.warned_at IS NULL
 AND t.started+(d->'health'->'rules'->0->>'value')::bigint*interval '1 second'<now()`
)

// Late sends one message about each run and step that takes longer than it should.
func Late(ctx context.Context, db *pgxpool.Pool) error {
	type one struct{ Run, Step int64 }
	rows, err := db.Query(ctx, `SELECT r.id AS run,0::bigint AS step FROM job_runs r, LATERAL (SELECT `+lateRun+`) x
 UNION ALL SELECT t.run_id,t.id FROM job_steps t, LATERAL (SELECT `+lateStep+`) x ORDER BY 1,2`)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	if err != nil {
		return err
	}
	for _, o := range all {
		// A run that is locked for long would lose its server.
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := pgx.BeginFunc(limited, db, func(tx pgx.Tx) error {
			// The run first, as everywhere. Whoever changes it or warns has the lock.
			tag, err := tx.Exec(limited, "SELECT FROM job_runs WHERE id=$1 AND ended IS NULL FOR UPDATE SKIP LOCKED", o.Run)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return warn(limited, tx, o.Run, o.Step)
		})
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Error("warning that a run takes long", "run", o.Run, "error", err)
		}
	}
	return ctx.Err()
}

// warn sends the message about a run or step if it takes too long and nobody was told.
// The caller holds the run's lock.
func warn(ctx context.Context, tx pgx.Tx, run, step int64) error {
	query, id := "UPDATE job_runs r SET warned_at=now() "+lateRun+" AND r.id=$1", run
	if step != 0 {
		query, id = "UPDATE job_steps t SET warned_at=now() "+lateStep+" AND t.id=$1", step
	}
	var s settings // those that said that it is late also say who hears of it
	err := tx.QueryRow(ctx, query+" RETURNING j.settings", id).Scan(&s)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return notify(ctx, tx, run, step, late, false, &s)
}

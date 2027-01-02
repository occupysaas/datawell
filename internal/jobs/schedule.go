package jobs

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/schedule"
)

type (
	cron struct {
		Expression string `json:"quartz_cron_expression"`
		Zone       string `json:"timezone_id"`
		Pause      string `json:"pause_status,omitempty"`
	}
	trigger struct {
		Periodic *periodic `json:"periodic,omitempty"`
		Pause    string    `json:"pause_status,omitempty"`
	}
	periodic struct {
		Interval int    `json:"interval"`
		Unit     string `json:"unit"`
	}
)

const mostMinutes = 366 * 24 * 60 // between two runs

var units = map[string]time.Duration{"MINUTES": time.Minute, "HOURS": time.Hour, "DAYS": 24 * time.Hour, "WEEKS": 7 * 24 * time.Hour}

func (p periodic) every() time.Duration { return time.Duration(p.Interval) * units[p.Unit] }

// checkTimes says what is wrong with when the job starts by itself.
func (s *settings) checkTimes() error {
	pause := ""
	switch {
	case s.Schedule != nil && s.Trigger != nil:
		return bad("A job can have only one of schedule and trigger.")
	case s.Schedule != nil:
		if len(s.Schedule.Expression) > 500 {
			return bad("quartz_cron_expression can have 500 characters.")
		}
		if _, err := schedule.Parse(s.Schedule.Expression, s.Schedule.Zone); err != nil {
			return bad("schedule: %s", err)
		}
		pause = s.Schedule.Pause
	case s.Trigger != nil:
		p := s.Trigger.Periodic
		if p == nil {
			return bad("trigger needs periodic.")
		}
		if units[p.Unit] == 0 {
			return bad("unit must be MINUTES, HOURS, DAYS or WEEKS.")
		}
		if p.Interval < 1 || p.Interval > int(mostMinutes*time.Minute/units[p.Unit]) {
			return bad("interval must be at least 1, and no longer than 366 days.")
		}
		pause = s.Trigger.Pause
	default:
		return nil
	}
	switch pause {
	case "PAUSED", "UNPAUSED":
	case "":
		if s.Schedule != nil {
			s.Schedule.Pause = "UNPAUSED"
		} else {
			s.Trigger.Pause = "UNPAUSED"
		}
	default:
		return bad("pause_status must be PAUSED or UNPAUSED.")
	}
	return nil
}

// next gives the time at which the job starts after now, or none. last is when it was
// due before, so that an interval keeps its rhythm.
func (s settings) next(last, now time.Time) (*time.Time, error) {
	switch {
	case s.Schedule != nil && s.Schedule.Pause != "PAUSED":
		times, err := schedule.Parse(s.Schedule.Expression, s.Schedule.Zone)
		if err != nil {
			return nil, err
		}
		if t := times.Next(now); !t.IsZero() {
			return &t, nil
		}
	case s.Trigger != nil && s.Trigger.Pause != "PAUSED":
		every := s.Trigger.Periodic.every()
		t := last.Add(every)
		if !t.After(now) {
			t = t.Add((now.Sub(t)/every + 1) * every)
		}
		return &t, nil
	}
	return nil, nil
}

// plan stores when a job starts next, after its schedule changed.
func plan(ctx context.Context, tx pgx.Tx, id int64, s settings) error {
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return err
	}
	if s.Schedule != nil { // also when it is paused
		active := *s.Schedule
		active.Pause = ""
		if t, err := (settings{Schedule: &active}).next(now, now); err != nil {
			return err
		} else if t == nil {
			return bad("schedule: There is no later time at which this job would start.")
		}
	}
	t, err := s.next(now, now)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE jobs SET next_at=$2 WHERE job_id=$1", id, t)
	return err
}

// Due starts the jobs whose time has come. What was missed gives one run. One that
// fails or hangs doesn't keep the others from their turn.
func Due(ctx context.Context, db *pgxpool.Pool) error {
	rows, err := db.Query(ctx, "SELECT job_id FROM jobs WHERE next_at<=now() ORDER BY next_at")
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	todo := make(chan int64)
	var group sync.WaitGroup
	for range min(len(ids), 4) {
		group.Go(func() {
			for id := range todo {
				// Waiting for a connection doesn't count. Otherwise those that hang could
				// use up the time of the others.
				err := db.AcquireFunc(ctx, func(c *pgxpool.Conn) error {
					limited, cancel := context.WithTimeout(ctx, 10*time.Second)
					defer cancel()
					return startDue(limited, c, id)
				})
				if err != nil && ctx.Err() == nil {
					slog.Error("starting a job that is due", "job", id, "error", err)
				}
			}
		})
	}
	for _, id := range ids {
		todo <- id
	}
	close(todo)
	group.Wait()
	return ctx.Err()
}

func startDue(ctx context.Context, db *pgxpool.Conn, id int64) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		// In the same order as everywhere. Whoever holds it changes the job or starts it, and
		// each later statement sees what they did.
		tag, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind='jobs' AND id=$1 FOR UPDATE SKIP LOCKED", strconv.FormatInt(id, 10))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		found, err := read(ctx, tx, "j.job_id=$1 AND j.next_at<=now() FOR UPDATE OF j SKIP LOCKED", id)
		if err != nil || len(found) == 0 {
			return err
		}
		j := found[0]
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
			return err
		}
		next, err := j.Settings.next(*j.Next, now)
		if err != nil {
			slog.Error("a job's schedule doesn't work any more", "job", id, "error", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE jobs SET next_at=$2 WHERE job_id=$1", id, next); err != nil {
			return err
		}
		_, err = inputs{Job: id}.admit(ctx, tx, j, j.RunAs, j.Next)
		return err
	})
}

// times answers when a job starts next, for whoever may see it.
func (s *Service) times(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	}
	var j job
	var now time.Time
	if err := pgx.BeginTxFunc(r.Context(), s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if j, err = one(r.Context(), tx, u.ID, id, view); err != nil {
			return err
		}
		return tx.QueryRow(r.Context(), "SELECT now()").Scan(&now)
	}); err != nil {
		return err
	}
	out, err := j.Settings.coming(j.Next, now)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// coming gives up to five times from first on.
func (s settings) coming(first *time.Time, now time.Time) (out api.JobTimes, err error) {
	c, t := s.Schedule, s.Trigger
	out = api.JobTimes{Paused: c != nil && c.Pause == "PAUSED" || t != nil && t.Pause == "PAUSED", Next: []time.Time{}}
	zone := time.UTC
	if c != nil {
		times, err := schedule.Parse(c.Expression, c.Zone)
		if err != nil {
			out.Problem = new(err.Error())
			return out, nil
		}
		zone = times.Zone()
	}
	for at := first; at != nil && len(out.Next) < 5; {
		out.Next = append(out.Next, at.In(zone))
		if at.After(now) {
			now = *at
		}
		if at, err = s.next(*at, now); err != nil {
			return out, err
		}
	}
	return out, nil
}

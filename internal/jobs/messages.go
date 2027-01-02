package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/notifications"
)

// late stands for a run that goes on, among the results that it can end with.
const late = "LATE"

func (s settings) recipients(key, result string, attempt int, again bool) (notifications.Event, notifications.To) {
	e, w, q := s.EmailNotifications, s.WebhookNotifications, s.NotificationSettings
	if key != "" {
		e, w, q = nil, nil, nil
		for _, t := range s.Tasks {
			if t.Key == key {
				e, w, q = t.EmailNotifications, t.WebhookNotifications, t.NotificationSettings
				break
			}
		}
	}
	if q == nil {
		q = &quiet{}
	}
	if e == nil {
		e = &emails{}
	}
	if w == nil {
		w = &webhooks{}
	}
	var none notifications.To
	switch result {
	case "":
		if q.LastOnly && attempt > 0 {
			return notifications.Started, none
		}
		return notifications.Started, recipients(e.OnStart, w.OnStart)
	case late:
		return notifications.Late, recipients(e.OnLate, w.OnLate)
	case "SUCCESS":
		return notifications.Succeeded, recipients(e.OnSuccess, w.OnSuccess)
	case "CANCELED":
		if q.NoCanceled {
			return notifications.Failed, none
		}
	case "EXCLUDED", "UPSTREAM_FAILED", "UPSTREAM_CANCELED", "MAXIMUM_CONCURRENT_RUNS_REACHED":
		if q.NoSkipped {
			return notifications.Failed, none
		}
		if e.NoSkipped { // only about email
			return notifications.Failed, recipients(nil, w.OnFailure)
		}
	}
	if again && q.LastOnly {
		return notifications.Failed, none
	}
	return notifications.Failed, recipients(e.OnFailure, w.OnFailure)
}

func recipients(addresses []string, hooks []webhook) notifications.To {
	to := notifications.To{Emails: addresses}
	for _, h := range hooks {
		to.Destinations = append(to.Destinations, h.ID)
	}
	return to
}

// notify queues the messages about a change. config replaces the job's present settings.
func notify(ctx context.Context, tx pgx.Tx, id, step int64, result string, again bool, config *settings) error {
	m := notifications.Run{RunID: id, At: time.Now()}
	var s settings
	var attempt int
	var submitted bool
	err := tx.QueryRow(ctx, `SELECT j.job_id,j.submitted,j.name,j.settings,coalesce(t.key,''),coalesce(t.attempt,0)
 FROM job_runs r JOIN jobs j USING(job_id) LEFT JOIN job_steps t ON t.id=$2 AND t.run_id=r.id WHERE r.id=$1`, id, step).Scan(&m.JobID, &submitted, &m.JobName, &s, &m.Step, &attempt)
	if err != nil {
		return err
	}
	if config != nil {
		s = *config
	}
	event, to := s.recipients(m.Step, result, attempt, again)
	if len(to.Emails)+len(to.Destinations) == 0 {
		return nil
	}
	m.Event = event
	m.JobPath = fmt.Sprintf("/jobs/%d", m.JobID)
	m.Path = fmt.Sprintf("%s/runs/%d", m.JobPath, id)
	if submitted { // its job is only ours
		m.JobID, m.JobPath, m.Path = 0, "", ""
	}
	err = pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error {
		// Someone may be changing a destination. The run mustn't wait for that until it
		// loses its server or its result.
		if _, err := inner.Exec(ctx, "SET LOCAL lock_timeout='2s'"); err != nil {
			return err
		}
		if err := notifications.Queue(ctx, inner, m, to); err != nil {
			return err // which also takes the limit back
		}
		_, err := inner.Exec(ctx, "SET LOCAL lock_timeout TO DEFAULT")
		return err
	})
	if err == nil || transactionFailed(ctx, tx, err) {
		return err
	}
	if !errors.Is(err, notifications.ErrFull) {
		slog.Error("could not queue job messages", "run", id, "event", event)
	}
	// Even a failure to record the problem must leave the run alone.
	err = pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error {
		_, err := inner.Exec(ctx, `INSERT INTO job_message_failures(run_id,step,event,happened_at,address,destination_id)
 SELECT $1,$2,$3,$4,address,destination_id FROM (
 SELECT lower(trim(a)) AS address,NULL::uuid AS destination_id FROM unnest($5::text[]) AS emails(a)
 UNION SELECT '',destination_id FROM notification_destinations WHERE destination_id=ANY($6::uuid[])) recipients`, id, m.Step, string(event), m.At, to.Emails, to.Destinations)
		return err
	})
	if transactionFailed(ctx, tx, err) {
		return err
	}
	if err != nil {
		slog.Error("could not note that job messages weren't queued", "run", id, "event", event)
	}
	return nil
}

func transactionFailed(ctx context.Context, tx pgx.Tx, err error) bool {
	var pg *pgconn.PgError
	return ctx.Err() != nil || tx.Conn().IsClosed() || tx.Conn().PgConn().TxStatus() != 'T' || errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "40") || strings.HasPrefix(pg.Code, "08"))
}

// messages tells how sending went. An address of a destination is never told, nor that
// someone who is named directly is in one.
func messages(ctx context.Context, tx pgx.Tx, id int64) (map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT event,step,happened_at AS "when",
 CASE WHEN done_at IS NULL THEN 'waiting' WHEN problem='' THEN 'sent' ELSE 'failed' END AS status,
 address,'' AS destination
 FROM notifications WHERE run_id=$1 AND direct
 UNION ALL SELECT event,step,happened_at,
 CASE WHEN bool_or(done_at IS NULL) THEN 'waiting' WHEN bool_or(problem<>'') THEN 'failed' ELSE 'sent' END,
 '',d.name
 FROM notifications n JOIN notification_destinations d ON d.destination_id=n.destination_id OR d.destination_id=ANY(n.through)
 WHERE run_id=$1 GROUP BY event,step,happened_at,d.destination_id,d.name
 UNION ALL SELECT event,step,happened_at,'unqueued',address,
 coalesce(d.name,'')
 FROM job_message_failures f LEFT JOIN notification_destinations d USING(destination_id)
 WHERE run_id=$1 AND (f.destination_id IS NULL OR d.name IS NOT NULL)
 ORDER BY 3,2,1,5,6`, id)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[api.RunMessage])
	return map[string]any{"messages": list}, err
}

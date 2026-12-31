package notifications

import (
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// managed lists the destinations for the administration, by name, each with what
// became of its last message.
func (s *Service) managed(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	start, size, err := httpapi.Page(r.URL.Query(), 25, mostPage)
	if err != nil {
		return err
	}
	ctx := r.Context()
	out := api.DestinationsPage{StartAt: start, MaxResults: size, Webhooks: s.Key != nil}
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM notification_destinations").Scan(&out.Total); err != nil {
		return err
	}
	// The messages to a list of addresses were added at the same moment. The last
	// one has a problem if one of them has.
	rows, err := s.DB.Query(ctx, `WITH page AS (
			SELECT destination_id, name, type, addresses, sign_in FROM notification_destinations
			ORDER BY lower(name), destination_id OFFSET $1 LIMIT $2
		), ids AS (
			SELECT coalesce(array_agg(destination_id), '{}') AS all FROM page
		), told AS (
			SELECT id, created_at, done_at, problem, rank() OVER (PARTITION BY id ORDER BY created_at DESC) AS place
			FROM notifications, unnest(through || destination_id) id
			WHERE (destination_id = ANY((SELECT ids.all FROM ids)::uuid[]) OR through && (SELECT ids.all FROM ids)) AND id IN (SELECT destination_id FROM page)
		), last AS (
			SELECT id, max(coalesce(done_at, created_at)) AS at, bool_or(done_at IS NULL) AS waiting, max(problem) AS problem
			FROM told WHERE place = 1 GROUP BY id
		)
		SELECT destination_id::text, name, type, addresses, sign_in, at, coalesce(waiting, false), coalesce(problem, '')
		FROM page LEFT JOIN last ON id = destination_id ORDER BY lower(name), destination_id`, start, size)
	if err != nil {
		return err
	}
	out.Values, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (d api.Destination, err error) {
		var at pgtype.Timestamptz
		var last api.DestinationResult
		err = row.Scan(&d.Id, &d.Name, &d.Type, &d.Addresses, &d.SignIn, &at, &last.Waiting, &last.Problem)
		if at.Valid {
			last.At = at.Time
			d.Last = &last
		}
		return d, err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// test adds a message like those about jobs, so it also shows that sending works.
// It takes the place of one that still waits, whose addresses can be old.
func (s *Service) test(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if !u.Administrator {
		return adminOnly
	}
	id, err := idOf(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		d, err := find(ctx, tx, id, " FOR UPDATE")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM notifications WHERE done_at IS NULL AND taken = 0 AND event = $2
			AND (destination_id = $1 OR through @> ARRAY[$1::uuid])`, id, string(trial)); err != nil {
			return err
		}
		var waiting int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT FROM notifications WHERE done_at IS NULL LIMIT $1) w", mostWaiting).Scan(&waiting); err != nil {
			return err
		}
		if waiting >= mostWaiting {
			return httpapi.Fail(http.StatusConflict, "Too many messages wait already.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO notifications (destination_id, address, through, event, job_id, run_id, job_name, happened_at, run_path, job_path)
			SELECT CASE WHEN $3 THEN NULL ELSE $1::uuid END, address, CASE WHEN $3 THEN ARRAY[$1::uuid] ELSE '{}' END, $4, 0, 0, '', now(), '', ''
			FROM unnest(CASE WHEN $3 THEN $2::text[] ELSE ARRAY[NULL::text] END) address`, id, d.addresses, d.kind == email, string(trial))
		return err
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

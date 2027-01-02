package secrets

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// What the page shows at once, and the documented operations only give in parts. Like
// those for lists, neither has a value.

// theirs is what a person may do with a scope, as its level. There are three, in order.
const theirs = "(ARRAY['READ', 'WRITE', 'MANAGE'])[access_rank($1, 'secret-scopes', scope_id::text)]"

func (s *Service) overview(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	may, err := access.Entitled(ctx, s.DB, u.ID, "allow-cluster-create")
	if err != nil {
		return err
	}
	rows, err := s.DB.Query(ctx, "SELECT name, "+theirs+`, (SELECT count(*) FROM secrets WHERE scope_id = c.scope_id)
		FROM secret_scopes c WHERE access_rank($1, 'secret-scopes', scope_id::text) > 0 ORDER BY lower(name)`, u.ID)
	if err != nil {
		return err
	}
	scopes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (one api.SecretScope, err error) {
		return one, row.Scan(&one.Name, &one.Level, &one.Secrets)
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, api.SecretScopes{Scopes: scopes, MayAdd: may})
	return nil
}

func (s *Service) details(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	out := api.SecretScopeDetails{Ready: s.Key != nil}
	// All of it as it was at one moment, so that a right that ends ends for every part.
	if err := pgx.BeginTxFunc(ctx, s.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, r.PathValue("scope"), read, false)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT name, "+theirs+" FROM secret_scopes WHERE scope_id = $2", u.ID, id).Scan(&out.Name, &out.Level); err != nil {
			return err
		}
		found, err := names(ctx, tx, id)
		if err != nil {
			return err
		}
		out.Secrets = make([]struct {
			Key     string    `json:"key"`
			Updated time.Time `json:"updated"`
		}, len(found))
		for i, one := range found {
			out.Secrets[i].Key, out.Secrets[i].Updated = one.Name, one.Updated
		}
		if access.Level(out.Level) != manage {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT coalesce(u.email::text, u.application_id::text, group_name(g)), coalesce(u.display_name, group_name(g)), coalesce(g.built_in = 'everyone', false), a.level
			FROM object_grants a LEFT JOIN users u USING (user_id) LEFT JOIN groups g USING (group_id)
			WHERE a.kind = 'secret-scopes' AND a.id = $1::bigint::text ORDER BY a.group_id NULLS FIRST, lower(coalesce(u.display_name, group_name(g))), 1`, id)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (one api.SecretAccess, err error) {
			return one, row.Scan(&one.Principal, &one.Name, &one.Everyone, &one.Level)
		})
		out.Access = &list
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

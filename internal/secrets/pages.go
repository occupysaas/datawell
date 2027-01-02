package secrets

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// What the page needs besides the documented operations: lists with everything that it
// shows, never with a value, and changes that can't do by accident what nobody meant.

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
		id, err := find(ctx, tx, u.ID, r.URL.Query().Get("name"), read, false)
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
		rows, err := tx.Query(ctx, `SELECT coalesce(u.email::text, u.application_id::text, group_name(g)), coalesce(u.display_name, group_name(g)), coalesce(g.built_in = 'everyone', false), a.group_id IS NOT NULL, a.level
			FROM object_grants a LEFT JOIN users u USING (user_id) LEFT JOIN groups g USING (group_id)
			WHERE a.kind = 'secret-scopes' AND a.id = $1::bigint::text ORDER BY a.group_id NULLS FIRST, lower(coalesce(u.display_name, group_name(g))), 1`, id)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (one api.SecretAccess, err error) {
			return one, row.Scan(&one.Principal, &one.Name, &one.Everyone, &one.Group, &one.Level)
		})
		out.Access = &list
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// add saves a new secret. Unlike the documented operation, it never replaces one that
// somebody else saved meanwhile.
func (s *Service) add(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[api.NewSecret](w, r)
	if err != nil {
		return err
	}
	err = s.save(r.Context(), u.ID, compatible.SecretsPutSecretJSONRequestBody{Scope: in.Scope, Key: in.Key, StringValue: &in.Value}, false)
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

// setAccess changes what one account or group may do. A group has to be asked for as one,
// and nobody takes away their own right to manage the scope, in whatever way they have it.
func (s *Service) setAccess(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[api.SecretAccessChange](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = s.change(ctx, u.ID, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, in.Scope, manage, true)
		if err != nil {
			return err
		}
		var user, group *int64
		if in.Group {
			group, err = groupNamed(ctx, tx, in.Principal)
		} else {
			user, err = account(ctx, tx, in.Principal)
		}
		if errors.Is(err, noPrincipal) {
			return bad("There is no such person, service account or group.") // 404 is for the scope
		}
		if err != nil {
			return err
		}
		switch in.Level {
		case "NONE":
			_, err = ungrant(ctx, tx, id, user, group)
		case "READ", "WRITE", "MANAGE":
			err = grant(ctx, tx, id, string(in.Level), user, group)
		default: // also if it is missing
			return bad("level is NONE, READ, WRITE or MANAGE.")
		}
		if err != nil {
			return err
		}
		err = access.Check(ctx, tx, u.ID, kind, strconv.FormatInt(id, 10), manage)
		var known *httpapi.Error
		if errors.As(err, &known) {
			return httpapi.Fail(http.StatusConflict, "You could no longer manage this scope.")
		}
		return err
	})
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

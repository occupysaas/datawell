package secrets

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Who may use a scope. The API names a person by address, a service account by its
// application ID and a group by its name, all in the field principal.

var (
	noPrincipal = httpapi.Fail(http.StatusNotFound, "There is no such person, service account or group.")
	noACL       = httpapi.Fail(http.StatusNotFound, "This person, service account or group has no access of its own to the scope.")
)

const selectACLs = `SELECT coalesce(u.email::text, u.application_id::text, group_name(g)), a.level
	FROM object_grants a LEFT JOIN users u USING (user_id) LEFT JOIN groups g USING (group_id)
	WHERE a.kind = 'secret-scopes' AND a.id = $1::bigint::text`

func rowACL(row pgx.CollectableRow) (out compatible.WorkspaceAclItem, err error) {
	return out, row.Scan(&out.Principal, &out.Permission)
}

// principal finds the one that a name means: a person first, then a service account, then
// a group.
func principal(ctx context.Context, tx pgx.Tx, name string) (user, group *int64, err error) {
	if user, err = account(ctx, tx, name); errors.Is(err, noPrincipal) {
		group, err = groupNamed(ctx, tx, name)
	}
	return user, group, err
}

// account finds a person or service account, which nobody can remove until tx ends.
func account(ctx context.Context, tx pgx.Tx, name string) (id *int64, err error) {
	err = tx.QueryRow(ctx, `SELECT user_id FROM users WHERE NOT removed AND (email_matches(email, $1) OR application_id::text = lower($1))
		ORDER BY email IS NULL LIMIT 1 FOR SHARE`, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = noPrincipal
	}
	return id, err
}

func groupNamed(ctx context.Context, tx pgx.Tx, name string) (id *int64, err error) {
	err = tx.QueryRow(ctx, "SELECT group_id FROM groups g WHERE lower(group_name(g)) = lower($1)", name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = noPrincipal
	}
	return id, err
}

// grant gives one of both the level, in place of what it had.
func grant(ctx context.Context, tx pgx.Tx, scope int64, level string, user, group *int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO object_grants (kind, id, level, user_id, group_id) VALUES ($1, $2::bigint::text, $3, $4, $5)
		ON CONFLICT (kind, id, user_id, group_id) DO UPDATE SET level = excluded.level`, kind, scope, level, user, group)
	return err
}

// ungrant takes away what one of both has of its own, and says whether that was anything.
func ungrant(ctx context.Context, tx pgx.Tx, scope int64, user, group *int64) (bool, error) {
	gone, err := tx.Exec(ctx, "DELETE FROM object_grants WHERE kind = $1 AND id = $2::bigint::text AND (user_id = $3 OR group_id = $4)", kind, scope, user, group)
	return gone.RowsAffected() > 0, err
}

func (s *Service) acls(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	items := []compatible.WorkspaceAclItem{}
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, r.URL.Query().Get("scope"), manage, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, selectACLs+" ORDER BY a.group_id NULLS FIRST, 1", id)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, rowACL)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, compatible.WorkspaceListAclsResponse{Items: &items})
	return nil
}

func (s *Service) acl(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx, q := r.Context(), r.URL.Query()
	var item compatible.WorkspaceAclItem
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, q.Get("scope"), manage, false)
		if err != nil {
			return err
		}
		user, group, err := principal(ctx, tx, q.Get("principal"))
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, selectACLs+" AND (a.user_id = $2 OR a.group_id = $3)", id, user, group)
		if err != nil {
			return err
		}
		item, err = pgx.CollectExactlyOneRow(rows, rowACL)
		if errors.Is(err, pgx.ErrNoRows) {
			return noACL
		}
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, item)
	return nil
}

func (s *Service) share(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.SecretsPutAclJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return done(w, s.change(ctx, u.ID, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, in.Scope, manage, true)
		if err != nil {
			return err
		}
		switch in.Permission {
		case "READ", "WRITE", "MANAGE":
		default:
			return bad("permission is READ, WRITE or MANAGE.")
		}
		user, group, err := principal(ctx, tx, in.Principal)
		if err != nil {
			return err
		}
		return grant(ctx, tx, id, string(in.Permission), user, group)
	}))
}

func (s *Service) unshare(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.SecretsDeleteAclJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return done(w, s.change(ctx, u.ID, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, in.Scope, manage, true)
		if err != nil {
			return err
		}
		user, group, err := principal(ctx, tx, in.Principal)
		if err != nil {
			return err
		}
		had, err := ungrant(ctx, tx, id, user, group)
		if err == nil && !had {
			return noACL
		}
		return err
	}))
}

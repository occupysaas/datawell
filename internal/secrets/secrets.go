// Package secrets keeps passwords and keys for people's code, encrypted, and decides who
// may use them. Access is given for a whole scope, which is a group of secrets.
package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/sealed"
)

const (
	kind       = "secret-scopes" // in object_kinds
	read       = access.Level("READ")
	write      = access.Level("WRITE")
	manage     = access.Level("MANAGE")
	mostScopes = 1000
	mostKeys   = 1000 // in one scope
	mostValue  = 128 << 10
)

var (
	scopeName = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,128}$`)
	keyName   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

	// The same for a scope that doesn't exist and for one that the person may not see.
	noScope  = httpapi.Fail(http.StatusNotFound, "There is no such scope, or you may not see it.")
	noSecret = httpapi.Fail(http.StatusNotFound, "There is no secret with this key in the scope.")
	noKey    = &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "Secrets aren't set up on this server. Whoever runs it has to set DATAWELL_ENCRYPTION_KEY."}
	wrongKey = &httpapi.Error{Status: http.StatusServiceUnavailable, Code: "TEMPORARILY_UNAVAILABLE", Message: "This secret can't be read, because DATAWELL_ENCRYPTION_KEY isn't the key that it was saved with. Save it again."}
)

func bad(message string) error { return httpapi.Fail(http.StatusBadRequest, message) }
func full(message string) error {
	return &httpapi.Error{Status: http.StatusBadRequest, Code: "RESOURCE_LIMIT_EXCEEDED", Message: message}
}

// Service answers the operations for secrets.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
	Key  *sealed.Key // nil means that none is set
}

// Routes adds the operations.
func (s *Service) Routes(mux *http.ServeMux) {
	const base = "/api/2.0/secrets/"
	for path, do := range map[string]func(http.ResponseWriter, *http.Request, auth.User) error{
		"GET " + base + "get": s.get, "GET " + base + "list": s.list, "POST " + base + "put": s.put, "POST " + base + "delete": s.remove,
		"GET " + base + "scopes/list": s.scopes, "POST " + base + "scopes/create": s.create, "POST " + base + "scopes/delete": s.drop,
		"GET " + base + "acls/get": s.acl, "GET " + base + "acls/list": s.acls, "POST " + base + "acls/put": s.share, "POST " + base + "acls/delete": s.unshare,
		"GET /datawell/1/secrets": s.overview, "GET /datawell/1/secrets/scope": s.details,
		"POST /datawell/1/secrets/secret": s.add, "PUT /datawell/1/secrets/access": s.setAccess,
	} {
		mux.HandleFunc(path, s.Auth.Require(do))
	}
}

// place is where a value belongs. It opens nowhere else.
func place(scope int64, key string) string {
	return "secret " + strconv.FormatInt(scope, 10) + " " + strings.ToLower(key)
}

// find returns the scope if the person has the level on it. With lock, nobody else
// changes the scope or what is in it until the transaction ends.
func find(ctx context.Context, tx pgx.Tx, person int64, name string, level access.Level, lock bool) (id int64, err error) {
	sql := "SELECT scope_id FROM secret_scopes WHERE lower(name) = lower($1)"
	if lock {
		sql += " FOR UPDATE"
	}
	if err := tx.QueryRow(ctx, sql, name).Scan(&id); errors.Is(err, pgx.ErrNoRows) {
		return 0, noScope
	} else if err != nil {
		return 0, err
	}
	err = access.Check(ctx, tx, person, kind, strconv.FormatInt(id, 10), level)
	var known *httpapi.Error
	if errors.As(err, &known) && known.Status == http.StatusNotFound {
		err = noScope
	}
	return id, err
}

// change runs do in a transaction that the history has with the person's name.
func (s *Service) change(ctx context.Context, person int64, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, person, "api"); err != nil {
			return err
		}
		return do(tx)
	})
}

// Found is a secret that was read.
type Found struct {
	Name  string // as it was saved
	Place string // its scope and name. One that is deleted and made again in the same scope has the same.
	Value []byte
}

// Read returns a secret if the person may use it now, and writes into the history that
// they did, unless known says that this was written down already.
func (s *Service) Read(ctx context.Context, person int64, scope, key string, known func(place string) bool) (out Found, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, person, scope, read, false)
		if err != nil {
			return err
		}
		var box []byte
		err = tx.QueryRow(ctx, "SELECT name, value FROM secrets WHERE scope_id = $1 AND lower(name) = lower($2)", id, key).Scan(&out.Name, &box)
		if errors.Is(err, pgx.ErrNoRows) {
			return noSecret
		}
		if err != nil {
			return err
		}
		if s.Key == nil {
			return noKey
		}
		out.Place = place(id, out.Name)
		if out.Value, err = s.Key.Open(out.Place, box); err != nil {
			return wrongKey
		}
		if known != nil && known(out.Place) {
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO audit_entries (actor, actor_name, origin, category, action, object_type, object_id, object_name, changes)
			SELECT user_id::text, audit_label(display_name), 'api', 'secrets', 'read', 'secrets', $2::bigint::text, audit_label($3), '[]' FROM users WHERE user_id = $1`, person, id, out.Name)
		return err
	})
	if err != nil {
		return Found{}, err
	}
	return out, nil
}

// Scopes lists the names of the scopes that the person may use.
func (s *Service) Scopes(ctx context.Context, person int64) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT name FROM secret_scopes WHERE access_rank($1, $2, scope_id::text) > 0 ORDER BY lower(name)", person, kind)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Secret is the name of one, and when its value was set.
type Secret struct {
	Name    string
	Updated time.Time
}

// List has the secrets of a scope, without their values.
func (s *Service) List(ctx context.Context, person int64, scope string) (out []Secret, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, person, scope, read, false)
		if err != nil {
			return err
		}
		out, err = names(ctx, tx, id)
		return err
	})
	return out, err
}

func names(ctx context.Context, tx pgx.Tx, scope int64) ([]Secret, error) {
	rows, err := tx.Query(ctx, "SELECT name, updated_at FROM secrets WHERE scope_id = $1 ORDER BY lower(name)", scope)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Secret])
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	found, err := s.Read(r.Context(), u.ID, q.Get("scope"), q.Get("key"), nil)
	if err != nil {
		return err
	}
	text := base64.StdEncoding.EncodeToString(found.Value)
	httpapi.JSON(w, http.StatusOK, compatible.WorkspaceGetSecretResponse{Key: &found.Name, Value: &text})
	return nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, u auth.User) error {
	found, err := s.List(r.Context(), u.ID, r.URL.Query().Get("scope"))
	if err != nil {
		return err
	}
	out := make([]compatible.WorkspaceSecretMetadata, len(found))
	for i, one := range found {
		out[i] = compatible.WorkspaceSecretMetadata{Key: &one.Name, LastUpdatedTimestamp: new(one.Updated.UnixMilli())}
	}
	httpapi.JSON(w, http.StatusOK, compatible.WorkspaceListSecretsResponse{Secrets: &out})
	return nil
}

func (s *Service) scopes(w http.ResponseWriter, r *http.Request, u auth.User) error {
	names, err := s.Scopes(r.Context(), u.ID)
	if err != nil {
		return err
	}
	backend := compatible.WorkspaceScopeBackendType("DATABRICKS")
	out := make([]compatible.WorkspaceSecretScope, len(names))
	for i, name := range names {
		out[i] = compatible.WorkspaceSecretScope{Name: &name, BackendType: &backend}
	}
	httpapi.JSON(w, http.StatusOK, compatible.WorkspaceListScopesResponse{Scopes: &out})
	return nil
}

// done is the answer of everything that changes something.
func done(w http.ResponseWriter, err error) error {
	if err == nil {
		httpapi.JSON(w, http.StatusOK, struct{}{})
	}
	return err
}

// asked returns the value that someone wants to save.
func asked(in compatible.SecretsPutSecretJSONRequestBody) (value []byte, err error) {
	if !keyName.MatchString(in.Key) {
		return nil, bad("A key has 1 to 128 letters, digits, dashes, underscores and dots.")
	}
	if (in.StringValue == nil) == (in.BytesValue == nil) {
		return nil, bad("Give either string_value or bytes_value.")
	}
	if in.StringValue != nil {
		value = []byte(*in.StringValue)
	} else if value, err = base64.StdEncoding.DecodeString(*in.BytesValue); err != nil {
		return nil, bad("bytes_value isn't Base64.")
	}
	if len(value) == 0 || len(value) > mostValue {
		return nil, bad("A value has 1 byte to 128 KiB.")
	}
	return value, nil
}

func (s *Service) put(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.SecretsPutSecretJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return done(w, s.save(ctx, u.ID, in, true))
}

// save keeps a value. Without replace, it refuses to change one that is there.
func (s *Service) save(ctx context.Context, person int64, in compatible.SecretsPutSecretJSONRequestBody, replace bool) error {
	return s.change(ctx, person, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, person, in.Scope, write, true)
		if err != nil {
			return err
		}
		value, err := asked(in)
		if err != nil {
			return err
		}
		if s.Key == nil {
			return noKey
		}
		if !replace {
			var there bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM secrets WHERE scope_id = $1 AND lower(name) = lower($2))", id, in.Key).Scan(&there); err != nil {
				return err
			}
			if there {
				return httpapi.Fail(http.StatusConflict, "The scope has a secret with this name.")
			}
		}
		box := s.Key.Seal(place(id, in.Key), value)
		changed, err := tx.Exec(ctx, "UPDATE secrets SET value = $3, updated_at = statement_timestamp() WHERE scope_id = $1 AND lower(name) = lower($2)", id, in.Key, box)
		if err != nil || changed.RowsAffected() > 0 {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM secrets WHERE scope_id = $1", id).Scan(&count); err != nil {
			return err
		}
		if count >= mostKeys {
			return full("A scope has 1,000 secrets at most.")
		}
		_, err = tx.Exec(ctx, "INSERT INTO secrets (scope_id, name, value, updated_at) VALUES ($1, $2, $3, statement_timestamp())", id, in.Key, box)
		return err
	})
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.SecretsDeleteSecretJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return done(w, s.change(ctx, u.ID, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, in.Scope, write, true)
		if err != nil {
			return err
		}
		gone, err := tx.Exec(ctx, "DELETE FROM secrets WHERE scope_id = $1 AND lower(name) = lower($2)", id, in.Key)
		if err == nil && gone.RowsAffected() == 0 {
			return noSecret
		}
		return err
	}))
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.SecretsCreateScopeJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	ok, err := access.Entitled(ctx, s.DB, u.ID, "allow-cluster-create")
	if err != nil {
		return err
	}
	switch {
	case !ok:
		return httpapi.Fail(http.StatusForbidden, "You may not make a scope. It needs the right to create clusters, which an administrator can give you or your group.")
	case !scopeName.MatchString(in.Scope):
		return bad("A scope's name has 1 to 128 letters, digits, dashes, underscores, dots and @.")
	case in.BackendAzureKeyvault != nil || in.ScopeBackendType != nil && *in.ScopeBackendType != "DATABRICKS":
		return bad("DataWell keeps secrets itself. It can't use another store yet.")
	case in.InitialManagePrincipal != nil && *in.InitialManagePrincipal != "" && *in.InitialManagePrincipal != "users":
		return bad("initial_manage_principal can only be users, which is everyone.")
	}
	var list []compatible.IamAccessControlRequest
	if in.InitialManagePrincipal != nil && *in.InitialManagePrincipal != "" {
		list = append(list, compatible.IamAccessControlRequest{GroupName: in.InitialManagePrincipal, PermissionLevel: new(manage)})
	}
	return done(w, s.change(ctx, u.ID, func(tx pgx.Tx) error {
		// One at a time, for the limit and so that two with one name can't meet.
		if _, err := tx.Exec(ctx, "LOCK TABLE secret_scopes IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		var taken bool
		var count int
		if err := tx.QueryRow(ctx, "SELECT coalesce(bool_or(lower(name) = lower($1)), false), count(*) FROM secret_scopes", in.Scope).Scan(&taken, &count); err != nil {
			return err
		}
		if taken {
			return &httpapi.Error{Status: http.StatusBadRequest, Code: "RESOURCE_ALREADY_EXISTS", Message: "This name is taken. Choose another one."}
		}
		if count >= mostScopes {
			return full("There can be 1,000 scopes at most.")
		}
		var id int64
		if err := tx.QueryRow(ctx, "INSERT INTO secret_scopes (name) VALUES ($1) RETURNING scope_id", in.Scope).Scan(&id); err != nil {
			return err
		}
		return access.New(ctx, tx, kind, strconv.FormatInt(id, 10), u.ID, list)
	}))
}

func (s *Service) drop(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.SecretsDeleteScopeJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return done(w, s.change(ctx, u.ID, func(tx pgx.Tx) error {
		id, err := find(ctx, tx, u.ID, in.Scope, manage, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM secret_scopes WHERE scope_id = $1", id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM objects WHERE kind = $1 AND id = $2::bigint::text", kind, id)
		return err
	}))
}

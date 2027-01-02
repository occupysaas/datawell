// Package access says who may do what with an object, and answers the compatible
// operations for permissions. The rules themselves are in the database function
// access_rank, so that lists, searches and exports can use them in a query.
//
// An item that adds a kind of object writes a migration with its rows in object_kinds and
// object_levels, and a row in objects for each new object. Then it calls Check.
package access

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Level is a name in object_levels.
type Level = compatible.IamPermissionLevel

const (
	manage = compatible.IamPermissionLevelCANMANAGE
	owner  = compatible.IamPermissionLevelISOWNER

	// workspaceLockKey is the single PostgreSQL advisory transaction lock shared
	// between internal/access and internal/workspace for folders and notebooks.
	// Moving, deleting, and changing permissions take it exclusively; creating
	// and saving share it.
	workspaceLockKey int64 = 0x64775f77735f6c6b
)

// LockWorkspace acquires DataWell's single workspace advisory lock for the
// duration of tx. Exclusive locks serialize moves, deletes, and permission
// changes against all workspace mutations; shared locks allow concurrent
// creates and saves while blocking behind exclusive operations.
func LockWorkspace(ctx context.Context, tx pgx.Tx, exclusive bool) error {
	if exclusive {
		_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", workspaceLockKey)
		return err
	}
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock_shared($1)", workspaceLockKey)
	return err
}

// Service answers the operations for permissions.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
}

// Routes adds the operations.
func (s *Service) Routes(mux *http.ServeMux) {
	const object = "/api/2.0/permissions/{request_object_type}/{request_object_id}"
	mux.HandleFunc("GET "+object, s.Auth.Require(s.get))
	mux.HandleFunc("PUT "+object, s.Auth.Require(s.set))
	mux.HandleFunc("PATCH "+object, s.Auth.Require(s.update))
	mux.HandleFunc("GET "+object+"/permissionLevels", s.Auth.Require(s.levels))
	mux.HandleFunc("GET /datawell/1/sharing/group", s.Auth.Require(s.groups))
	mux.HandleFunc("DELETE /datawell/1/sharing/{kind}/{objectId}", s.Auth.Require(s.remove))
}

// Querier is a pool or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var (
	missing = httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	refused = httpapi.Fail(http.StatusForbidden, "You may not do this. Ask someone who can manage it.")
)

// Check returns an error unless the person has the level, or a higher one, on the object.
// Whoever may do nothing with it learns nothing about it: the answer is the same as for
// an object that doesn't exist.
func Check(ctx context.Context, db Querier, person int64, kind, id string, level Level) error {
	var has, needs int
	if err := db.QueryRow(ctx, `SELECT access_rank($1, $2, $3), coalesce((SELECT rank FROM object_levels WHERE kind = $2 AND level = $4), 0)`,
		person, kind, id, string(level)).Scan(&has, &needs); err != nil {
		return err
	}
	switch {
	case has == 0:
		return missing
	case needs == 0:
		return errors.New(kind + " has no level " + string(level))
	case has < needs:
		return refused
	}
	return nil
}

// Entitled says whether the person has a right that isn't about one object.
func Entitled(ctx context.Context, db Querier, person int64, right string) (ok bool, err error) {
	return ok, db.QueryRow(ctx, "SELECT entitled($1, $2)", person, right).Scan(&ok)
}

func object(r *http.Request) (kind, id string) {
	return r.PathValue("request_object_type"), r.PathValue("request_object_id")
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, u auth.User) error {
	kind, id := object(r)
	var out compatible.IamObjectPermissions
	err := pgx.BeginTxFunc(r.Context(), s.DB, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	}, func(tx pgx.Tx) error {
		if err := permissionObject(r.Context(), tx, u.ID, kind, id); err != nil {
			return err
		}
		var err error
		out, err = readPermissions(r.Context(), tx, u.ID, kind, id)
		return err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func address(kind, id string) string { return "/" + kind + "/" + id }

// readPermissions lists who may do what, with what comes from the objects above.
// If person may not see an ancestor object, inherited permissions from that
// ancestor are still shown, but inherited_from_object omits which object it is.
func readPermissions(ctx context.Context, q Querier, person int64, kind, id string) (compatible.IamObjectPermissions, error) {
	rows, err := q.Query(ctx, `
		SELECT coalesce(u.email::text, ''), coalesce(u.application_id::text, ''), coalesce(group_name(g), ''),
			coalesce(u.display_name, ''), p.level, up.kind, up.id,
			access_rank($3, up.kind, up.id) > 0
		FROM object_and_parents($1, $2) up JOIN object_grants p ON p.kind = up.kind AND p.id = up.id
		LEFT JOIN users u USING (user_id) LEFT JOIN groups g USING (group_id)
		ORDER BY g.name NULLS FIRST, u.display_name, coalesce(u.user_id, g.group_id), (up.kind, up.id) = ($1, $2) DESC`, kind, id, person)
	if err != nil {
		return compatible.IamObjectPermissions{}, err
	}
	defer rows.Close()
	list := []compatible.IamAccessControlResponse{}
	last := ""
	for rows.Next() {
		var email, application, group, name, level, fromKind, fromID string
		var canSeeSource bool
		if err := rows.Scan(&email, &application, &group, &name, &level, &fromKind, &fromID, &canSeeSource); err != nil {
			return compatible.IamObjectPermissions{}, err
		}
		if who := email + "\x00" + application + "\x00" + group; who != last || len(list) == 0 {
			last = who
			list = append(list, compatible.IamAccessControlResponse{
				UserName: text(email), ServicePrincipalName: text(application), GroupName: text(group), DisplayName: text(name),
				AllPermissions: &[]compatible.IamPermission{},
			})
		}
		inherited := fromKind != kind || fromID != id
		p := compatible.IamPermission{PermissionLevel: new(Level(level)), Inherited: &inherited}
		if inherited && canSeeSource {
			p.InheritedFromObject = &[]string{address(fromKind, fromID)}
		}
		all := list[len(list)-1].AllPermissions
		*all = append(*all, p)
	}
	if err := rows.Err(); err != nil {
		return compatible.IamObjectPermissions{}, err
	}
	// Administrators can manage everything, and nobody can take that away.
	list = append(list, compatible.IamAccessControlResponse{GroupName: new("admins"), AllPermissions: &[]compatible.IamPermission{
		{PermissionLevel: new(Level(manage)), Inherited: new(true), InheritedFromObject: &[]string{"/" + kind + "/"}},
	}})
	var kindType string
	if err := q.QueryRow(ctx, "SELECT type FROM object_kinds WHERE kind = $1", kind).Scan(&kindType); err != nil {
		return compatible.IamObjectPermissions{}, err
	}
	return compatible.IamObjectPermissions{ObjectId: new(address(kind, id)), ObjectType: &kindType, AccessControlList: &list}, nil
}

func text(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *Service) set(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.PermissionsSetJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	return s.setTo(w, r, u, in.AccessControlList, true)
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.PermissionsUpdateJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	return s.setTo(w, r, u, in.AccessControlList, false)
}

// setTo gives levels to people and groups. replace first takes away what others have,
// except from the owner, so that an object always has one.
func (s *Service) setTo(w http.ResponseWriter, r *http.Request, u auth.User, list *[]compatible.IamAccessControlRequest, replace bool) error {
	ctx := r.Context()
	kind, id := object(r)
	out, err := s.change(ctx, u, kind, id, func(tx pgx.Tx) error {
		if list != nil {
			if err := know(ctx, tx, *list); err != nil {
				return err
			}
		}
		if replace {
			if _, err := tx.Exec(ctx, "DELETE FROM object_grants WHERE kind = $1 AND id = $2 AND level <> $3", kind, id, string(owner)); err != nil {
				return err
			}
		}
		if list != nil {
			return give(ctx, tx, kind, id, *list)
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// know locks everyone who is named. That comes first: removing an account takes the account
// and then what it may do, and the other way around the two would wait for each other.
func know(ctx context.Context, tx pgx.Tx, list []compatible.IamAccessControlRequest) error {
	for _, entry := range list {
		if _, _, err := named(ctx, tx, entry); err != nil {
			return err
		}
	}
	return nil
}

func give(ctx context.Context, tx pgx.Tx, kind, id string, list []compatible.IamAccessControlRequest) error {
	for _, entry := range list {
		if err := grant(ctx, tx, kind, id, entry); err != nil {
			return err
		}
	}
	return nil
}

// New records an object that tx makes: who owns it, with the best level that its kind has,
// and who else may use it from the start.
func New(ctx context.Context, tx pgx.Tx, kind, id string, person int64, list []compatible.IamAccessControlRequest) error {
	if err := know(ctx, tx, list); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO objects (kind, id) VALUES ($1, $2)", kind, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO object_grants (kind, id, level, user_id)
		SELECT $1, $2, level, $3 FROM object_levels WHERE kind = $1 ORDER BY rank DESC LIMIT 1`, kind, id, person); err != nil {
		return err
	}
	return give(ctx, tx, kind, id, list)
}

// remove takes away what one person or group has, and leaves everyone else as they are.
// The compatible operations can only replace the whole list, which could undo what
// someone else changes at the same time.
func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx, q := r.Context(), r.URL.Query()
	kind, id := r.PathValue("kind"), r.PathValue("objectId")
	if _, err := s.change(ctx, u, kind, id, func(tx pgx.Tx) error {
		user, group, err := named(ctx, tx, compatible.IamAccessControlRequest{
			UserName: text(q.Get("userName")), GroupName: text(q.Get("groupName")), ServicePrincipalName: text(q.Get("servicePrincipalName")),
		})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM object_grants WHERE kind = $1 AND id = $2 AND (user_id = $3 OR group_id = $4) AND level <> $5", kind, id, user, group, string(owner))
		return err
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// change lets edit change who may do what with an object, while nobody else does.
func (s *Service) change(ctx context.Context, u auth.User, kind, id string, edit func(tx pgx.Tx) error) (out compatible.IamObjectPermissions, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		// Workspace permissions inherit from every folder above; take the
		// workspace lock exclusively before locking the row and checking rights.
		if kind == "directories" || kind == "notebooks" || kind == "files" {
			if err := LockWorkspace(ctx, tx, true); err != nil {
				return err
			}
		}
		// One change to an object at a time. Check again what the person may do after waiting.
		if _, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind = $1 AND id = $2 FOR UPDATE", kind, id); err != nil {
			return err
		}
		if err := permissionObject(ctx, tx, u.ID, kind, id); err != nil {
			return err
		}
		// /Shared permissions may only be changed by administrators, and everyone
		// always keeps at least CAN_READ on /Shared.
		isShared := false
		if kind == "directories" {
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM workspace_objects o
					JOIN workspace_objects r ON r.object_id = o.parent_id
					WHERE o.kind = 'directories' AND o.object_id::text = $1
					  AND o.name = 'Shared' AND r.parent_id IS NULL AND r.name = ''
				)`, id).Scan(&isShared); err != nil {
				return err
			}
			if isShared {
				var isAdmin bool
				if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE user_id = $1 AND active AND administrator)", u.ID).Scan(&isAdmin); err != nil {
					return err
				}
				if !isAdmin {
					return httpapi.Fail(http.StatusForbidden, "Only administrators may change permissions on /Shared.")
				}
			}
		}
		if err := edit(tx); err != nil {
			return err
		}
		if isShared {
			if _, err := tx.Exec(ctx, `
				INSERT INTO object_grants (kind, id, level, group_id)
				SELECT $1, $2, 'CAN_READ', group_id FROM groups WHERE built_in = 'everyone'
				ON CONFLICT (kind, id, user_id, group_id) DO NOTHING`, kind, id); err != nil {
				return err
			}
		}
		out, err = readPermissions(ctx, tx, u.ID, kind, id)
		return err
	})
	return out, err
}

func oneName(entry compatible.IamAccessControlRequest) error {
	names := 0
	for _, name := range []*string{entry.UserName, entry.GroupName, entry.ServicePrincipalName} {
		if name != nil && *name != "" {
			names++
		}
	}
	if names != 1 {
		return httpapi.Fail(http.StatusBadRequest, "Name one of user_name, group_name and service_principal_name in each entry.")
	}
	return nil
}

// named finds the one person or group that an entry names. Until tx ends, nobody can
// remove that person's account, which would leave behind what tx gives them.
func named(ctx context.Context, tx pgx.Tx, entry compatible.IamAccessControlRequest) (user, group *int64, err error) {
	if err := oneName(entry); err != nil {
		return nil, nil, err
	}
	switch {
	case entry.GroupName != nil && *entry.GroupName != "":
		err = tx.QueryRow(ctx, "SELECT group_id FROM groups g WHERE lower(group_name(g)) = lower($1)", *entry.GroupName).Scan(&group)
	case entry.UserName != nil && *entry.UserName != "":
		err = tx.QueryRow(ctx, "SELECT user_id FROM users WHERE email_matches(email, $1) AND NOT removed FOR SHARE", *entry.UserName).Scan(&user)
	default:
		err = tx.QueryRow(ctx, "SELECT user_id FROM users WHERE application_id::text = lower($1) AND NOT removed FOR SHARE", *entry.ServicePrincipalName).Scan(&user)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, httpapi.Fail(http.StatusBadRequest, "Someone in access_control_list doesn't exist.")
	}
	if err != nil {
		return nil, nil, err
	}
	return user, group, nil
}

func grant(ctx context.Context, tx pgx.Tx, kind, id string, entry compatible.IamAccessControlRequest) error {
	if err := oneName(entry); err != nil {
		return err
	}
	level := manage
	if entry.PermissionLevel != nil {
		level = *entry.PermissionLevel
	}
	var known bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM object_levels WHERE kind = $1 AND level = $2)", kind, string(level)).Scan(&known); err != nil {
		return err
	}
	if !known || entry.PermissionLevel == nil {
		return httpapi.Fail(http.StatusBadRequest, "Use a permission_level that this kind of object has.")
	}
	if entry.GroupName != nil && *entry.GroupName != "" {
		if strings.EqualFold(*entry.GroupName, "admins") {
			if level != manage {
				return httpapi.Fail(http.StatusBadRequest, "Administrators can manage everything. That can't be changed.")
			}
			return nil // they already can
		}
		if level == owner {
			return httpapi.Fail(http.StatusBadRequest, "A group can't be the owner.")
		}
	}
	user, group, err := named(ctx, tx, entry)
	if err != nil {
		return err
	}
	var owns bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM object_grants WHERE kind = $1 AND id = $2 AND user_id = $3 AND level = $4)", kind, id, user, string(owner)).Scan(&owns); err != nil {
		return err
	}
	if level == owner {
		// There is one owner, so this hands the object over.
		if _, err := tx.Exec(ctx, "DELETE FROM object_grants WHERE kind = $1 AND id = $2 AND level = $3 AND user_id <> $4", kind, id, string(owner), user); err != nil {
			return err
		}
	} else if owns {
		return httpapi.Fail(http.StatusBadRequest, "The owner can already do everything. Name another owner first.")
	}
	_, err = tx.Exec(ctx, `INSERT INTO object_grants (kind, id, level, user_id, group_id) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (kind, id, user_id, group_id) DO UPDATE SET level = excluded.level`, kind, id, string(level), user, group)
	return err
}

// groups names the groups that someone can share with, as the operations for permissions
// call them: everyone, and their own. Administrators see all.
func (s *Service) groups(w http.ResponseWriter, r *http.Request, u auth.User) error {
	rows, err := s.DB.Query(r.Context(), `SELECT group_name(g), g.built_in IS NOT NULL FROM groups g WHERE g.built_in IS DISTINCT FROM 'administrators' AND (g.built_in = 'everyone'
		OR EXISTS (SELECT FROM users WHERE user_id = $1 AND active AND administrator) OR group_id IN (SELECT group_id FROM group_people WHERE user_id = $1))
		ORDER BY g.built_in IS NULL, lower(g.name), group_id`, u.ID)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (g api.SharingGroup, err error) {
		return g, row.Scan(&g.Name, &g.Everyone)
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, api.SharingGroups{Values: all})
	return nil
}

var descriptions = map[Level]string{
	compatible.IamPermissionLevelCANUSE:      "Use it",
	compatible.IamPermissionLevelCANREAD:     "Look at it",
	compatible.IamPermissionLevelCANATTACHTO: "See it and how it is doing",
	compatible.IamPermissionLevelCANRESTART:  "Also start and terminate it",
	compatible.IamPermissionLevelCANRUN:      "Look at it and run it",
	compatible.IamPermissionLevelCANEDIT:     "Run and change it",
	compatible.IamPermissionLevelCANMANAGE:   "Everything, and decide who else may use it",
	compatible.IamPermissionLevelISOWNER:     "It belongs to them",
}

func (s *Service) levels(w http.ResponseWriter, r *http.Request, u auth.User) error {
	kind, id := object(r)
	var list []compatible.IamPermissionsDescription
	err := pgx.BeginTxFunc(r.Context(), s.DB, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	}, func(tx pgx.Tx) error {
		if err := permissionObject(r.Context(), tx, u.ID, kind, id); err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), "SELECT level FROM object_levels WHERE kind = $1 ORDER BY rank", kind)
		if err != nil {
			return err
		}
		list, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (compatible.IamPermissionsDescription, error) {
			var level Level
			err := row.Scan(&level)
			return compatible.IamPermissionsDescription{PermissionLevel: &level, Description: text(descriptions[level])}, err
		})
		return err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, compatible.IamGetPermissionLevelsResponse{PermissionLevels: &list})
	return nil
}

func permissionObject(ctx context.Context, tx pgx.Tx, person int64, kind, id string) error {
	if kind == "secret-scopes" { // they have operations of their own, with other levels
		return missing
	}
	if kind == "jobs" {
		var hidden bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM jobs WHERE submitted AND job_id::text=$1)", id).Scan(&hidden); err != nil {
			return err
		}
		if hidden {
			return missing
		}
	}
	return Check(ctx, tx, person, kind, id, manage)
}

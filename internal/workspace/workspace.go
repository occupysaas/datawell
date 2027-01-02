// Package workspace implements DataWell's workspace folders, files, notebooks,
// full-copy version history, and hierarchical permissions (B1).
package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/workspace/notebook"
)

const (
	kindDirectory = "directories"
	kindFile      = "files"
	kindNotebook  = "notebooks"

	canRead   = compatible.IamPermissionLevelCANREAD
	canEdit   = compatible.IamPermissionLevelCANEDIT
	canManage = compatible.IamPermissionLevelCANMANAGE

	maxSegmentRunes  = 255
	maxContentBytes  = 10 << 20 // 10 MiB after base64 decoding
	maxImportBody    = 15 << 20 // 15 MiB request body limit for import / save
	retentionKeepMax = 100
)

// Service answers compatible (/api/2.0/workspace/*) and native (/datawell/1/workspace/*)
// operations for folders, notebooks, and version history.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
}

// Routes registers all workspace endpoints on mux.
func (s *Service) Routes(mux *http.ServeMux) {
	const compat = "/api/2.0/workspace/"
	mux.HandleFunc("POST "+compat+"mkdirs", s.Auth.Require(s.mkdirs))
	mux.HandleFunc("GET "+compat+"list", s.Auth.Require(s.list))
	mux.HandleFunc("GET "+compat+"get-status", s.Auth.Require(s.getStatus))
	mux.HandleFunc("POST "+compat+"import", s.Auth.Require(s.importObject))
	mux.HandleFunc("GET "+compat+"export", s.Auth.Require(s.exportObject))
	mux.HandleFunc("POST "+compat+"delete", s.Auth.Require(s.deleteObject))

	const native = "/datawell/1/workspace/"
	mux.HandleFunc("GET "+native+"shared", s.Auth.Require(s.listShared))
	mux.HandleFunc("GET "+native+"find", s.Auth.Require(s.find))
	mux.HandleFunc("POST "+native+"objects/{objectId}/move", s.Auth.Require(s.moveObject))
	mux.HandleFunc("PUT "+native+"objects/{objectId}/content", s.Auth.Require(s.saveContent))
	mux.HandleFunc("GET "+native+"objects/{objectId}/versions", s.Auth.Require(s.listVersions))
	mux.HandleFunc("GET "+native+"objects/{objectId}/versions/{version}", s.Auth.Require(s.getVersion))
	mux.HandleFunc("POST "+native+"objects/{objectId}/versions/{version}/restore", s.Auth.Require(s.restoreVersion))
}

type wsObject struct {
	ID             int64
	Kind           string
	ParentID       *int64
	Name           string
	Language       string
	CreatedAt      time.Time
	ModifiedAt     time.Time
	CurrentVersion int
	SizeBytes      int64
	Path           string
}

type systemRoots struct {
	rootID   int64
	usersID  int64
	sharedID int64
}

func (r systemRoots) isSystem(id int64) bool {
	return id == r.rootID || id == r.usersID || id == r.sharedID
}

// isVirtualRoot reports whether id is / or /Users, which always exist, have no
// row in objects (so no permissions that pass down), and are readable by everyone.
func (r systemRoots) isVirtualRoot(id int64) bool {
	return id == r.rootID || id == r.usersID
}

// objectParent returns the (parent_kind, parent_id) values to store in A1's
// objects table for a child of folderID. Children of / and /Users have NULL
// parents in objects because / and /Users have no row in objects.
func (r systemRoots) objectParent(folderID int64) (parentKind, parentID *string) {
	if r.isVirtualRoot(folderID) {
		return nil, nil
	}
	k := kindDirectory
	id := strconv.FormatInt(folderID, 10)
	return &k, &id
}

func loadRoots(ctx context.Context, q access.Querier) (systemRoots, error) {
	var r systemRoots
	if err := q.QueryRow(ctx, `
		SELECT
			(SELECT object_id FROM workspace_objects WHERE parent_id IS NULL AND name = ''),
			(SELECT object_id FROM workspace_objects WHERE parent_id = (SELECT object_id FROM workspace_objects WHERE parent_id IS NULL AND name = '') AND name = 'Users'),
			(SELECT object_id FROM workspace_objects WHERE parent_id = (SELECT object_id FROM workspace_objects WHERE parent_id IS NULL AND name = '') AND name = 'Shared')
	`).Scan(&r.rootID, &r.usersID, &r.sharedID); err != nil {
		return systemRoots{}, err
	}
	return r, nil
}

// parsePath normalizes and validates a workspace path.
// /Workspace/... is mapped identically to /...; a single trailing slash is
// ignored; consecutive slashes ("//"), control characters, Unicode bidi
// overrides, empty segments, ".", "..", and segments exceeding 255 runes are
// rejected.
func parsePath(raw string) (canonical string, segments []string, err error) {
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return "", nil, bad("Path must start with '/'.")
	}
	if !utf8.ValidString(raw) {
		return "", nil, bad("Path must be valid UTF-8.")
	}
	if strings.Contains(raw, "//") {
		return "", nil, bad("Path must not contain consecutive slashes.")
	}
	if raw != "/" && strings.HasSuffix(raw, "/") {
		raw = strings.TrimSuffix(raw, "/")
	}
	if raw == "/Workspace" {
		return "/", nil, nil
	}
	if strings.HasPrefix(raw, "/Workspace/") {
		raw = strings.TrimPrefix(raw, "/Workspace")
	}
	if raw == "/" {
		return "/", nil, nil
	}
	parts := strings.Split(raw[1:], "/")
	for _, seg := range parts {
		if err := validateSegment(seg); err != nil {
			return "", nil, err
		}
	}
	return "/" + strings.Join(parts, "/"), parts, nil
}

// SamePath gives all ways to write a valid path the same form. Others stay as they are.
func SamePath(path string) string {
	if same, _, err := parsePath(path); err == nil {
		return same
	}
	return path
}

func validateSegment(seg string) error {
	if seg == "" {
		return bad("Path must not contain empty segments.")
	}
	if seg == "." || seg == ".." {
		return bad("Names '.' and '..' are not allowed.")
	}
	if utf8.RuneCountInString(seg) > maxSegmentRunes {
		return bad("Names can be at most 255 characters long.")
	}
	for _, r := range seg {
		if r < 0x20 || r == 0x7f || r == '/' {
			return bad("Names must not contain '/' or control characters.")
		}
		if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f {
			return bad("Names must not contain bidirectional control characters.")
		}
	}
	return nil
}

func bad(msg string) *httpapi.Error {
	return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_PARAMETER_VALUE", Message: msg}
}

func notFound() *httpapi.Error {
	return &httpapi.Error{Status: http.StatusNotFound, Code: "RESOURCE_DOES_NOT_EXIST", Message: "There is no such object, or you may not see it."}
}

func forbidden(msg string) *httpapi.Error {
	if msg == "" {
		msg = "You may not do this. Ask someone who can manage it."
	}
	return &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: msg}
}

func alreadyExists(msg string) *httpapi.Error {
	return &httpapi.Error{Status: http.StatusBadRequest, Code: "RESOURCE_ALREADY_EXISTS", Message: msg}
}

func dirNotEmpty() *httpapi.Error {
	return &httpapi.Error{Status: http.StatusBadRequest, Code: "DIRECTORY_NOT_EMPTY", Message: "This folder is not empty. Set recursive to delete everything in it."}
}

func conflict(msg string) *httpapi.Error {
	return &httpapi.Error{Status: http.StatusConflict, Code: "RESOURCE_CONFLICT", Message: msg}
}

// homeName returns the user's home folder name: email for people, application_id
// for service accounts.
func homeName(ctx context.Context, q access.Querier, userID int64) (string, error) {
	var name string
	err := q.QueryRow(ctx, "SELECT coalesce(email::text, application_id::text, '') FROM users WHERE user_id = $1", userID).Scan(&name)
	return name, err
}

// ensureHomeFolder lazily creates /Users/<homeName> on a user's first workspace
// call, granting them CAN_MANAGE on it.
func (s *Service) ensureHomeFolder(ctx context.Context, u auth.User) error {
	name, err := homeName(ctx, s.DB, u.ID)
	if err != nil || name == "" {
		return err
	}
	roots, err := loadRoots(ctx, s.DB)
	if err != nil {
		return err
	}
	var exists bool
	if err := s.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM workspace_objects WHERE parent_id = $1 AND name = $2)", roots.usersID, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := access.LockWorkspace(ctx, tx, false); err != nil {
			return err
		}
		var id int64
		err := tx.QueryRow(ctx, `
			INSERT INTO workspace_objects (kind, parent_id, name, creator_id)
			VALUES ('directories', $1, $2, $3)
			ON CONFLICT (parent_id, name) DO NOTHING
			RETURNING object_id`, roots.usersID, name, u.ID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // created concurrently by another request
		}
		if err != nil {
			return err
		}
		idStr := strconv.FormatInt(id, 10)
		// /Users has no row in objects, so home folders have NULL parent in objects.
		if _, err := tx.Exec(ctx, `
			INSERT INTO objects (kind, id, parent_kind, parent_id)
			VALUES ('directories', $1, NULL, NULL)`, idStr); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO object_grants (kind, id, level, user_id)
			VALUES ('directories', $1, 'CAN_MANAGE', $2)`, idStr, u.ID)
		return err
	})
}

// resolvePath walks segments from root and returns the object if it exists.
func resolvePath(ctx context.Context, q access.Querier, roots systemRoots, segments []string) (wsObject, bool, error) {
	curID := roots.rootID
	if len(segments) == 0 {
		obj, ok, err := getObjectByID(ctx, q, curID)
		if ok {
			obj.Path = "/"
		}
		return obj, ok, err
	}
	for _, seg := range segments {
		var nextID int64
		err := q.QueryRow(ctx, "SELECT object_id FROM workspace_objects WHERE parent_id = $1 AND name = $2", curID, seg).Scan(&nextID)
		if errors.Is(err, pgx.ErrNoRows) {
			return wsObject{}, false, nil
		}
		if err != nil {
			return wsObject{}, false, err
		}
		curID = nextID
	}
	obj, ok, err := getObjectByID(ctx, q, curID)
	if ok {
		obj.Path = "/" + strings.Join(segments, "/")
	}
	return obj, ok, err
}

func getObjectByID(ctx context.Context, q access.Querier, id int64) (wsObject, bool, error) {
	var o wsObject
	err := q.QueryRow(ctx, `
		SELECT o.object_id, o.kind, o.parent_id, o.name,
		       coalesce(v.language, ''),
		       o.created_at, o.modified_at, o.current_version,
		       coalesce(c.size_bytes, 0)
		FROM workspace_objects o
		LEFT JOIN workspace_versions v ON v.object_id = o.object_id AND v.version = o.current_version
		LEFT JOIN workspace_contents c ON c.content_hash = v.content_hash
		WHERE o.object_id = $1`, id).Scan(
		&o.ID, &o.Kind, &o.ParentID, &o.Name, &o.Language, &o.CreatedAt, &o.ModifiedAt, &o.CurrentVersion, &o.SizeBytes,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return wsObject{}, false, nil
	}
	if err != nil {
		return wsObject{}, false, err
	}
	return o, true, nil
}

// buildPath computes the canonical absolute path of objectID by walking parents.
func buildPath(ctx context.Context, q access.Querier, objectID int64) (string, error) {
	var full string
	err := q.QueryRow(ctx, `
		WITH RECURSIVE up AS (
			SELECT object_id, parent_id, name, 0 AS depth
			FROM workspace_objects WHERE object_id = $1
			UNION ALL
			SELECT p.object_id, p.parent_id, p.name, up.depth + 1
			FROM workspace_objects p JOIN up ON p.object_id = up.parent_id
		)
		SELECT coalesce('/' || string_agg(name, '/' ORDER BY depth DESC) FILTER (WHERE name <> ''), '/')
		FROM up`, objectID).Scan(&full)
	return full, err
}

func objectInfo(o wsObject) compatible.WorkspaceObjectInfo {
	objType := compatible.WorkspaceObjectTypeDIRECTORY
	if o.Kind == kindNotebook {
		objType = compatible.WorkspaceObjectTypeNOTEBOOK
	} else if o.Kind == kindFile {
		objType = compatible.WorkspaceObjectTypeFILE
	}
	id := o.ID
	resID := strconv.FormatInt(o.ID, 10)
	p := o.Path
	created := o.CreatedAt.UnixMilli()
	modified := o.ModifiedAt.UnixMilli()
	info := compatible.WorkspaceObjectInfo{
		ObjectId:   &id,
		ResourceId: &resID,
		ObjectType: &objType,
		Path:       &p,
		CreatedAt:  &created,
		ModifiedAt: &modified,
	}
	if o.Kind == kindNotebook && o.Language != "" {
		lang := compatible.WorkspaceLanguage(o.Language)
		info.Language = &lang
	}
	if o.Kind != kindDirectory {
		sz := o.SizeBytes
		info.Size = &sz
	}
	return info
}

func readTx(ctx context.Context, db *pgxpool.Pool, fn func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, db, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	}, fn)
}

// isActiveAdmin re-reads administrator and active status inside a transaction
// after acquiring the workspace lock (matching access.Check).
func isActiveAdmin(ctx context.Context, q access.Querier, userID int64) (bool, error) {
	var admin bool
	err := q.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE user_id = $1 AND active AND administrator)", userID).Scan(&admin)
	return admin, err
}

func checkCanCreateInFolder(ctx context.Context, q access.Querier, roots systemRoots, u auth.User, folderID int64) error {
	if folderID == roots.usersID {
		return forbidden("New items cannot be created directly inside /Users.")
	}
	if folderID == roots.rootID {
		admin, err := isActiveAdmin(ctx, q, u.ID)
		if err != nil {
			return err
		}
		if !admin {
			return forbidden("Only administrators can create items directly in /.")
		}
		return nil
	}
	return access.Check(ctx, q, u.ID, kindDirectory, strconv.FormatInt(folderID, 10), canEdit)
}

func checkNotReservedRootName(roots systemRoots, parentID int64, name string) error {
	if parentID == roots.rootID && name == "Workspace" {
		return bad("Nothing in '/' can be named 'Workspace'.")
	}
	return nil
}

// lockObjectRow takes FOR UPDATE on a single row in objects after the
// transaction already holds the workspace advisory lock, serializing concurrent
// edits to the same object.
func lockObjectRow(ctx context.Context, tx pgx.Tx, kind, id string) error {
	_, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind = $1 AND id = $2 FOR UPDATE", kind, id)
	return err
}

// ensureContentBlobLockedTx inserts a content blob if absent and acquires a
// FOR KEY SHARE lock on it so concurrent garbage collection cannot delete the
// blob before workspace_versions references it.
func ensureContentBlobLockedTx(ctx context.Context, tx pgx.Tx, hashBytes, storedBytes []byte) error {
	for {
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_contents (content_hash, content, size_bytes)
			VALUES ($1, $2, $3) ON CONFLICT (content_hash) DO NOTHING`,
			hashBytes, storedBytes, int64(len(storedBytes))); err != nil {
			return err
		}
		var ok bool
		err := tx.QueryRow(ctx, `
			SELECT true FROM workspace_contents WHERE content_hash = $1 FOR KEY SHARE`,
			hashBytes).Scan(&ok)
		if err == nil && ok {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
}

// ---------------------------------------------------------------------------
// Compatible API: POST /api/2.0/workspace/mkdirs
// ---------------------------------------------------------------------------

func (s *Service) mkdirs(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.WorkspaceMkdirsJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	_, segments, err := parsePath(in.Path)
	if err != nil {
		return err
	}
	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	if len(segments) == 0 {
		httpapi.JSON(w, http.StatusOK, map[string]any{})
		return nil
	}

	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if err := access.LockWorkspace(ctx, tx, false); err != nil {
			return err
		}
		admin, err := isActiveAdmin(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		if err := checkNotReservedRootName(roots, roots.rootID, segments[0]); err != nil {
			return err
		}
		parentID := roots.rootID
		for i, seg := range segments {
			var childID int64
			var childKind string
			err := tx.QueryRow(ctx, "SELECT object_id, kind FROM workspace_objects WHERE parent_id = $1 AND name = $2", parentID, seg).Scan(&childID, &childKind)
			if err == nil {
				if childKind != kindDirectory {
					// Hidden folders on the way: if the parent folder is hidden,
					// return 404 before saying anything about what exists below it.
					if !roots.isVirtualRoot(parentID) {
						if err := access.Check(ctx, tx, u.ID, kindDirectory, strconv.FormatInt(parentID, 10), canRead); err != nil {
							return notFound()
						}
					}
					if err := access.Check(ctx, tx, u.ID, childKind, strconv.FormatInt(childID, 10), canRead); err != nil {
						if i == len(segments)-1 {
							if parentID == roots.usersID {
								return forbidden("New items cannot be created directly inside /Users.")
							}
							if parentID == roots.rootID && !admin {
								return forbidden("Only administrators can create items directly in /.")
							}
						}
						return err
					}
					return alreadyExists("An object that is not a folder already exists at this path.")
				}
				if i == len(segments)-1 {
					if !roots.isVirtualRoot(childID) {
						if err := access.Check(ctx, tx, u.ID, kindDirectory, strconv.FormatInt(childID, 10), canRead); err != nil {
							if parentID == roots.usersID {
								return forbidden("New items cannot be created directly inside /Users.")
							}
							if parentID == roots.rootID && !admin {
								return forbidden("Only administrators can create items directly in /.")
							}
							return err
						}
					}
					return nil
				}
				parentID = childID
				continue
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			// Creating missing folder under parentID.
			// For a path through a missing folder under /Users or (for non-admins) /,
			// answer 404 so hidden folders and non-existent folders are indistinguishable.
			if (parentID == roots.usersID || (parentID == roots.rootID && !admin)) && i < len(segments)-1 {
				return notFound()
			}
			if err := checkCanCreateInFolder(ctx, tx, roots, u, parentID); err != nil {
				return err
			}
			var newID int64
			if err := tx.QueryRow(ctx, `
				INSERT INTO workspace_objects (kind, parent_id, name, creator_id)
				VALUES ('directories', $1, $2, $3)
				ON CONFLICT (parent_id, name) DO NOTHING
				RETURNING object_id`, parentID, seg, u.ID).Scan(&newID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					// Created concurrently by another shared-lock caller; re-read.
					if err := tx.QueryRow(ctx, "SELECT object_id, kind FROM workspace_objects WHERE parent_id = $1 AND name = $2", parentID, seg).Scan(&childID, &childKind); err != nil {
						return err
					}
					if childKind != kindDirectory {
						if err := access.Check(ctx, tx, u.ID, childKind, strconv.FormatInt(childID, 10), canRead); err != nil {
							return err
						}
						return alreadyExists("An object that is not a folder already exists at this path.")
					}
					parentID = childID
					continue
				}
				return mapUniqueConflict(err)
			}
			newIDStr := strconv.FormatInt(newID, 10)
			pKind, pID := roots.objectParent(parentID)
			if _, err := tx.Exec(ctx, `
				INSERT INTO objects (kind, id, parent_kind, parent_id)
				VALUES ('directories', $1, $2, $3)`, newIDStr, pKind, pID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO object_grants (kind, id, level, user_id)
				VALUES ('directories', $1, 'CAN_MANAGE', $2)`, newIDStr, u.ID); err != nil {
				return err
			}
			parentID = newID
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

// ---------------------------------------------------------------------------
// Compatible API: GET /api/2.0/workspace/get-status
// ---------------------------------------------------------------------------

func (s *Service) getStatus(w http.ResponseWriter, r *http.Request, u auth.User) error {
	rawPath := r.URL.Query().Get("path")
	_, segments, err := parsePath(rawPath)
	if err != nil {
		return err
	}
	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	ctx := r.Context()
	var info compatible.WorkspaceObjectInfo
	err = readTx(ctx, s.DB, func(tx pgx.Tx) error {
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := resolvePath(ctx, tx, roots, segments)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if !roots.isVirtualRoot(obj.ID) {
			if err := access.Check(ctx, tx, u.ID, obj.Kind, strconv.FormatInt(obj.ID, 10), canRead); err != nil {
				return err
			}
		}
		info = objectInfo(obj)
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, info)
	return nil
}

// ---------------------------------------------------------------------------
// Compatible API: GET /api/2.0/workspace/list
// ---------------------------------------------------------------------------

func (s *Service) list(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	rawPath := q.Get("path")
	canonical, segments, err := parsePath(rawPath)
	if err != nil {
		return err
	}
	var modifiedAfter *time.Time
	if rawAfter := q.Get("notebooks_modified_after"); rawAfter != "" {
		ms, parseErr := strconv.ParseInt(rawAfter, 10, 64)
		if parseErr != nil {
			return bad("notebooks_modified_after must be an integer timestamp in milliseconds.")
		}
		t := time.UnixMilli(ms)
		modifiedAfter = &t
	}
	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	ctx := r.Context()
	items := []compatible.WorkspaceObjectInfo{}
	err = readTx(ctx, s.DB, func(tx pgx.Tx) error {
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := resolvePath(ctx, tx, roots, segments)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if !roots.isVirtualRoot(obj.ID) {
			if err := access.Check(ctx, tx, u.ID, obj.Kind, strconv.FormatInt(obj.ID, 10), canRead); err != nil {
				return err
			}
		}
		if obj.Kind != kindDirectory {
			if obj.Kind != kindNotebook || modifiedAfter == nil || !obj.ModifiedAt.Before(*modifiedAfter) {
				items = append(items, objectInfo(obj))
			}
			return nil
		}

		rows, err := tx.Query(ctx, `
			SELECT o.object_id, o.kind, o.parent_id, o.name,
			       coalesce(v.language, ''),
			       o.created_at, o.modified_at, o.current_version,
			       coalesce(c.size_bytes, 0)
			FROM workspace_objects o
			LEFT JOIN workspace_versions v ON v.object_id = o.object_id AND v.version = o.current_version
			LEFT JOIN workspace_contents c ON c.content_hash = v.content_hash
			WHERE o.parent_id = $1
			  AND (o.object_id = $2 OR access_rank($3, o.kind, o.object_id::text) > 0)
			  AND ($4::timestamptz IS NULL OR o.kind <> 'notebooks' OR o.modified_at >= $4)
			ORDER BY o.name COLLATE "C"`, obj.ID, roots.usersID, u.ID, modifiedAfter)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var child wsObject
			if err := rows.Scan(&child.ID, &child.Kind, &child.ParentID, &child.Name, &child.Language, &child.CreatedAt, &child.ModifiedAt, &child.CurrentVersion, &child.SizeBytes); err != nil {
				return err
			}
			if canonical == "/" {
				child.Path = "/" + child.Name
			} else {
				child.Path = canonical + "/" + child.Name
			}
			items = append(items, objectInfo(child))
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, compatible.WorkspaceListResponse{Objects: &items})
	return nil
}

// ---------------------------------------------------------------------------
// Compatible API: POST /api/2.0/workspace/import
// ---------------------------------------------------------------------------

func readLargeJSON[T any](w http.ResponseWriter, r *http.Request, limit int64) (T, error) {
	var body T
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	err := dec.Decode(&body)
	if err == nil {
		if _, err = dec.Token(); err == io.EOF {
			return body, nil
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return body, &httpapi.Error{Status: http.StatusRequestEntityTooLarge, Code: "MAX_REQUEST_SIZE_EXCEEDED", Message: "Content exceeds the 10 MiB limit."}
	}
	return body, bad("The request body is not valid JSON for this operation.")
}

func refuseUnsupportedFormat(format string) error {
	switch format {
	case "RAW", "DBC", "HTML", "R_MARKDOWN":
		return bad(fmt.Sprintf("Format %s is not supported. Use SOURCE, JUPYTER, or AUTO.", format))
	default:
		return bad(fmt.Sprintf("Unknown format %q. Use SOURCE, JUPYTER, or AUTO.", format))
	}
}

func checkFileName(name string) error {
	if !strings.HasSuffix(name, ".py") && !strings.HasSuffix(name, ".sql") {
		return bad("DataWell keeps only files whose names end in .py or .sql, with the format RAW or AUTO.")
	}
	return nil
}

func decodeFile(name string, raw []byte) (string, []byte, error) {
	if name == "" {
		return "", nil, bad("A notebook save requires SOURCE or JUPYTER content.")
	}
	if err := checkFileName(name); err != nil {
		return "", nil, err
	}
	if !utf8.Valid(raw) {
		return "", nil, bad("Files must contain UTF-8 text.")
	}
	return "", raw, nil
}

func decodeImportContent(format compatible.WorkspaceImportFormat, lang compatible.WorkspaceLanguage, raw []byte, name string) (outLang string, storedBytes []byte, err error) {
	if len(raw) > maxContentBytes {
		return "", nil, &httpapi.Error{Status: http.StatusRequestEntityTooLarge, Code: "MAX_REQUEST_SIZE_EXCEEDED", Message: "Content exceeds the 10 MiB limit."}
	}
	if format == "" {
		format = compatible.WorkspaceImportFormatSOURCE
	}
	switch format {
	case compatible.WorkspaceImportFormatRAW:
		return decodeFile(name, raw)
	case compatible.WorkspaceImportFormatSOURCE:
		nbLang := notebook.Language(lang)
		if !nbLang.Valid() {
			return "", nil, bad("A valid language (PYTHON, SQL, SCALA, or R) is required for SOURCE format.")
		}
		enc, err := notebook.ParseSource(raw, nbLang)
		if err != nil {
			return "", nil, bad(err.Error())
		}
		return string(nbLang), enc, nil
	case compatible.WorkspaceImportFormatJUPYTER:
		nbLang := notebook.Language(lang)
		if nbLang != "" && !nbLang.Valid() {
			return "", nil, bad("Language must be PYTHON, SQL, SCALA, or R.")
		}
		stored, resolvedLang, err := notebook.ParseJupyter(raw, nbLang)
		if err != nil {
			return "", nil, bad(err.Error())
		}
		return string(resolvedLang), stored, nil
	case compatible.WorkspaceImportFormatAUTO:
		if notebook.IsNbformat4JSON(raw) {
			nbLang := notebook.Language(lang)
			if nbLang != "" && !nbLang.Valid() {
				return "", nil, bad("Language must be PYTHON, SQL, SCALA, or R.")
			}
			stored, resolvedLang, err := notebook.ParseJupyter(raw, nbLang)
			if err != nil {
				return "", nil, bad(err.Error())
			}
			return string(resolvedLang), stored, nil
		}
		detectedLang, isNb := notebook.DetectSourceHeader(raw)
		if !isNb {
			return decodeFile(name, raw)
		}
		nbLang := detectedLang
		if lang != "" {
			explicit := notebook.Language(lang)
			if !explicit.Valid() {
				return "", nil, bad("Language must be PYTHON, SQL, SCALA, or R.")
			}
			if explicit.CommentPrefix() != detectedLang.CommentPrefix() {
				return "", nil, bad(fmt.Sprintf("Language %s does not match the SOURCE header in content.", lang))
			}
			nbLang = explicit
		}
		enc, err := notebook.ParseSource(raw, nbLang)
		if err != nil {
			return "", nil, bad(err.Error())
		}
		return string(nbLang), enc, nil
	default:
		return "", nil, refuseUnsupportedFormat(string(format))
	}
}

func (s *Service) importObject(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := readLargeJSON[compatible.WorkspaceImportJSONRequestBody](w, r, maxImportBody)
	if err != nil {
		return err
	}
	_, segments, err := parsePath(in.Path)
	if err != nil {
		return err
	}
	if len(segments) == 0 {
		return alreadyExists("Cannot import over '/'.")
	}
	if in.Content == nil {
		return bad("Content is required.")
	}
	raw, err := base64.StdEncoding.DecodeString(*in.Content)
	if err != nil {
		return bad("Content must be valid base64.")
	}
	var format compatible.WorkspaceImportFormat
	if in.Format != nil {
		format = *in.Format
	}
	var lang compatible.WorkspaceLanguage
	if in.Language != nil {
		lang = *in.Language
	}
	outLang, storedBytes, err := decodeImportContent(format, lang, raw, segments[len(segments)-1])
	if err != nil {
		return err
	}
	kind := kindNotebook
	if outLang == "" {
		kind = kindFile
	}
	overwrite := in.Overwrite != nil && *in.Overwrite

	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	ctx := r.Context()
	sum := sha256.Sum256(storedBytes)
	hashBytes := sum[:]

	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if err := access.LockWorkspace(ctx, tx, false); err != nil {
			return err
		}
		admin, err := isActiveAdmin(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		parentSegs := segments[:len(segments)-1]
		name := segments[len(segments)-1]
		if len(parentSegs) == 0 {
			if err := checkNotReservedRootName(roots, roots.rootID, name); err != nil {
				return err
			}
		}
		parent, ok, err := resolvePath(ctx, tx, roots, parentSegs)
		if err != nil {
			return err
		}
		if !ok || parent.Kind != kindDirectory {
			return notFound()
		}
		// Never allow importing directly under /Users; check before probing
		// whether a home folder with that name exists so /Users/<email> cannot
		// be enumerated.
		if parent.ID == roots.usersID {
			return forbidden("New items cannot be created directly inside /Users.")
		}

		var existingID int64
		var existingKind string
		err = tx.QueryRow(ctx, `
			SELECT object_id, kind
			FROM workspace_objects WHERE parent_id = $1 AND name = $2`, parent.ID, name).
			Scan(&existingID, &existingKind)

		if errors.Is(err, pgx.ErrNoRows) {
			if err := checkCanCreateInFolder(ctx, tx, roots, u, parent.ID); err != nil {
				return err
			}
			if err := ensureContentBlobLockedTx(ctx, tx, hashBytes, storedBytes); err != nil {
				return err
			}
			var newID int64
			if err := tx.QueryRow(ctx, `
				INSERT INTO workspace_objects (kind, parent_id, name, creator_id, current_version)
				VALUES ($4, $1, $2, $3, 1)
				RETURNING object_id`, parent.ID, name, u.ID, kind).Scan(&newID); err != nil {
				return mapUniqueConflict(err)
			}
			newIDStr := strconv.FormatInt(newID, 10)
			pKind, pID := roots.objectParent(parent.ID)
			if _, err := tx.Exec(ctx, `
				INSERT INTO objects (kind, id, parent_kind, parent_id)
				VALUES ($4, $1, $2, $3)`, newIDStr, pKind, pID, kind); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO object_grants (kind, id, level, user_id)
				VALUES ($3, $1, 'CAN_MANAGE', $2)`, newIDStr, u.ID, kind); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO workspace_versions (object_id, version, language, content_hash, saved_by)
				VALUES ($1, 1, nullif($2, ''), $3, $4)`, newID, outLang, hashBytes, u.ID)
			return err
		}
		if err != nil {
			return err
		}

		// Target exists: lock its objects row to serialize concurrent overwrites,
		// then re-read and check permissions.
		existingIDStr := strconv.FormatInt(existingID, 10)
		if !roots.isVirtualRoot(existingID) {
			if err := lockObjectRow(ctx, tx, existingKind, existingIDStr); err != nil {
				return err
			}
		}
		refreshed, stillThere, err := getObjectByID(ctx, tx, existingID)
		if err != nil {
			return err
		}
		if !stillThere {
			return notFound()
		}
		if !roots.isVirtualRoot(refreshed.ID) {
			if err := access.Check(ctx, tx, u.ID, refreshed.Kind, existingIDStr, canEdit); err != nil {
				if parent.ID == roots.rootID && !admin {
					return forbidden("Only administrators can create items directly in /.")
				}
				return err
			}
		} else if !admin {
			return forbidden("Only administrators can create items directly in /.")
		}
		if refreshed.Kind == kindDirectory {
			return alreadyExists("Cannot overwrite a folder.")
		}
		if refreshed.Kind != kind {
			return bad("Cannot replace a notebook with a file or a file with a notebook.")
		}
		if !overwrite {
			return alreadyExists("An object already exists at this path. Set overwrite to replace it.")
		}
		_, _, err = appendVersionTx(ctx, tx, refreshed.ID, refreshed.CurrentVersion, refreshed.Language, outLang, hashBytes, storedBytes, u.ID)
		return err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

// appendVersionTx records a new version if content or language changed, enforces
// version retention (last 100 AND all from last 30 days), and cleans up unreferenced
// workspace_contents rows.
func appendVersionTx(
	ctx context.Context,
	tx pgx.Tx,
	objectID int64,
	currentVer int,
	currentLang, newLang string,
	hashBytes, storedBytes []byte,
	userID int64,
) (newVer int, changed bool, err error) {
	var curHash []byte
	var curLang string
	err = tx.QueryRow(ctx, "SELECT content_hash, coalesce(language, '') FROM workspace_versions WHERE object_id = $1 AND version = $2", objectID, currentVer).Scan(&curHash, &curLang)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, false, err
	}
	if curLang == "" {
		curLang = currentLang
	}
	if string(curHash) == string(hashBytes) && curLang == newLang {
		return currentVer, false, nil
	}

	if err := ensureContentBlobLockedTx(ctx, tx, hashBytes, storedBytes); err != nil {
		return 0, false, err
	}
	newVer = currentVer + 1
	if _, err := tx.Exec(ctx, `
		INSERT INTO workspace_versions (object_id, version, language, content_hash, saved_by)
		VALUES ($1, $2, nullif($3, ''), $4, $5)`, objectID, newVer, newLang, hashBytes, userID); err != nil {
		return 0, false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE workspace_objects
		SET current_version = $2, modified_at = now()
		WHERE object_id = $1`, objectID, newVer); err != nil {
		return 0, false, err
	}
	if err := pruneVersionsTx(ctx, tx, objectID); err != nil {
		return 0, false, err
	}
	return newVer, true, nil
}

func pruneVersionsTx(ctx context.Context, tx pgx.Tx, objectID int64) error {
	rows, err := tx.Query(ctx, `
		DELETE FROM workspace_versions v
		WHERE v.object_id = $1
		  AND v.saved_at < now() - interval '30 days'
		  AND v.version NOT IN (
			SELECT version FROM workspace_versions
			WHERE object_id = $1
			ORDER BY version DESC
			LIMIT $2
		  )
		RETURNING v.content_hash`, objectID, retentionKeepMax)
	if err != nil {
		return err
	}
	var hashes [][]byte
	for rows.Next() {
		var h []byte
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return err
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(hashes) == 0 {
		return nil
	}
	// Run garbage collection in a second statement so it sees the version rows
	// deleted above. FOR UPDATE SKIP LOCKED skips any blob concurrently pinned
	// with FOR KEY SHARE by another save under the shared workspace lock.
	_, err = tx.Exec(ctx, `
		WITH candidates AS (
			SELECT c2.content_hash
			FROM workspace_contents c2
			WHERE c2.content_hash = ANY($1)
			  AND NOT EXISTS (
				SELECT 1 FROM workspace_versions v WHERE v.content_hash = c2.content_hash
			  )
			FOR UPDATE SKIP LOCKED
		)
		DELETE FROM workspace_contents c
		WHERE c.content_hash IN (SELECT content_hash FROM candidates)
		  AND NOT EXISTS (
			SELECT 1 FROM workspace_versions v WHERE v.content_hash = c.content_hash
		  )`, hashes)
	return err
}

// ---------------------------------------------------------------------------
// Compatible API: GET /api/2.0/workspace/export
// ---------------------------------------------------------------------------

func (s *Service) exportObject(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	_, segments, err := parsePath(q.Get("path"))
	if err != nil {
		return err
	}
	format := compatible.WorkspaceExportFormat(q.Get("format"))
	if format == "" {
		format = compatible.WorkspaceExportFormatSOURCE
	}
	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	ctx := r.Context()
	var stored []byte
	var verLang, fileType string
	err = readTx(ctx, s.DB, func(tx pgx.Tx) error {
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := resolvePath(ctx, tx, roots, segments)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if !roots.isVirtualRoot(obj.ID) {
			if err := access.Check(ctx, tx, u.ID, obj.Kind, strconv.FormatInt(obj.ID, 10), canRead); err != nil {
				return err
			}
		}
		if obj.Kind == kindDirectory {
			return bad("Folders cannot be exported.")
		}
		if obj.Kind == kindFile {
			switch format {
			case compatible.WorkspaceExportFormatSOURCE, compatible.WorkspaceExportFormatAUTO, compatible.WorkspaceExportFormatRAW:
				fileType = path.Ext(obj.Name)[1:]
			default:
				return bad(fmt.Sprintf("Format %s is not supported for files. Use RAW, SOURCE or AUTO.", format))
			}
		}
		return tx.QueryRow(ctx, `
			SELECT c.content, coalesce(v.language, '')
			FROM workspace_versions v JOIN workspace_contents c USING (content_hash)
			WHERE v.object_id = $1 AND v.version = $2`, obj.ID, obj.CurrentVersion).Scan(&stored, &verLang)
	})
	if err != nil {
		return err
	}

	outBytes := stored
	if fileType == "" {
		outBytes, fileType, err = formatExportContent(verLang, format, stored)
	}
	if err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(outBytes)
	httpapi.JSON(w, http.StatusOK, compatible.WorkspaceExportResponse{
		Content:  &encoded,
		FileType: &fileType,
	})
	return nil
}

func formatExportContent(lang string, format compatible.WorkspaceExportFormat, stored []byte) ([]byte, string, error) {
	switch format {
	case compatible.WorkspaceExportFormatJUPYTER:
		out, err := notebook.FormatJupyter(stored)
		if err != nil {
			return nil, "", err
		}
		return out, "ipynb", nil
	case compatible.WorkspaceExportFormatSOURCE, compatible.WorkspaceExportFormatAUTO:
		nbLang := notebook.Language(lang)
		src, err := notebook.FormatSource(stored, nbLang)
		if err != nil {
			if errors.Is(err, notebook.ErrUnsupportedConversion) {
				return nil, "", bad(err.Error())
			}
			return nil, "", err
		}
		return src, nbLang.FileExtension(), nil
	default:
		return nil, "", refuseUnsupportedFormat(string(format))
	}
}

// ---------------------------------------------------------------------------
// Compatible API: POST /api/2.0/workspace/delete
// ---------------------------------------------------------------------------

func (s *Service) deleteObject(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[compatible.WorkspaceDeleteJSONRequestBody](w, r)
	if err != nil {
		return err
	}
	_, segments, err := parsePath(in.Path)
	if err != nil {
		return err
	}
	recursive := in.Recursive != nil && *in.Recursive

	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		// Deleting takes the workspace lock exclusively before reading and checking rights.
		if err := access.LockWorkspace(ctx, tx, true); err != nil {
			return err
		}
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := resolvePath(ctx, tx, roots, segments)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if roots.isSystem(obj.ID) {
			return bad("System folders cannot be deleted.")
		}
		objIDStr := strconv.FormatInt(obj.ID, 10)
		if err := access.Check(ctx, tx, u.ID, obj.Kind, objIDStr, canManage); err != nil {
			return err
		}

		// Collect entire subtree (target + descendants) with depth so we can
		// delete from objects children-first.
		type node struct {
			id    int64
			kind  string
			depth int
		}
		rows, err := tx.Query(ctx, `
			WITH RECURSIVE tree AS (
				SELECT object_id, kind, 0 AS depth FROM workspace_objects WHERE object_id = $1
				UNION ALL
				SELECT c.object_id, c.kind, t.depth + 1
				FROM workspace_objects c JOIN tree t ON c.parent_id = t.object_id
			)
			SELECT object_id, kind, depth FROM tree ORDER BY depth DESC, object_id`, obj.ID)
		if err != nil {
			return err
		}
		var nodes []node
		for rows.Next() {
			var n node
			if err := rows.Scan(&n.id, &n.kind, &n.depth); err != nil {
				rows.Close()
				return err
			}
			nodes = append(nodes, n)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()

		if len(nodes) > 1 && !recursive {
			return dirNotEmpty()
		}

		objIDs := make([]int64, len(nodes))
		for i, n := range nodes {
			objIDs[i] = n.id
		}

		// Capture candidate content hashes before cascade deletion removes versions.
		var hashes [][]byte
		hRows, err := tx.Query(ctx, "SELECT DISTINCT content_hash FROM workspace_versions WHERE object_id = ANY($1)", objIDs)
		if err != nil {
			return err
		}
		for hRows.Next() {
			var h []byte
			if err := hRows.Scan(&h); err != nil {
				hRows.Close()
				return err
			}
			hashes = append(hashes, h)
		}
		if err := hRows.Err(); err != nil {
			return err
		}
		hRows.Close()

		// Delete workspace_objects root (cascades children & workspace_versions).
		if _, err := tx.Exec(ctx, "DELETE FROM workspace_objects WHERE object_id = $1", obj.ID); err != nil {
			return err
		}
		// Delete objects rows children-first (depth DESC) to satisfy self-FK.
		for _, n := range nodes {
			if _, err := tx.Exec(ctx, "DELETE FROM objects WHERE kind = $1 AND id = $2", n.kind, strconv.FormatInt(n.id, 10)); err != nil {
				return err
			}
		}
		// Garbage-collect any content blobs no longer referenced by any version.
		if len(hashes) > 0 {
			if _, err := tx.Exec(ctx, `
				DELETE FROM workspace_contents c
				WHERE c.content_hash = ANY($1)
				  AND NOT EXISTS (SELECT 1 FROM workspace_versions v WHERE v.content_hash = c.content_hash)`, hashes); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

func mapUniqueConflict(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return alreadyExists("An object already exists at this path.")
	}
	return err
}

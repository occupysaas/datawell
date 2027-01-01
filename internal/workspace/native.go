package workspace

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

func toNativeObject(o wsObject) api.WorkspaceObject {
	out := api.WorkspaceObject{
		ObjectId:       o.ID,
		Kind:           api.WorkspaceObjectKind(o.Kind),
		Path:           o.Path,
		Name:           o.Name,
		CreatedAt:      o.CreatedAt.UTC().Format(time.RFC3339Nano),
		ModifiedAt:     o.ModifiedAt.UTC().Format(time.RFC3339Nano),
		CurrentVersion: o.CurrentVersion,
		SizeBytes:      o.SizeBytes,
	}
	if o.Language != "" {
		lang := api.WorkspaceLanguage(o.Language)
		out.Language = &lang
	}
	return out
}

// ---------------------------------------------------------------------------
// GET /datawell/1/workspace/shared
// Lists objects the caller may read even though their parent folder is hidden.
// ---------------------------------------------------------------------------

func (s *Service) listShared(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}
	ctx := r.Context()
	var items []api.WorkspaceObject
	err := readTx(ctx, s.DB, func(tx pgx.Tx) error {
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT o.object_id, o.kind, o.parent_id, o.name,
			       coalesce(v.language, ''),
			       o.created_at, o.modified_at, o.current_version,
			       coalesce(c.size_bytes, 0)
			FROM workspace_objects o
			LEFT JOIN workspace_versions v ON v.object_id = o.object_id AND v.version = o.current_version
			LEFT JOIN workspace_contents c ON c.content_hash = v.content_hash
			WHERE o.parent_id IS NOT NULL
			  AND o.object_id NOT IN ($1, $2, $3)
			  AND o.parent_id NOT IN ($1, $2)
			  AND access_rank($4, o.kind, o.object_id::text) > 0
			  AND access_rank($4, 'directories', o.parent_id::text) = 0
			ORDER BY o.modified_at DESC, o.object_id`,
			roots.rootID, roots.usersID, roots.sharedID, u.ID)
		if err != nil {
			return err
		}
		defer rows.Close()

		var objs []wsObject
		for rows.Next() {
			var o wsObject
			if err := rows.Scan(&o.ID, &o.Kind, &o.ParentID, &o.Name, &o.Language, &o.CreatedAt, &o.ModifiedAt, &o.CurrentVersion, &o.SizeBytes); err != nil {
				return err
			}
			objs = append(objs, o)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		items = make([]api.WorkspaceObject, 0, len(objs))
		for _, o := range objs {
			fullPath, err := buildPath(ctx, tx, o.ID)
			if err != nil {
				return err
			}
			o.Path = fullPath
			items = append(items, toNativeObject(o))
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, api.WorkspaceSharedList{Objects: items})
	return nil
}

// ---------------------------------------------------------------------------
// POST /datawell/1/workspace/objects/{objectId}/move
// Move and/or rename an object. Takes the workspace lock exclusively, then
// checks CAN_MANAGE on source, CAN_EDIT on destination folder, and cycle
// freedom. Updates workspace_objects and objects together.
// ---------------------------------------------------------------------------

func (s *Service) moveObject(w http.ResponseWriter, r *http.Request, u auth.User) error {
	objID := httpapi.ID(r, "objectId")
	if objID <= 0 {
		return notFound()
	}
	in, err := httpapi.Read[api.WorkspaceMoveRequest](w, r)
	if err != nil {
		return err
	}
	destCanonical, destSegs, err := parsePath(in.DestinationPath)
	if err != nil {
		return err
	}
	if len(destSegs) == 0 {
		return bad("Destination path cannot be '/'.")
	}
	if err := s.ensureHomeFolder(r.Context(), u); err != nil {
		return err
	}

	ctx := r.Context()
	var updated wsObject
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		// Moving takes the workspace lock exclusively before checking rights and loops.
		if err := access.LockWorkspace(ctx, tx, true); err != nil {
			return err
		}
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		src, ok, err := getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if roots.isSystem(src.ID) || src.ParentID == nil {
			return bad("System folders cannot be moved or renamed.")
		}

		srcIDStr := strconv.FormatInt(src.ID, 10)
		if err := access.Check(ctx, tx, u.ID, src.Kind, srcIDStr, canManage); err != nil {
			return err
		}

		destParentSegs := destSegs[:len(destSegs)-1]
		destName := destSegs[len(destSegs)-1]
		if src.Kind == kindFile {
			if err := checkFileName(destName); err != nil {
				return err
			}
		}
		if len(destParentSegs) == 0 {
			if err := checkNotReservedRootName(roots, roots.rootID, destName); err != nil {
				return err
			}
		}
		destParent, destOK, err := resolvePath(ctx, tx, roots, destParentSegs)
		if err != nil {
			return err
		}
		if !destOK || destParent.Kind != kindDirectory {
			return notFound()
		}
		if err := checkCanCreateInFolder(ctx, tx, roots, u, destParent.ID); err != nil {
			return err
		}

		// Prevent moving a folder into itself or any descendant.
		if src.Kind == kindDirectory {
			var insideSelf bool
			if err := tx.QueryRow(ctx, `
				WITH RECURSIVE up AS (
					SELECT object_id, parent_id FROM workspace_objects WHERE object_id = $1
					UNION ALL
					SELECT p.object_id, p.parent_id FROM workspace_objects p JOIN up ON p.object_id = up.parent_id
				)
				SELECT EXISTS (SELECT 1 FROM up WHERE object_id = $2)`,
				destParent.ID, src.ID).Scan(&insideSelf); err != nil {
				return err
			}
			if insideSelf {
				return bad("A folder cannot be moved into itself or one of its subfolders.")
			}
		}

		// No-op if same parent and name.
		if *src.ParentID == destParent.ID && src.Name == destName {
			src.Path = destCanonical
			updated = src
			return nil
		}

		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM workspace_objects WHERE parent_id = $1 AND name = $2)", destParent.ID, destName).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return conflict("Another object already exists at the destination path.")
		}

		if _, err := tx.Exec(ctx, `
			UPDATE workspace_objects
			SET parent_id = $2, name = $3, modified_at = now()
			WHERE object_id = $1`, src.ID, destParent.ID, destName); err != nil {
			return mapUniqueConflict(err)
		}
		pKind, pID := roots.objectParent(destParent.ID)
		if _, err := tx.Exec(ctx, `
			UPDATE objects
			SET parent_kind = $3, parent_id = $4
			WHERE kind = $1 AND id = $2`, src.Kind, srcIDStr, pKind, pID); err != nil {
			return err
		}
		var stillThere bool
		updated, stillThere, err = getObjectByID(ctx, tx, src.ID)
		if err != nil {
			return err
		}
		if !stillThere {
			return notFound()
		}
		updated.Path = destCanonical
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, toNativeObject(updated))
	return nil
}

// ---------------------------------------------------------------------------
// PUT /datawell/1/workspace/objects/{objectId}/content
// Optimistic-concurrency save: requires baseVersion == current_version (409 on
// conflict), CAN_EDIT checked inside the transaction after taking the shared
// workspace lock and locking the notebook row in objects.
// ---------------------------------------------------------------------------

func (s *Service) saveContent(w http.ResponseWriter, r *http.Request, u auth.User) error {
	objID := httpapi.ID(r, "objectId")
	if objID <= 0 {
		return notFound()
	}
	in, err := readLargeJSON[api.WorkspaceSaveRequest](w, r, maxImportBody)
	if err != nil {
		return err
	}
	if in.BaseVersion < 1 {
		return bad("baseVersion must be at least 1.")
	}
	raw, err := base64.StdEncoding.DecodeString(in.Content)
	if err != nil {
		return bad("content must be valid base64.")
	}

	ctx := r.Context()
	var resp api.WorkspaceSaveResponse
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if err := access.LockWorkspace(ctx, tx, false); err != nil {
			return err
		}
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok || obj.Kind == kindFile {
			return notFound()
		}
		if roots.isVirtualRoot(obj.ID) {
			return bad("Folders do not have content.")
		}
		objIDStr := strconv.FormatInt(obj.ID, 10)
		// Serialize concurrent saves on the same object.
		if err := lockObjectRow(ctx, tx, obj.Kind, objIDStr); err != nil {
			return err
		}
		if err := access.Check(ctx, tx, u.ID, obj.Kind, objIDStr, canEdit); err != nil {
			return err
		}
		if obj.Kind == kindDirectory {
			return bad("Folders do not have content.")
		}
		// Re-read current version & language after acquiring the row lock.
		obj, ok, err = getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if obj.CurrentVersion != in.BaseVersion {
			return conflict("Someone saved a newer version while you were editing. Reload and try again.")
		}

		format := compatible.WorkspaceImportFormatSOURCE
		if in.Format != nil && *in.Format != "" {
			format = compatible.WorkspaceImportFormat(*in.Format)
		}
		lang := compatible.WorkspaceLanguage(obj.Language)
		if in.Language != nil && *in.Language != "" {
			lang = compatible.WorkspaceLanguage(*in.Language)
		} else if format == compatible.WorkspaceImportFormatJUPYTER || format == compatible.WorkspaceImportFormatAUTO {
			// Allow Jupyter metadata or SOURCE header in AUTO mode to supply language
			// when the caller did not specify an explicit language override.
			lang = ""
		}
		outLang, storedBytes, err := decodeImportContent(format, lang, raw, "")
		if err != nil {
			return err
		}

		sum := sha256.Sum256(storedBytes)
		newVer, changed, err := appendVersionTx(ctx, tx, obj.ID, obj.CurrentVersion, obj.Language, outLang, sum[:], storedBytes, u.ID)
		if err != nil {
			return err
		}
		refreshed, _, err := getObjectByID(ctx, tx, obj.ID)
		if err != nil {
			return err
		}
		resp = api.WorkspaceSaveResponse{
			ObjectId:   obj.ID,
			Version:    newVer,
			ModifiedAt: refreshed.ModifiedAt.UTC().Format(time.RFC3339Nano),
			SizeBytes:  refreshed.SizeBytes,
			Changed:    changed,
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, resp)
	return nil
}

// ---------------------------------------------------------------------------
// GET /datawell/1/workspace/objects/{objectId}/versions
// Seeing old versions requires CAN_EDIT (old versions may hold content removed
// before sharing).
// ---------------------------------------------------------------------------

func (s *Service) listVersions(w http.ResponseWriter, r *http.Request, u auth.User) error {
	objID := httpapi.ID(r, "objectId")
	if objID <= 0 {
		return notFound()
	}
	ctx := r.Context()
	var resp api.WorkspaceVersionList
	err := readTx(ctx, s.DB, func(tx pgx.Tx) error {
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok || obj.Kind == kindFile {
			return notFound()
		}
		if roots.isVirtualRoot(obj.ID) {
			return bad("Folders do not have versions.")
		}
		if err := access.Check(ctx, tx, u.ID, obj.Kind, strconv.FormatInt(obj.ID, 10), canEdit); err != nil {
			return err
		}
		if obj.Kind == kindDirectory {
			return bad("Folders do not have versions.")
		}

		rows, err := tx.Query(ctx, `
			SELECT v.version, v.language, coalesce(v.saved_by, 0), coalesce(u.display_name, ''), v.saved_at, c.size_bytes
			FROM workspace_versions v
			JOIN workspace_contents c USING (content_hash)
			LEFT JOIN users u ON u.user_id = v.saved_by
			WHERE v.object_id = $1
			ORDER BY v.version DESC`, obj.ID)
		if err != nil {
			return err
		}
		defer rows.Close()

		versions := []api.WorkspaceVersionSummary{}
		for rows.Next() {
			var ver int
			var lang string
			var savedBy int64
			var savedByName string
			var savedAt time.Time
			var sizeBytes int64
			if err := rows.Scan(&ver, &lang, &savedBy, &savedByName, &savedAt, &sizeBytes); err != nil {
				return err
			}
			versions = append(versions, api.WorkspaceVersionSummary{
				Version:     ver,
				Language:    api.WorkspaceLanguage(lang),
				SavedBy:     savedBy,
				SavedByName: savedByName,
				SavedAt:     savedAt.UTC().Format(time.RFC3339Nano),
				SizeBytes:   sizeBytes,
			})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		resp = api.WorkspaceVersionList{
			ObjectId:       obj.ID,
			CurrentVersion: obj.CurrentVersion,
			Versions:       versions,
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, resp)
	return nil
}

// ---------------------------------------------------------------------------
// GET /datawell/1/workspace/objects/{objectId}/versions/{version}
// Requires CAN_EDIT and returns content strictly as JSON (Rule 2: never served
// as an HTML page).
// ---------------------------------------------------------------------------

func (s *Service) getVersion(w http.ResponseWriter, r *http.Request, u auth.User) error {
	objID := httpapi.ID(r, "objectId")
	ver := int(httpapi.ID(r, "version"))
	if objID <= 0 || ver <= 0 {
		return notFound()
	}
	format := compatible.WorkspaceExportFormatSOURCE
	if qf := r.URL.Query().Get("format"); qf != "" {
		format = compatible.WorkspaceExportFormat(qf)
		switch format {
		case compatible.WorkspaceExportFormatSOURCE, compatible.WorkspaceExportFormatJUPYTER, compatible.WorkspaceExportFormatAUTO:
		default:
			return refuseUnsupportedFormat(string(format))
		}
	}

	ctx := r.Context()
	var stored []byte
	var verLang string
	var savedBy int64
	var savedByName string
	var savedAt time.Time
	var sizeBytes int64
	err := readTx(ctx, s.DB, func(tx pgx.Tx) error {
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok || obj.Kind == kindFile {
			return notFound()
		}
		if roots.isVirtualRoot(obj.ID) {
			return bad("Folders do not have versions.")
		}
		if err := access.Check(ctx, tx, u.ID, obj.Kind, strconv.FormatInt(obj.ID, 10), canEdit); err != nil {
			return err
		}
		if obj.Kind == kindDirectory {
			return bad("Folders do not have versions.")
		}

		err = tx.QueryRow(ctx, `
			SELECT v.language, c.content, coalesce(v.saved_by, 0), coalesce(u.display_name, ''), v.saved_at, c.size_bytes
			FROM workspace_versions v
			JOIN workspace_contents c USING (content_hash)
			LEFT JOIN users u ON u.user_id = v.saved_by
			WHERE v.object_id = $1 AND v.version = $2`, obj.ID, ver).Scan(&verLang, &stored, &savedBy, &savedByName, &savedAt, &sizeBytes)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound()
		}
		return err
	})
	if err != nil {
		return err
	}

	outBytes, _, err := formatExportContent(verLang, format, stored)
	if err != nil {
		return err
	}
	lang := api.WorkspaceLanguage(verLang)
	resp := api.WorkspaceVersionContent{
		ObjectId:    objID,
		Version:     ver,
		Format:      string(format),
		Language:    &lang,
		Content:     base64.StdEncoding.EncodeToString(outBytes),
		SavedBy:     savedBy,
		SavedByName: savedByName,
		SavedAt:     savedAt.UTC().Format(time.RFC3339Nano),
		SizeBytes:   sizeBytes,
	}
	httpapi.JSON(w, http.StatusOK, resp)
	return nil
}

// ---------------------------------------------------------------------------
// POST /datawell/1/workspace/objects/{objectId}/versions/{version}/restore
// Restores an older version (including its language) by creating a NEW version
// so nothing is lost. Requires CAN_EDIT and baseVersion == current_version.
// ---------------------------------------------------------------------------

func (s *Service) restoreVersion(w http.ResponseWriter, r *http.Request, u auth.User) error {
	objID := httpapi.ID(r, "objectId")
	targetVer := int(httpapi.ID(r, "version"))
	if objID <= 0 || targetVer <= 0 {
		return notFound()
	}
	in, err := httpapi.Read[api.WorkspaceRestoreRequest](w, r)
	if err != nil {
		return err
	}
	if in.BaseVersion < 1 {
		return bad("baseVersion must be at least 1.")
	}

	ctx := r.Context()
	var resp api.WorkspaceSaveResponse
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if err := access.LockWorkspace(ctx, tx, false); err != nil {
			return err
		}
		roots, err := loadRoots(ctx, tx)
		if err != nil {
			return err
		}
		obj, ok, err := getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok || obj.Kind == kindFile {
			return notFound()
		}
		if roots.isVirtualRoot(obj.ID) {
			return bad("Folders do not have versions.")
		}
		objIDStr := strconv.FormatInt(obj.ID, 10)
		if err := lockObjectRow(ctx, tx, obj.Kind, objIDStr); err != nil {
			return err
		}
		if err := access.Check(ctx, tx, u.ID, obj.Kind, objIDStr, canEdit); err != nil {
			return err
		}
		if obj.Kind == kindDirectory {
			return bad("Folders do not have versions.")
		}
		obj, ok, err = getObjectByID(ctx, tx, objID)
		if err != nil {
			return err
		}
		if !ok {
			return notFound()
		}
		if in.BaseVersion != obj.CurrentVersion {
			return conflict("Someone saved a newer version while you were viewing history. Reload and try again.")
		}

		var targetLang string
		var targetHash, targetContent []byte
		err = tx.QueryRow(ctx, `
			SELECT v.language, v.content_hash, c.content
			FROM workspace_versions v JOIN workspace_contents c USING (content_hash)
			WHERE v.object_id = $1 AND v.version = $2`, obj.ID, targetVer).Scan(&targetLang, &targetHash, &targetContent)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound()
		}
		if err != nil {
			return err
		}

		newVer, changed, err := appendVersionTx(ctx, tx, obj.ID, obj.CurrentVersion, obj.Language, targetLang, targetHash, targetContent, u.ID)
		if err != nil {
			return err
		}
		refreshed, _, err := getObjectByID(ctx, tx, obj.ID)
		if err != nil {
			return err
		}
		resp = api.WorkspaceSaveResponse{
			ObjectId:   obj.ID,
			Version:    newVer,
			ModifiedAt: refreshed.ModifiedAt.UTC().Format(time.RFC3339Nano),
			SizeBytes:  refreshed.SizeBytes,
			Changed:    changed,
		}
		return nil
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, resp)
	return nil
}

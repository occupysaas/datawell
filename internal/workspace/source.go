package workspace

import (
	"context"
	"strconv"

	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
)

// SourceVersion is a notebook or file as it is now. Only notebooks have a language.
type SourceVersion struct {
	ID       int64
	Kind     string
	Language string
	Version  int
	SavedBy  int64 // 0 if that isn't known
	Content  []byte
}

// Source returns what is at path, for running it: the person needs CAN_RUN.
func Source(ctx context.Context, db access.Querier, person int64, path string) (src SourceVersion, err error) {
	if src, err = Find(ctx, db, person, path); err != nil {
		return src, err
	}
	return src, db.QueryRow(ctx, `SELECT coalesce(v.saved_by, 0), c.content
		FROM workspace_versions v JOIN workspace_contents c USING (content_hash)
		WHERE v.object_id = $1 AND v.version = $2`, src.ID, src.Version).Scan(&src.SavedBy, &src.Content)
}

// Find is Source without who saved it and the content, which can be large.
func Find(ctx context.Context, db access.Querier, person int64, path string) (src SourceVersion, err error) {
	_, segments, err := parsePath(path)
	if err != nil {
		return src, err
	}
	roots, err := loadRoots(ctx, db)
	if err != nil {
		return src, err
	}
	obj, ok, err := resolvePath(ctx, db, roots, segments)
	if err != nil {
		return src, err
	}
	if !ok || obj.Kind == kindDirectory {
		return src, notFound()
	}
	if err := access.Check(ctx, db, person, obj.Kind, strconv.FormatInt(obj.ID, 10), compatible.IamPermissionLevelCANRUN); err != nil {
		return src, err
	}
	return SourceVersion{ID: obj.ID, Kind: obj.Kind, Language: obj.Language, Version: obj.CurrentVersion}, nil
}

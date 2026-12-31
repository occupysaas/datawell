package catalog

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/occupysaas/datawell/internal/httpapi"
)

// normalizeStorageURL validates and normalizes an object-storage location URL.
// Only remote object-storage schemes (s3, s3a, abfss, abfs, gs) are permitted;
// file://, relative paths, query/fragment, userinfo, backslashes, dot segments,
// and encoded dot/slash sequences are rejected.
func normalizeStorageURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location must not be empty.")
	}
	if strings.ContainsAny(raw, "\\\r\n\x00") {
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location contains invalid characters.")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location is not a valid URL.")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "s3", "s3a", "gs", "abfs", "abfss":
	default:
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location must use a registered object-storage scheme, not "+u.Scheme+".")
	}
	if u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location must be a bucket and path without credentials, query or fragment.")
	}
	authority := strings.ToLower(u.Host)
	if u.User != nil {
		// Azure ADLS Gen2 uses abfs[s]://container@account.dfs.core.windows.net/path (no password).
		if (scheme == "abfs" || scheme == "abfss") && u.User.Username() != "" {
			if _, hasPass := u.User.Password(); !hasPass {
				authority = strings.ToLower(u.User.Username()) + "@" + authority
			} else {
				return "", httpapi.Fail(http.StatusBadRequest, "Storage location must not contain credentials.")
			}
		} else {
			return "", httpapi.Fail(http.StatusBadRequest, "Storage location must not contain credentials.")
		}
	}
	// Reject percent-encoded traversal or path separators in the raw path.
	rawPath := u.EscapedPath()
	lowerRaw := strings.ToLower(rawPath)
	if strings.Contains(lowerRaw, "%2e") || strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") {
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location must not contain encoded dots or slashes.")
	}
	trimmed := strings.TrimRight(u.Path, "/")
	if trimmed != "" {
		for _, seg := range strings.Split(strings.TrimPrefix(trimmed, "/"), "/") {
			if seg == "" || seg == "." || seg == ".." {
				return "", httpapi.Fail(http.StatusBadRequest, "Storage location must not contain empty or relative path segments.")
			}
		}
	}
	return scheme + "://" + authority + trimmed, nil
}

// canonicalStorageKey maps equivalent object-storage schemes (s3a -> s3,
// abfs -> abfss) to a single comparison scheme so containment and overlap checks
// cannot be bypassed by alternating scheme aliases.
func canonicalStorageKey(norm string) string {
	switch {
	case strings.HasPrefix(norm, "s3a://"):
		return "s3://" + strings.TrimPrefix(norm, "s3a://")
	case strings.HasPrefix(norm, "abfs://"):
		return "abfss://" + strings.TrimPrefix(norm, "abfs://")
	default:
		return norm
	}
}

// locationUnder reports whether child is at or inside parent (on path boundaries).
func locationUnder(child, parent string) bool {
	c := canonicalStorageKey(child)
	p := canonicalStorageKey(parent)
	if c == p {
		return true
	}
	return strings.HasPrefix(c, p+"/")
}

// locationsOverlap reports whether two normalized URLs are equal or one is a
// path-segment ancestor of the other.
func locationsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca := canonicalStorageKey(a)
	cb := canonicalStorageKey(b)
	return ca == cb || strings.HasPrefix(ca, cb+"/") || strings.HasPrefix(cb, ca+"/")
}

// validateStorageLocation checks that rawURL is under a registered external
// location and does not overlap any existing catalog, schema, or table location,
// returning the normalized URL to forward to Unity Catalog.
// targetKind is "catalog", "schema", or "table".
func (c *Client) validateStorageLocation(ctx context.Context, targetKind, rawURL string) (string, error) {
	norm, err := normalizeStorageURL(rawURL)
	if err != nil {
		return "", err
	}
	extLocs, err := c.listExternalLocationsAsDataWell(ctx)
	if err != nil {
		return "", err
	}
	underExt := false
	for _, loc := range extLocs {
		elNorm, err := normalizeStorageURL(loc.URL)
		if err != nil {
			continue
		}
		if locationUnder(norm, elNorm) {
			if targetKind == "table" && canonicalStorageKey(norm) == canonicalStorageKey(elNorm) {
				continue
			}
			underExt = true
			break
		}
	}
	if !underExt {
		return "", httpapi.Fail(http.StatusBadRequest, "Storage location must be inside a registered external location.")
	}

	// Check overlap with existing catalogs, schemas, and tables unconditionally.
	cats, err := c.listAllCatalogsAsDataWell(ctx)
	if err != nil {
		return "", err
	}
	for _, cat := range cats {
		if cat.StorageLocation != "" {
			if existing, err := normalizeStorageURL(cat.StorageLocation); err == nil && locationsOverlap(norm, existing) {
				return "", httpapi.Fail(http.StatusBadRequest, fmt.Sprintf("Storage location overlaps catalog %q.", cat.Name))
			}
		}
		if cat.StorageRoot != "" {
			if existing, err := normalizeStorageURL(cat.StorageRoot); err == nil && locationsOverlap(norm, existing) {
				return "", httpapi.Fail(http.StatusBadRequest, fmt.Sprintf("Storage location overlaps catalog %q.", cat.Name))
			}
		}
		schemas, err := c.listAllSchemasAsDataWell(ctx, cat.Name)
		if err != nil {
			return "", err
		}
		for _, sch := range schemas {
			if sch.StorageLocation != "" {
				if existing, err := normalizeStorageURL(sch.StorageLocation); err == nil && locationsOverlap(norm, existing) {
					return "", httpapi.Fail(http.StatusBadRequest, fmt.Sprintf("Storage location overlaps schema %q.", sch.FullName))
				}
			}
			if sch.StorageRoot != "" {
				if existing, err := normalizeStorageURL(sch.StorageRoot); err == nil && locationsOverlap(norm, existing) {
					return "", httpapi.Fail(http.StatusBadRequest, fmt.Sprintf("Storage location overlaps schema %q.", sch.FullName))
				}
			}
			tables, err := c.listAllTablesAsDataWell(ctx, cat.Name, sch.Name)
			if err != nil {
				return "", err
			}
			for _, tbl := range tables {
				if tbl.StorageLocation != "" {
					if existing, err := normalizeStorageURL(tbl.StorageLocation); err == nil && locationsOverlap(norm, existing) {
						return "", httpapi.Fail(http.StatusBadRequest, fmt.Sprintf("Storage location overlaps table %q.", tbl.FullName))
					}
				}
			}
		}
	}
	return norm, nil
}

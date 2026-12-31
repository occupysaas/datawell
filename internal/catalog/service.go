package catalog

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Service answers the compatible Unity Catalog operations of C1 and C2.
type Service struct {
	DB     *pgxpool.Pool
	Auth   *auth.Service
	Client *Client // nil when the catalog is not set up
}

var errCatalogNotConfigured = &httpapi.Error{
	Status:  http.StatusServiceUnavailable,
	Code:    "TEMPORARILY_UNAVAILABLE",
	Message: "The catalog is not set up on this server.",
}

// Routes registers the operations on mux.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/2.1/unity-catalog/metastore_summary", s.Auth.Require(s.metastoreSummary))
	mux.HandleFunc("GET /api/2.1/unity-catalog/current-metastore-assignment", s.Auth.Require(s.metastoreCurrent))

	mux.HandleFunc("GET /api/2.1/unity-catalog/catalogs", s.Auth.Require(s.listCatalogs))
	mux.HandleFunc("POST /api/2.1/unity-catalog/catalogs", s.Auth.Require(s.createCatalog))
	mux.HandleFunc("GET /api/2.1/unity-catalog/catalogs/{name}", s.Auth.Require(s.getCatalog))
	mux.HandleFunc("PATCH /api/2.1/unity-catalog/catalogs/{name}", s.Auth.Require(s.updateCatalog))
	mux.HandleFunc("DELETE /api/2.1/unity-catalog/catalogs/{name}", s.Auth.Require(s.deleteCatalog))

	mux.HandleFunc("GET /api/2.1/unity-catalog/schemas", s.Auth.Require(s.listSchemas))
	mux.HandleFunc("POST /api/2.1/unity-catalog/schemas", s.Auth.Require(s.createSchema))
	mux.HandleFunc("GET /api/2.1/unity-catalog/schemas/{full_name}", s.Auth.Require(s.getSchema))
	mux.HandleFunc("PATCH /api/2.1/unity-catalog/schemas/{full_name}", s.Auth.Require(s.updateSchema))
	mux.HandleFunc("DELETE /api/2.1/unity-catalog/schemas/{full_name}", s.Auth.Require(s.deleteSchema))

	mux.HandleFunc("GET /api/2.1/unity-catalog/tables", s.Auth.Require(s.listTables))
	mux.HandleFunc("POST /api/2.1/unity-catalog/tables", s.Auth.Require(s.createTable))
	mux.HandleFunc("GET /api/2.1/unity-catalog/tables/{full_name}/exists", s.Auth.Require(s.tableExists))
	mux.HandleFunc("GET /api/2.1/unity-catalog/tables/{full_name}", s.Auth.Require(s.getTable))
	mux.HandleFunc("PATCH /api/2.1/unity-catalog/tables/{full_name}", s.Auth.Require(s.updateTable))
	mux.HandleFunc("DELETE /api/2.1/unity-catalog/tables/{full_name}", s.Auth.Require(s.deleteTable))
	mux.HandleFunc("GET /api/2.1/unity-catalog/table-summaries", s.Auth.Require(s.listTableSummaries))

	mux.HandleFunc("GET /api/2.1/unity-catalog/permissions/{securable_type}/{full_name}", s.Auth.Require(s.getGrants))
	mux.HandleFunc("PATCH /api/2.1/unity-catalog/permissions/{securable_type}/{full_name}", s.Auth.Require(s.updateGrants))
	mux.HandleFunc("GET /api/2.1/unity-catalog/effective-permissions/{securable_type}/{full_name}", s.Auth.Require(s.getEffectiveGrants))

	mux.HandleFunc("POST /api/2.0/unity-catalog/temporary-table-credentials", s.Auth.Require(s.temporaryTableCredentials))
}

func (s *Service) tokenFor(ctx context.Context, u auth.User) (string, error) {
	if s.Client == nil {
		return "", errCatalogNotConfigured
	}
	return s.Client.Token(ctx, u.ID)
}

func parseMaxResults(q url.Values, fallback int) (int, error) {
	if !q.Has("max_results") || q.Get("max_results") == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(q.Get("max_results"))
	if err != nil || n < 0 {
		return 0, httpapi.Fail(http.StatusBadRequest, "max_results must be a whole number that isn't negative.")
	}
	if n == 0 {
		return fallback, nil
	}
	if n > 100 {
		n = 100
	}
	return n, nil
}

func parseOptionalBool(q url.Values, name string) (bool, error) {
	if !q.Has(name) || q.Get(name) == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(q.Get(name))
	if err != nil {
		return false, httpapi.Fail(http.StatusBadRequest, name+" must be true or false.")
	}
	return v, nil
}

// readCheckedBody decodes a JSON object, refuses any field outside allowed by
// name, and then unmarshals into T.
func readCheckedBody[T any](w http.ResponseWriter, r *http.Request, allowed map[string]bool) (T, error) {
	var zero T
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return zero, httpapi.Fail(http.StatusRequestEntityTooLarge, "The request body is too large.")
		}
		return zero, httpapi.Fail(http.StatusBadRequest, "The request body could not be read.")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return zero, httpapi.Fail(http.StatusBadRequest, "The request body is not valid JSON for this operation.")
	}
	var unknown []string
	for k := range fields {
		if !allowed[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return zero, httpapi.Fail(http.StatusBadRequest, "Unsupported field: "+strings.Join(unknown, ", ")+".")
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, httpapi.Fail(http.StatusBadRequest, "The request body is not valid JSON for this operation.")
	}
	return out, nil
}

func validateObjectName(field, v string) error {
	if strings.TrimSpace(v) == "" {
		return httpapi.Fail(http.StatusBadRequest, field+" is required.")
	}
	if v == "." || v == ".." {
		return httpapi.Fail(http.StatusBadRequest, field+" is not a valid name.")
	}
	for _, r := range v {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return httpapi.Fail(http.StatusBadRequest, field+" contains invalid characters.")
		}
	}
	return nil
}

// authorizeOwnerChange verifies that the caller can see the target object and
// is authorized to change its owner (active administrator, owner of the object or
// of an ancestor, or a holder of MANAGE) BEFORE looking up or provisioning the requested new
// owner in Unity Catalog SCIM.
func (s *Service) authorizeOwnerChange(ctx context.Context, u auth.User, kind, name string) (thing, error) {
	up, err := s.find(ctx, u, kind, name)
	if err != nil {
		return thing{}, err
	}
	may, err := s.Client.mayShare(ctx, s.DB, u.ID, up)
	if err != nil || may {
		return up[0], err
	}
	return thing{}, &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: "You do not have permission for this operation."}
}

// ownerChanged puts a new owner into the history. The catalog has it already, so this
// also runs if the person has gone. The history keeps no addresses, so it has their ID.
func (s *Service) ownerChanged(ctx context.Context, u auth.User, on thing, owner string) error {
	ctx = context.WithoutCancel(ctx)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `SELECT append_audit('permissions', 'catalog_owner', 'UPDATE', jsonb_build_object('id', $1::text, 'name', $2::text, 'user_id', (SELECT user_id FROM users WHERE email_matches(email, $3) OR application_id::text || '@service.invalid' = $3)),
			jsonb_build_object('id', $1::text, 'name', $2::text, 'user_id', (SELECT user_id FROM users WHERE email_matches(email, $4) OR application_id::text || '@service.invalid' = $4)), ARRAY[]::text[], NULL)`, on.kind+"/"+on.id, on.name, on.owner, owner)
		return err
	})
	if err != nil {
		slog.Error("an owner changed, and the history doesn't have it", "error", err, "object", on.kind+"/"+on.id, "by", u.ID)
	}
	return err
}

func (s *Service) ensureOwnerProvisioned(ctx context.Context, ownerEmail string) (string, error) {
	ownerEmail = strings.TrimSpace(ownerEmail)
	if s.DB == nil || s.Client == nil || ownerEmail == "" {
		return ownerEmail, nil
	}
	var acct accountRow
	err := s.DB.QueryRow(ctx, `SELECT user_id, coalesce(email::text, ''), coalesce(application_id::text, ''),
		display_name, active, removed, administrator FROM users
		WHERE NOT removed AND (email_matches(email, $1) OR lower(application_id::text) || '@service.invalid' = lower($1))`,
		ownerEmail).Scan(&acct.ID, &acct.Email, &acct.ApplicationID, &acct.DisplayName, &acct.Active, &acct.Removed, &acct.Administrator)
	if errors.Is(err, pgx.ErrNoRows) {
		return ownerEmail, nil // let Unity Catalog refuse unknown principal
	}
	if err != nil {
		return "", err
	}
	if !acct.Active {
		return "", httpapi.Fail(http.StatusBadRequest, "Owner account is not active.")
	}
	catEmail, err := acct.catalogEmail()
	if err != nil {
		return "", err
	}
	if err := s.Client.ensureUCUser(ctx, acct.ID, catEmail, acct.DisplayName); err != nil {
		return "", err
	}
	return catEmail, nil
}

func (s *Service) canSee(ctx context.Context, tok, path string) (bool, error) {
	status, raw, err := s.Client.doRaw(ctx, http.MethodGet, path, tok, nil)
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusForbidden, http.StatusNotFound:
		return false, nil
	default:
		return false, s.Client.translateError("canSee", status, raw)
	}
}

func (s *Service) forbiddenOrNotFound(ctx context.Context, tok, visiblePath string) error {
	visible, err := s.canSee(ctx, tok, visiblePath)
	if err != nil {
		return err
	}
	if visible {
		return &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: "You do not have permission for this operation."}
	}
	return errObjectNotFound
}

// --- Metastores ---

func (s *Service) metastoreSummary(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/metastore_summary", tok, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return s.Client.translateError("metastores.Summary", status, raw)
	}
	var out compatible.CatalogGetMetastoreSummaryResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) metastoreCurrent(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/metastore_summary", tok, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return s.Client.translateError("metastores.Current", status, raw)
	}
	var summary struct {
		MetastoreID string `json:"metastore_id"`
	}
	if err := json.Unmarshal(raw, &summary); err != nil {
		return err
	}
	defaultCat := "main"
	httpapi.JSON(w, http.StatusOK, compatible.CatalogMetastoreAssignment{
		DefaultCatalogName: &defaultCat,
		MetastoreId:        summary.MetastoreID,
		WorkspaceId:        1,
	})
	return nil
}

// --- Catalogs ---

func (s *Service) listCatalogs(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	maxResults, err := parseMaxResults(q, 0)
	if err != nil {
		return err
	}
	ucq := url.Values{}
	if maxResults > 0 {
		ucq.Set("max_results", strconv.Itoa(maxResults))
	}
	if pt := q.Get("page_token"); pt != "" {
		ucq.Set("page_token", pt)
	}
	path := ucPrefix + "/catalogs"
	if len(ucq) > 0 {
		path += "?" + ucq.Encode()
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, path, tok, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return s.Client.translateError("catalogs.List", status, raw)
	}
	var out compatible.CatalogListCatalogsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Catalogs == nil {
		empty := []compatible.CatalogCatalogInfo{}
		out.Catalogs = &empty
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

var catalogCreateAllowed = map[string]bool{
	"name":         true,
	"comment":      true,
	"properties":   true,
	"storage_root": true,
}

func (s *Service) createCatalog(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.CatalogsCreateJSONBody](w, r, catalogCreateAllowed)
	if err != nil {
		return err
	}
	if err := validateObjectName("name", in.Name); err != nil {
		return err
	}
	ucBody := map[string]any{"name": in.Name}
	if in.Comment != nil {
		ucBody["comment"] = *in.Comment
	}
	if in.Properties != nil {
		ucBody["properties"] = *in.Properties
	}
	if in.StorageRoot != nil && strings.TrimSpace(*in.StorageRoot) != "" {
		if !u.Administrator {
			return httpapi.Fail(http.StatusForbidden, "Only server administrators can choose a storage_root.")
		}
		norm, err := s.Client.validateStorageLocation(r.Context(), "catalog", *in.StorageRoot)
		if err != nil {
			return err
		}
		ucBody["storage_root"] = norm
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPost, ucPrefix+"/catalogs", tok, ucBody)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return s.Client.translateError("catalogs.Create", status, raw)
	}
	s.Client.InvalidateOwners()
	var out compatible.CatalogCatalogInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) getCatalog(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	if err := validateObjectName("name", name); err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/catalogs/"+url.PathEscape(name), tok, nil)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return errObjectNotFound
	}
	if status != http.StatusOK {
		return s.Client.translateError("catalogs.Get", status, raw)
	}
	var out compatible.CatalogCatalogInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

var catalogUpdateAllowed = map[string]bool{
	"comment":    true,
	"properties": true,
	"new_name":   true,
	"owner":      true,
}

func (s *Service) updateCatalog(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	if err := validateObjectName("name", name); err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.CatalogsUpdateJSONBody](w, r, catalogUpdateAllowed)
	if err != nil {
		return err
	}
	ucBody := map[string]any{}
	if in.Comment != nil {
		ucBody["comment"] = *in.Comment
	}
	if in.Properties != nil {
		ucBody["properties"] = *in.Properties
	}
	if in.NewName != nil {
		if err := validateObjectName("new_name", *in.NewName); err != nil {
			return err
		}
		ucBody["new_name"] = *in.NewName
	}
	path := ucPrefix + "/catalogs/" + url.PathEscape(name)
	var on thing
	if in.Owner != nil {
		if strings.TrimSpace(*in.Owner) == "" {
			return httpapi.Fail(http.StatusBadRequest, "owner must not be empty.")
		}
		if on, err = s.authorizeOwnerChange(r.Context(), u, "catalog", name); err != nil {
			return err
		}
		catEmail, err := s.ensureOwnerProvisioned(r.Context(), *in.Owner)
		if err != nil {
			return err
		}
		ucBody["owner"] = catEmail
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPatch, path, tok, ucBody)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, path)
	}
	if status != http.StatusOK {
		return s.Client.translateError("catalogs.Update", status, raw)
	}
	s.Client.InvalidateOwners()
	if in.Owner != nil {
		if err := s.ownerChanged(r.Context(), u, on, ucBody["owner"].(string)); err != nil {
			return err
		}
	}
	var out compatible.CatalogCatalogInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) deleteCatalog(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	if err := validateObjectName("name", name); err != nil {
		return err
	}
	force, err := parseOptionalBool(r.URL.Query(), "force")
	if err != nil {
		return err
	}
	basePath := ucPrefix + "/catalogs/" + url.PathEscape(name)
	path := basePath
	if force {
		path += "?force=true"
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodDelete, path, tok, nil)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, basePath)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return s.Client.translateError("catalogs.Delete", status, raw)
	}
	s.Client.InvalidateOwners()
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

// --- Schemas ---

func (s *Service) listSchemas(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	catName := strings.TrimSpace(q.Get("catalog_name"))
	if err := validateObjectName("catalog_name", catName); err != nil {
		return err
	}
	maxResults, err := parseMaxResults(q, 0)
	if err != nil {
		return err
	}
	// Do not distinguish an invisible catalog from a missing one.
	visible, err := s.canSee(r.Context(), tok, ucPrefix+"/catalogs/"+url.PathEscape(catName))
	if err != nil {
		return err
	}
	if !visible {
		return errObjectNotFound
	}
	ucq := url.Values{"catalog_name": {catName}}
	if maxResults > 0 {
		ucq.Set("max_results", strconv.Itoa(maxResults))
	}
	if pt := q.Get("page_token"); pt != "" {
		ucq.Set("page_token", pt)
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/schemas?"+ucq.Encode(), tok, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return s.Client.translateError("schemas.List", status, raw)
	}
	var out compatible.CatalogListSchemasResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Schemas == nil {
		empty := []compatible.CatalogSchemaInfo{}
		out.Schemas = &empty
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

var schemaCreateAllowed = map[string]bool{
	"catalog_name": true,
	"name":         true,
	"comment":      true,
	"properties":   true,
	"storage_root": true,
}

func (s *Service) createSchema(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.SchemasCreateJSONBody](w, r, schemaCreateAllowed)
	if err != nil {
		return err
	}
	if err := validateObjectName("catalog_name", in.CatalogName); err != nil {
		return err
	}
	if err := validateObjectName("name", in.Name); err != nil {
		return err
	}
	ucBody := map[string]any{
		"catalog_name": in.CatalogName,
		"name":         in.Name,
	}
	if in.Comment != nil {
		ucBody["comment"] = *in.Comment
	}
	if in.Properties != nil {
		ucBody["properties"] = *in.Properties
	}
	if in.StorageRoot != nil && strings.TrimSpace(*in.StorageRoot) != "" {
		if !u.Administrator {
			return httpapi.Fail(http.StatusForbidden, "Only server administrators can choose a storage_root.")
		}
		norm, err := s.Client.validateStorageLocation(r.Context(), "schema", *in.StorageRoot)
		if err != nil {
			return err
		}
		ucBody["storage_root"] = norm
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPost, ucPrefix+"/schemas", tok, ucBody)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, ucPrefix+"/catalogs/"+url.PathEscape(in.CatalogName))
	}
	if status != http.StatusOK {
		return s.Client.translateError("schemas.Create", status, raw)
	}
	s.Client.InvalidateOwners()
	var out compatible.CatalogSchemaInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) getSchema(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/schemas/"+url.PathEscape(fullName), tok, nil)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return errObjectNotFound
	}
	if status != http.StatusOK {
		return s.Client.translateError("schemas.Get", status, raw)
	}
	var out compatible.CatalogSchemaInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

var schemaUpdateAllowed = map[string]bool{
	"comment":    true,
	"properties": true,
	"new_name":   true,
	"owner":      true,
}

func (s *Service) updateSchema(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.SchemasUpdateJSONBody](w, r, schemaUpdateAllowed)
	if err != nil {
		return err
	}
	ucBody := map[string]any{}
	if in.Comment != nil {
		ucBody["comment"] = *in.Comment
	}
	if in.Properties != nil {
		ucBody["properties"] = *in.Properties
	}
	if in.NewName != nil {
		if err := validateObjectName("new_name", *in.NewName); err != nil {
			return err
		}
		ucBody["new_name"] = *in.NewName
	}
	path := ucPrefix + "/schemas/" + url.PathEscape(fullName)
	var on thing
	if in.Owner != nil {
		if strings.TrimSpace(*in.Owner) == "" {
			return httpapi.Fail(http.StatusBadRequest, "owner must not be empty.")
		}
		if on, err = s.authorizeOwnerChange(r.Context(), u, "schema", fullName); err != nil {
			return err
		}
		catEmail, err := s.ensureOwnerProvisioned(r.Context(), *in.Owner)
		if err != nil {
			return err
		}
		ucBody["owner"] = catEmail
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPatch, path, tok, ucBody)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, path)
	}
	if status != http.StatusOK {
		return s.Client.translateError("schemas.Update", status, raw)
	}
	s.Client.InvalidateOwners()
	if in.Owner != nil {
		if err := s.ownerChanged(r.Context(), u, on, ucBody["owner"].(string)); err != nil {
			return err
		}
	}
	var out compatible.CatalogSchemaInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) deleteSchema(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	force, err := parseOptionalBool(r.URL.Query(), "force")
	if err != nil {
		return err
	}
	basePath := ucPrefix + "/schemas/" + url.PathEscape(fullName)
	path := basePath
	if force {
		path += "?force=true"
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodDelete, path, tok, nil)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, basePath)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return s.Client.translateError("schemas.Delete", status, raw)
	}
	s.Client.InvalidateOwners()
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

// --- Tables ---

func (s *Service) listTables(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	catName := strings.TrimSpace(q.Get("catalog_name"))
	schName := strings.TrimSpace(q.Get("schema_name"))
	if err := validateObjectName("catalog_name", catName); err != nil {
		return err
	}
	if err := validateObjectName("schema_name", schName); err != nil {
		return err
	}
	maxResults, err := parseMaxResults(q, 0)
	if err != nil {
		return err
	}
	omitCols, err := parseOptionalBool(q, "omit_columns")
	if err != nil {
		return err
	}
	omitProps, err := parseOptionalBool(q, "omit_properties")
	if err != nil {
		return err
	}
	omitUser, err := parseOptionalBool(q, "omit_username")
	if err != nil {
		return err
	}
	// Do not distinguish an invisible schema from a missing one.
	visible, err := s.canSee(r.Context(), tok, ucPrefix+"/schemas/"+url.PathEscape(catName+"."+schName))
	if err != nil {
		return err
	}
	if !visible {
		return errObjectNotFound
	}
	ucq := url.Values{"catalog_name": {catName}, "schema_name": {schName}}
	if maxResults > 0 {
		ucq.Set("max_results", strconv.Itoa(maxResults))
	}
	if pt := q.Get("page_token"); pt != "" {
		ucq.Set("page_token", pt)
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/tables?"+ucq.Encode(), tok, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return s.Client.translateError("tables.List", status, raw)
	}
	var out compatible.CatalogListTablesResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.Tables == nil {
		empty := []compatible.CatalogTableInfo{}
		out.Tables = &empty
	} else if omitCols || omitProps || omitUser {
		tables := *out.Tables
		for i := range tables {
			if omitCols {
				tables[i].Columns = nil
			}
			if omitProps {
				tables[i].Properties = nil
			}
			if omitUser {
				tables[i].CreatedBy = nil
				tables[i].UpdatedBy = nil
			}
		}
		out.Tables = &tables
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

var tableCreateAllowed = map[string]bool{
	"catalog_name":       true,
	"schema_name":        true,
	"name":               true,
	"table_type":         true,
	"data_source_format": true,
	"storage_location":   true,
	"columns":            true,
	"properties":         true,
}

func (s *Service) createTable(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.TablesCreateJSONBody](w, r, tableCreateAllowed)
	if err != nil {
		return err
	}
	if err := validateObjectName("catalog_name", in.CatalogName); err != nil {
		return err
	}
	if err := validateObjectName("schema_name", in.SchemaName); err != nil {
		return err
	}
	if err := validateObjectName("name", in.Name); err != nil {
		return err
	}
	if in.TableType != compatible.CatalogTableTypeEXTERNAL {
		return httpapi.Fail(http.StatusBadRequest, fmt.Sprintf("table_type %q is not supported by this API; only EXTERNAL tables can be created here (create MANAGED tables from Spark).", in.TableType))
	}
	if strings.TrimSpace(string(in.DataSourceFormat)) == "" {
		return httpapi.Fail(http.StatusBadRequest, "data_source_format is required.")
	}
	if strings.TrimSpace(in.StorageLocation) == "" {
		return httpapi.Fail(http.StatusBadRequest, "storage_location is required for EXTERNAL tables.")
	}
	// Only administrators may choose a storage location at all.
	if !u.Administrator {
		return httpapi.Fail(http.StatusForbidden, "Only server administrators can create external tables with a storage_location.")
	}
	normLoc, err := s.Client.validateStorageLocation(r.Context(), "table", in.StorageLocation)
	if err != nil {
		return err
	}
	cols := []compatible.CatalogColumnInfo{}
	if in.Columns != nil {
		cols = *in.Columns
	} else if in.DataSourceFormat != compatible.CatalogDataSourceFormatDELTA {
		return httpapi.Fail(http.StatusBadRequest, "columns is required unless data_source_format is DELTA.")
	}
	ucBody := map[string]any{
		"catalog_name":       in.CatalogName,
		"schema_name":        in.SchemaName,
		"name":               in.Name,
		"table_type":         string(in.TableType),
		"data_source_format": string(in.DataSourceFormat),
		"storage_location":   normLoc,
		"columns":            cols,
	}
	if in.Properties != nil {
		ucBody["properties"] = *in.Properties
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPost, ucPrefix+"/tables", tok, ucBody)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, ucPrefix+"/schemas/"+url.PathEscape(in.CatalogName+"."+in.SchemaName))
	}
	if status != http.StatusOK {
		return s.Client.translateError("tables.Create", status, raw)
	}
	s.Client.InvalidateOwners()
	var out compatible.CatalogTableInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) getTable(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/tables/"+url.PathEscape(fullName), tok, nil)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return errObjectNotFound
	}
	if status != http.StatusOK {
		return s.Client.translateError("tables.Get", status, raw)
	}
	var out compatible.CatalogTableInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

var tableUpdateAllowed = map[string]bool{
	"owner": true,
}

func (s *Service) updateTable(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.TablesUpdateJSONBody](w, r, tableUpdateAllowed)
	if err != nil {
		return err
	}
	if in.Owner == nil || strings.TrimSpace(*in.Owner) == "" {
		return httpapi.Fail(http.StatusBadRequest, "owner is required.")
	}
	path := ucPrefix + "/tables/" + url.PathEscape(fullName)
	on, err := s.authorizeOwnerChange(r.Context(), u, "table", fullName)
	if err != nil {
		return err
	}
	catEmail, err := s.ensureOwnerProvisioned(r.Context(), *in.Owner)
	if err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPatch, path, tok, map[string]string{"owner": catEmail})
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, path)
	}
	if status != http.StatusOK {
		return s.Client.translateError("tables.Update", status, raw)
	}
	s.Client.InvalidateOwners()
	if err := s.ownerChanged(r.Context(), u, on, catEmail); err != nil {
		return err
	}
	// The compatible contract has no body for tables.Update.
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

func (s *Service) deleteTable(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	path := ucPrefix + "/tables/" + url.PathEscape(fullName)
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodDelete, path, tok, nil)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return s.forbiddenOrNotFound(r.Context(), tok, path)
	}
	if status != http.StatusOK && status != http.StatusNoContent {
		return s.Client.translateError("tables.Delete", status, raw)
	}
	s.Client.InvalidateOwners()
	httpapi.JSON(w, http.StatusOK, map[string]any{})
	return nil
}

func (s *Service) tableExists(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	fullName := r.PathValue("full_name")
	if err := validateObjectName("full_name", fullName); err != nil {
		return err
	}
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/tables/"+url.PathEscape(fullName), tok, nil)
	if err != nil {
		return err
	}
	var exists bool
	switch status {
	case http.StatusOK:
		exists = true
	case http.StatusNotFound, http.StatusForbidden:
		exists = false
	default:
		return s.Client.translateError("tables.Exists", status, raw)
	}
	httpapi.JSON(w, http.StatusOK, compatible.CatalogTableExistsResponse{TableExists: &exists})
	return nil
}

type summaryCursor struct {
	Schema    string `json:"s"`
	PageToken string `json:"p,omitempty"`
	After     string `json:"a,omitempty"` // last returned table name when split mid-page
	Done      bool   `json:"d,omitempty"` // true when schema is finished; resume at next schema
}

func encodeSummaryCursor(c summaryCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeSummaryCursor(tok string) (summaryCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return summaryCursor{}, httpapi.Fail(http.StatusBadRequest, "page_token is not valid.")
	}
	var c summaryCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Schema == "" {
		return summaryCursor{}, httpapi.Fail(http.StatusBadRequest, "page_token is not valid.")
	}
	return c, nil
}

func (s *Service) listTableSummaries(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	catName := strings.TrimSpace(q.Get("catalog_name"))
	if err := validateObjectName("catalog_name", catName); err != nil {
		return err
	}
	maxResults, err := parseMaxResults(q, 100)
	if err != nil {
		return err
	}
	var cursor *summaryCursor
	if pt := q.Get("page_token"); pt != "" {
		c, err := decodeSummaryCursor(pt)
		if err != nil {
			return err
		}
		cursor = &c
	}
	schemaPattern := q.Get("schema_name_pattern")
	tablePattern := q.Get("table_name_pattern")

	// Do not distinguish an invisible catalog from a missing one.
	visible, err := s.canSee(r.Context(), tok, ucPrefix+"/catalogs/"+url.PathEscape(catName))
	if err != nil {
		return err
	}
	if !visible {
		return errObjectNotFound
	}

	// List all visible schemas in catalog_name as the caller.
	var schemaNames []string
	schPageToken := ""
	seenSchTokens := map[string]bool{}
	for pages := 0; ; pages++ {
		if pages >= maxPages {
			return &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
		}
		ucq := url.Values{"catalog_name": {catName}, "max_results": {"100"}}
		if schPageToken != "" {
			ucq.Set("page_token", schPageToken)
		}
		status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/schemas?"+ucq.Encode(), tok, nil)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return s.Client.translateError("tables.ListSummaries", status, raw)
		}
		var page compatible.CatalogListSchemasResponse
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		if page.Schemas != nil {
			for _, sc := range *page.Schemas {
				if sc.Name == nil {
					continue
				}
				if schemaPattern != "" && !MatchLIKE(schemaPattern, *sc.Name) {
					continue
				}
				schemaNames = append(schemaNames, *sc.Name)
			}
		}
		if page.NextPageToken == nil || *page.NextPageToken == "" {
			break
		}
		if seenSchTokens[*page.NextPageToken] {
			return &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned a repeated page token."}
		}
		seenSchTokens[*page.NextPageToken] = true
		schPageToken = *page.NextPageToken
	}
	slices.Sort(schemaNames)

	var summaries []compatible.CatalogTableSummary
	var nextCursor *summaryCursor

	for schIdx, sch := range schemaNames {
		if cursor != nil {
			if sch < cursor.Schema || (cursor.Done && sch == cursor.Schema) {
				continue
			}
		}
		tblPageToken := ""
		afterTable := ""
		if cursor != nil && sch == cursor.Schema {
			tblPageToken = cursor.PageToken
			afterTable = cursor.After
		}
		seenTblTokens := map[string]bool{}
		for pages := 0; ; pages++ {
			if pages >= maxPages {
				return &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned too many pages."}
			}
			// Request only what remains when unfiltered and not resuming mid-page,
			// so the catalog's own page_token advances directly without re-reading.
			reqLimit := 100
			if tablePattern == "" && afterTable == "" {
				if rem := maxResults - len(summaries); rem < reqLimit {
					reqLimit = rem
				}
			}
			ucq := url.Values{
				"catalog_name": {catName},
				"schema_name":  {sch},
				"max_results":  {strconv.Itoa(reqLimit)},
			}
			if tblPageToken != "" {
				ucq.Set("page_token", tblPageToken)
			}
			status, raw, err := s.Client.doRaw(r.Context(), http.MethodGet, ucPrefix+"/tables?"+ucq.Encode(), tok, nil)
			if err != nil {
				return err
			}
			if status == http.StatusForbidden || status == http.StatusNotFound {
				// Schema disappeared or became invisible concurrently; skip it.
				break
			}
			if status != http.StatusOK {
				return s.Client.translateError("tables.ListSummaries", status, raw)
			}
			var page compatible.CatalogListTablesResponse
			if err := json.Unmarshal(raw, &page); err != nil {
				return err
			}
			ucNext := ""
			if page.NextPageToken != nil {
				ucNext = *page.NextPageToken
			}
			var tables []compatible.CatalogTableInfo
			if page.Tables != nil {
				tables = *page.Tables
			}
			midPageSplit := false
			for i, t := range tables {
				if t.Name == nil {
					continue
				}
				if afterTable != "" && *t.Name <= afterTable {
					continue
				}
				if tablePattern != "" && !MatchLIKE(tablePattern, *t.Name) {
					continue
				}
				fn := catName + "." + sch + "." + *t.Name
				if t.FullName != nil && *t.FullName != "" {
					fn = *t.FullName
				}
				summaries = append(summaries, compatible.CatalogTableSummary{
					FullName:  &fn,
					TableType: t.TableType,
				})
				if len(summaries) >= maxResults {
					// If more items remain on this UC page, resume on this page after *t.Name;
					// otherwise carry UC's own next_page_token directly!
					if i+1 < len(tables) {
						nextCursor = &summaryCursor{Schema: sch, PageToken: tblPageToken, After: *t.Name}
						midPageSplit = true
					} else if ucNext != "" {
						nextCursor = &summaryCursor{Schema: sch, PageToken: ucNext}
						midPageSplit = true
					} else if schIdx+1 < len(schemaNames) {
						nextCursor = &summaryCursor{Schema: sch, Done: true}
						midPageSplit = true
					}
					break
				}
			}
			afterTable = ""
			if midPageSplit || len(summaries) >= maxResults {
				break
			}
			if ucNext == "" {
				break
			}
			if seenTblTokens[ucNext] {
				return &httpapi.Error{Status: http.StatusBadGateway, Code: "INTERNAL_ERROR", Message: "The catalog returned a repeated page token."}
			}
			seenTblTokens[ucNext] = true
			tblPageToken = ucNext
		}
		if len(summaries) >= maxResults {
			break
		}
	}

	if summaries == nil {
		summaries = []compatible.CatalogTableSummary{}
	}
	out := compatible.CatalogListTableSummariesResponse{Tables: &summaries}
	if nextCursor != nil {
		next := encodeSummaryCursor(*nextCursor)
		out.NextPageToken = &next
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// --- Temporary table credentials ---

var tempCredAllowed = map[string]bool{
	"table_id":  true,
	"operation": true,
}

func (s *Service) temporaryTableCredentials(w http.ResponseWriter, r *http.Request, u auth.User) error {
	tok, err := s.tokenFor(r.Context(), u)
	if err != nil {
		return err
	}
	in, err := readCheckedBody[compatible.TemporaryTableCredentialsGenerateTemporaryTableCredentialsJSONBody](w, r, tempCredAllowed)
	if err != nil {
		return err
	}
	if in.TableId == nil || strings.TrimSpace(*in.TableId) == "" {
		return httpapi.Fail(http.StatusBadRequest, "table_id is required.")
	}
	if in.Operation == nil || (*in.Operation != compatible.CatalogTableOperationREAD && *in.Operation != compatible.CatalogTableOperationREADWRITE) {
		return httpapi.Fail(http.StatusBadRequest, "operation must be READ or READ_WRITE.")
	}
	ucBody := map[string]string{
		"table_id":  strings.TrimSpace(*in.TableId),
		"operation": string(*in.Operation),
	}
	// Databricks compatible API is /api/2.0/, while Unity Catalog 0.8.0 serves /api/2.1/.
	status, raw, err := s.Client.doRaw(r.Context(), http.MethodPost, ucPrefix+"/temporary-table-credentials", tok, ucBody)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		visible, err := s.canSeeTableID(r.Context(), tok, strings.TrimSpace(*in.TableId))
		if err != nil {
			return err
		}
		if visible {
			return &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: "You do not have permission for this operation."}
		}
		return errObjectNotFound
	}
	if status != http.StatusOK {
		return s.Client.translateError("temporaryTableCredentials.GenerateTemporaryTableCredentials", status, raw)
	}
	var out compatible.CatalogGenerateTemporaryTableCredentialResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) canSeeTableID(ctx context.Context, tok, tableID string) (bool, error) {
	// Find the table's full_name as DataWell's account, then test visibility as the caller.
	cats, err := s.Client.listAllCatalogsAsDataWell(ctx)
	if err != nil {
		return false, err
	}
	for _, cat := range cats {
		schemas, err := s.Client.listAllSchemasAsDataWell(ctx, cat.Name)
		if err != nil {
			return false, err
		}
		for _, sch := range schemas {
			tables, err := s.Client.listAllTablesAsDataWell(ctx, cat.Name, sch.Name)
			if err != nil {
				return false, err
			}
			for _, tbl := range tables {
				if strings.EqualFold(tbl.TableID, tableID) {
					fullName := tbl.FullName
					if fullName == "" {
						fullName = cat.Name + "." + sch.Name + "." + tbl.Name
					}
					return s.canSee(ctx, tok, ucPrefix+"/tables/"+url.PathEscape(fullName))
				}
			}
		}
	}
	return false, nil
}

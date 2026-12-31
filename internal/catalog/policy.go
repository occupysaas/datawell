package catalog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/occupysaas/datawell/internal/httpapi"
)

type opaRequest struct {
	Input opaInput `json:"input"`
}

type opaInput struct {
	Principal opaPrincipal `json:"principal"`
	Privilege string       `json:"privilege"`
	Resource  opaResource  `json:"resource"`
}

type opaPrincipal struct {
	ID         string `json:"id"`
	Email      string `json:"email"`
	ExternalID string `json:"external_id"`
}

type opaResource struct {
	ID      string        `json:"id"`
	Type    string        `json:"type"`
	Name    string        `json:"name"`
	Parents []opaResource `json:"parents"`
}

type opaResponse struct {
	Result opaResult `json:"result"`
}

type opaResult struct {
	Allow bool `json:"allow"`
}

// PolicyHandler answers Unity Catalog's OPA-format permission questions on an
// unpublished internal port reachable only from the catalog's network.
func (c *Client) PolicyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			httpapi.JSON(w, http.StatusOK, opaResponse{Result: opaResult{Allow: false}})
			return
		}
		var req opaRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			httpapi.JSON(w, http.StatusOK, opaResponse{Result: opaResult{Allow: false}})
			return
		}
		allow, err := c.Allow(r.Context(), req.Input)
		if err != nil {
			slog.Warn("catalog policy check failed; denying", "error", err)
			allow = false
		}
		httpapi.JSON(w, http.StatusOK, opaResponse{Result: opaResult{Allow: allow}})
	})
}

func normalizePrivilege(p string) string {
	return strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(p)), " ", "_")
}

// Allow evaluates a single Unity Catalog OPA authorization question according
// to DataWell's rules. Any unknown or malformed input is denied.
func (c *Client) Allow(ctx context.Context, in opaInput) (bool, error) {
	// 1. Unity Catalog's built-in admin (only UC's own signing key can sign in as it;
	// needed by setup.sh).
	if in.Principal.Email == "admin" && in.Principal.ExternalID == "" {
		return true, nil
	}
	// 2. DataWell's own account: allow without any lookup so queries never recurse.
	if in.Principal.ExternalID == DataWellExternalID && strings.EqualFold(in.Principal.Email, DataWellEmail) {
		return true, nil
	}

	// 3. Match people and service accounts strictly by DataWell's user_id (external_id).
	userID, err := strconv.ParseInt(in.Principal.ExternalID, 10, 64)
	if err != nil || userID <= 0 {
		return false, nil
	}
	acct, ok, err := c.loadAccount(ctx, c.DB, userID)
	if err != nil {
		return false, err
	}
	if !ok || !acct.Active || acct.Removed {
		return false, nil
	}
	expectedEmail, err := acct.catalogEmail()
	if err != nil || !strings.EqualFold(in.Principal.Email, expectedEmail) {
		return false, nil
	}

	// 4. Administrators may do everything.
	if acct.Administrator {
		return true, nil
	}

	resType := strings.ToLower(strings.TrimSpace(in.Resource.Type))
	priv := normalizePrivilege(in.Privilege)
	if resType == "" || priv == "" {
		return false, nil
	}

	// 5. Everyone may use the default catalog "main" (case-sensitive; sees
	// nothing inside unless shared or owned).
	if resType == "catalog" && in.Resource.Name == "main" && priv == "USE_CATALOG" {
		return true, nil
	}

	// 6. Tables have a special rule for unfinalized staging tables: only an
	// owner of the catalog or schema above, or someone with MANAGE on it and the right
	// itself, may touch an unfinished table.
	if resType == "table" {
		return c.allowTable(ctx, acct.ID, expectedEmail, in.Resource, priv)
	}

	// 7. Grants in catalog_grants on this object or any ancestor (for user or group).
	// OWNER is never granted via catalog_grants (only ownership determines OWNER).
	if priv != "OWNER" {
		var granted bool
		if priv == "CREATE_TABLE" {
			// Without the others they couldn't finish it (see allowTable), so don't let them start.
			granted, err = c.mayMake(ctx, acct.ID, in.Resource)
		} else {
			granted, err = c.hasGrant(ctx, c.DB, acct.ID, in.Resource, priv)
		}
		if err != nil {
			return false, err
		}
		if granted {
			return true, nil
		}
	}

	// 8. Owner rule: the owner of a thing may do everything with it and what is inside.
	return c.isOwnerOfOrAbove(ctx, expectedEmail, in.Resource)
}

type grantTarget struct {
	securableType string
	securableID   string
}

func collectTargets(res opaResource) []grantTarget {
	var targets []grantTarget
	add := func(t, id string) {
		t = strings.ToLower(strings.TrimSpace(t))
		id = strings.TrimSpace(id)
		if t == "" || id == "" {
			return
		}
		targets = append(targets, grantTarget{securableType: t, securableID: id})
		if t == "metastore" && id != "metastore" {
			targets = append(targets, grantTarget{securableType: "metastore", securableID: "metastore"})
		}
	}
	add(res.Type, res.ID)
	for _, p := range res.Parents {
		add(p.Type, p.ID)
	}
	return targets
}

// hasGrant looks on a thing and above it. ALL_PRIVILEGES stands for the rights that can
// be given by name, without MANAGE.
func (c *Client) hasGrant(ctx context.Context, db querier, userID int64, res opaResource, priv string) (bool, error) {
	targets := collectTargets(res)
	if len(targets) == 0 {
		return false, nil
	}
	types := make([]string, len(targets))
	ids := make([]string, len(targets))
	for i, t := range targets {
		types[i] = t.securableType
		ids[i] = t.securableID
	}
	var granted bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM catalog_grants g
			JOIN unnest($2::text[], $3::text[]) AS t(securable_type, securable_id)
			  ON g.securable_type = t.securable_type AND g.securable_id = t.securable_id
			WHERE (g.privilege = $4 OR g.privilege = 'ALL_PRIVILEGES' AND $5)
			  AND (g.user_id = $1 OR g.group_id IN (SELECT group_id FROM group_people WHERE user_id = $1))
		)`, userID, types, ids, priv, priv != "MANAGE" && slices.Contains(grantable["catalog"], priv)).Scan(&granted)
	return granted, err
}

// makes is what someone needs to make a table in a schema.
var makes = []string{"MANAGE", "CREATE_TABLE", "USE_SCHEMA", "SELECT", "MODIFY"}

func (c *Client) mayMake(ctx context.Context, user int64, schema opaResource) (bool, error) {
	for _, right := range makes {
		if has, err := c.hasGrant(ctx, c.DB, user, schema, right); err != nil || !has {
			return false, err
		}
	}
	return true, nil
}

func resourceLineage(res opaResource) (catalogID, catalogName, schemaID, schemaName string) {
	for _, p := range res.Parents {
		switch strings.ToLower(strings.TrimSpace(p.Type)) {
		case "catalog":
			catalogID, catalogName = p.ID, p.Name
		case "schema":
			schemaID, schemaName = p.ID, p.Name
		}
	}
	switch strings.ToLower(strings.TrimSpace(res.Type)) {
	case "catalog":
		catalogID, catalogName = res.ID, res.Name
	case "schema":
		schemaID, schemaName = res.ID, res.Name
	}
	return catalogID, catalogName, schemaID, schemaName
}

func (c *Client) ownsCatalogOrSchema(ctx context.Context, personEmail, catalogID, catalogName, schemaID string) (bool, error) {
	if catalogID != "" {
		owner, err := c.catalogOwnerByID(ctx, catalogID)
		if err != nil {
			return false, err
		}
		if owner != "" && strings.EqualFold(owner, personEmail) {
			return true, nil
		}
	}
	if catalogName != "" && schemaID != "" {
		owner, err := c.schemaOwnerByID(ctx, catalogName, schemaID)
		if err != nil {
			return false, err
		}
		if owner != "" && strings.EqualFold(owner, personEmail) {
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) allowTable(ctx context.Context, userID int64, personEmail string, res opaResource, priv string) (bool, error) {
	catalogID, catalogName, schemaID, schemaName := resourceLineage(res)
	// Ancestor owner (catalog or schema) may do everything, including unfinished
	// staging tables, without listing tables.
	ownsCatalog, err := c.ownsCatalogOrSchema(ctx, personEmail, catalogID, "", "")
	if err != nil || ownsCatalog {
		return ownsCatalog, err
	}
	// The catalog gives a key for a table that is or was unfinished to its OWNER, and then
	// asks nothing about what is above. So an owner also needs the use of that.
	above := opaResource{Type: "schema", ID: schemaID, Parents: []opaResource{{Type: "catalog", ID: catalogID}}}
	mayUse := func(rights ...string) (bool, error) {
		for _, right := range rights {
			on := above
			if right == "USE_CATALOG" {
				if on = above.Parents[0]; catalogName == "main" {
					continue
				}
			}
			if has, err := c.hasGrant(ctx, c.DB, userID, on, right); err != nil || !has {
				return false, err
			}
		}
		return true, nil
	}
	ownsSchema, err := c.ownsCatalogOrSchema(ctx, personEmail, "", catalogName, schemaID)
	if err != nil {
		return false, err
	}
	if ownsSchema && priv == "OWNER" {
		return mayUse("USE_CATALOG")
	}
	if ownsSchema {
		return true, nil
	}
	if catalogName == "" || schemaName == "" || res.ID == "" {
		return false, nil
	}
	// Check whether the table is finalized in the schema's list. The question about an
	// unfinished one doesn't say who made it. So only someone with MANAGE above it, who
	// could give themselves every right there, may use rights from above on it.
	owner, exists, err := c.tableOwnerByID(ctx, catalogName, schemaName, res.ID)
	if err != nil {
		return false, err
	}
	if !exists {
		if priv == "OWNER" {
			// Its maker gets the key to write it only as its owner. Whoever has all of these
			// can read, change and delete every finished table there. A managed table that was
			// deleted also counts as unfinished, until the catalog removes its files.
			if may, err := c.mayMake(ctx, userID, above); err != nil || !may {
				return false, err
			}
			return mayUse("USE_CATALOG")
		}
		manages, err := c.hasGrant(ctx, c.DB, userID, above, "MANAGE")
		if err != nil || !manages {
			return false, err
		}
		return c.hasGrant(ctx, c.DB, userID, above, priv)
	}
	owns := owner != "" && strings.EqualFold(owner, personEmail)
	if priv == "OWNER" {
		if !owns {
			return false, nil
		}
		return mayUse("USE_CATALOG", "USE_SCHEMA")
	}
	if owns {
		return true, nil
	}
	return c.hasGrant(ctx, c.DB, userID, res, priv)
}

func (c *Client) isOwnerOfOrAbove(ctx context.Context, personEmail string, res opaResource) (bool, error) {
	resType := strings.ToLower(strings.TrimSpace(res.Type))
	catalogID, catalogName, schemaID, _ := resourceLineage(res)

	ownsAncestor, err := c.ownsCatalogOrSchema(ctx, personEmail, catalogID, catalogName, schemaID)
	if err != nil || ownsAncestor {
		return ownsAncestor, err
	}

	switch resType {
	case "external_location":
		if res.ID == "" {
			return false, nil
		}
		owner, err := c.externalLocationOwnerByID(ctx, res.ID)
		if err != nil {
			return false, err
		}
		return owner != "" && strings.EqualFold(owner, personEmail), nil
	default:
		return false, nil
	}
}

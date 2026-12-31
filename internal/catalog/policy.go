package catalog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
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
	acct, ok, err := c.loadAccount(ctx, userID)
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

	// 5. Everyone may use the default catalog "main" (but sees nothing inside
	// unless shared or owned).
	if resType == "catalog" && strings.EqualFold(in.Resource.Name, "main") && priv == "USE_CATALOG" {
		return true, nil
	}

	// 6. Grants in catalog_grants on this object or any ancestor (for user or group).
	// OWNER is never granted via catalog_grants (only ownership determines OWNER).
	if priv != "OWNER" {
		granted, err := c.hasGrant(ctx, acct.ID, in.Resource, priv)
		if err != nil {
			return false, err
		}
		if granted {
			return true, nil
		}
	}

	// 7. Owner rule: the owner of a thing may do everything with it and what is inside.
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

func (c *Client) hasGrant(ctx context.Context, userID int64, res opaResource, priv string) (bool, error) {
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
	err := c.DB.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM catalog_grants g
			JOIN unnest($2::text[], $3::text[]) AS t(securable_type, securable_id)
			  ON g.securable_type = t.securable_type AND g.securable_id = t.securable_id
			WHERE (g.privilege = $4 OR g.privilege = 'ALL_PRIVILEGES')
			  AND (g.user_id = $1 OR g.group_id IN (SELECT group_id FROM group_people WHERE user_id = $1))
		)`, userID, types, ids, priv).Scan(&granted)
	return granted, err
}

func (c *Client) isOwnerOfOrAbove(ctx context.Context, personEmail string, res opaResource) (bool, error) {
	resType := strings.ToLower(strings.TrimSpace(res.Type))
	var catalogName, schemaName string
	for _, p := range res.Parents {
		switch strings.ToLower(strings.TrimSpace(p.Type)) {
		case "catalog":
			catalogName = p.Name
		case "schema":
			schemaName = p.Name
		}
	}
	switch resType {
	case "catalog":
		catalogName = res.Name
	case "schema":
		schemaName = res.Name
	}

	// Check ancestor ownership top-down first (catalog, then schema). For an
	// unfinished staging table in a schema the caller owns, this allows access
	// immediately without any table lookup.
	if catalogName != "" {
		owner, err := c.catalogOwner(ctx, catalogName)
		if err != nil {
			return false, err
		}
		if owner != "" && strings.EqualFold(owner, personEmail) {
			return true, nil
		}
	}
	if catalogName != "" && schemaName != "" {
		owner, err := c.schemaOwner(ctx, catalogName, schemaName)
		if err != nil {
			return false, err
		}
		if owner != "" && strings.EqualFold(owner, personEmail) {
			return true, nil
		}
	}

	switch resType {
	case "table":
		if catalogName == "" || schemaName == "" || res.ID == "" {
			return false, nil
		}
		// One schema-wide list cached for 5 seconds. Unfinalized staging tables
		// are not in the tables list and return "" -> false.
		owner, err := c.tableOwnerByID(ctx, catalogName, schemaName, res.ID)
		if err != nil {
			return false, err
		}
		return owner != "" && strings.EqualFold(owner, personEmail), nil
	case "external_location":
		if res.Name == "" {
			return false, nil
		}
		owner, err := c.externalLocationOwner(ctx, res.Name)
		if err != nil {
			return false, err
		}
		return owner != "" && strings.EqualFold(owner, personEmail), nil
	default:
		return false, nil
	}
}

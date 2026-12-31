package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// everyone is what the catalog's programs call the group with all people.
const everyone = "account users"

// grantable says which rights each kind of thing has. Others are refused, so that
// nobody believes that they work.
var grantable = map[string][]string{
	"metastore": {"CREATE_CATALOG"},
	"catalog":   {"ALL_PRIVILEGES", "CREATE_SCHEMA", "CREATE_TABLE", "MANAGE", "MODIFY", "SELECT", "USE_CATALOG", "USE_SCHEMA"},
	"schema":    {"ALL_PRIVILEGES", "CREATE_TABLE", "MANAGE", "MODIFY", "SELECT", "USE_SCHEMA"},
	"table":     {"ALL_PRIVILEGES", "MANAGE", "MODIFY", "SELECT"},
}

// thing is a catalog, schema, table or the metastore, as grants know it.
type thing struct {
	kind, id, name, owner string
}

// isMain is the catalog that everyone may use.
func (t thing) isMain() bool { return t.kind == "catalog" && t.name == "main" }

var errMayNotShare = &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: "Only the owner, an administrator or someone with MANAGE may change who has access."}

// fetch reads one thing from the catalog, with the rights of a token.
func (s *Service) fetch(ctx context.Context, tok, path string, into any) error {
	status, raw, err := s.Client.doRaw(ctx, http.MethodGet, ucPrefix+path, tok, nil)
	switch {
	case err != nil:
		return err
	case status == http.StatusForbidden:
		return errObjectNotFound
	case status != http.StatusOK:
		return s.Client.translateError("grants", status, raw)
	}
	return json.Unmarshal(raw, into)
}

// find returns a thing that the person may see and all above it, itself first.
func (s *Service) find(ctx context.Context, u auth.User, kind, name string) ([]thing, error) {
	tok, err := s.tokenFor(ctx, u)
	if err != nil {
		return nil, err
	}
	kind = strings.ToLower(kind)
	if grantable[kind] == nil {
		return nil, httpapi.Fail(http.StatusBadRequest, "Permissions exist for a metastore, catalog, schema or table.")
	}
	if err := validateObjectName("full_name", name); err != nil {
		return nil, err
	}
	var store struct {
		ID string `json:"metastore_id"`
	}
	if err := s.fetch(ctx, tok, "/metastore_summary", &store); err != nil {
		return nil, err
	}
	above := []thing{{kind: "metastore", id: "metastore", name: store.ID}}
	if kind == "metastore" {
		if name != store.ID {
			return nil, errObjectNotFound
		}
		return above, nil
	}
	own, err := s.Client.datawellToken(ctx)
	if err != nil {
		return nil, err
	}
	var found struct {
		ID       string `json:"id"`
		SchemaID string `json:"schema_id"`
		TableID  string `json:"table_id"`
		Name     string `json:"name"`
		Catalog  string `json:"catalog_name"`
		Schema   string `json:"schema_name"`
		Owner    string `json:"owner"`
	}
	if err := s.fetch(ctx, tok, "/"+kind+"s/"+url.PathEscape(name), &found); err != nil {
		return nil, err
	}
	first := thing{kind: kind, name: found.Name, owner: found.Owner}
	switch kind {
	case "catalog":
		first.id = found.ID
	case "schema":
		first.id, first.name = found.SchemaID, found.Catalog+"."+found.Name
	case "table":
		first.id, first.name = found.TableID, found.Catalog+"."+found.Schema+"."+found.Name
	}
	all := []thing{first}
	if kind == "table" {
		var schema struct {
			ID    string `json:"schema_id"`
			Owner string `json:"owner"`
		}
		full := found.Catalog + "." + found.Schema
		if err := s.fetch(ctx, own, "/schemas/"+url.PathEscape(full), &schema); err != nil {
			return nil, err
		}
		all = append(all, thing{"schema", schema.ID, full, schema.Owner})
	}
	if kind != "catalog" {
		var catalog struct {
			ID    string `json:"id"`
			Owner string `json:"owner"`
		}
		if err := s.fetch(ctx, own, "/catalogs/"+url.PathEscape(found.Catalog), &catalog); err != nil {
			return nil, err
		}
		all = append(all, thing{"catalog", catalog.ID, found.Catalog, catalog.Owner})
	}
	for _, t := range all {
		if t.id == "" {
			return nil, errors.New("the catalog answered without an ID")
		}
	}
	if kind != "catalog" {
		// Each answer was about a name. If something above got a new one in between, its
		// owner has nothing to say about this.
		id := found.TableID + found.SchemaID
		found.TableID, found.SchemaID = "", ""
		if err := s.fetch(ctx, tok, "/"+kind+"s/"+url.PathEscape(name), &found); err != nil {
			return nil, err
		}
		if found.TableID+found.SchemaID != id {
			return nil, &httpapi.Error{Status: http.StatusConflict, Code: "ABORTED", Message: "Something was renamed in the meantime. Try again."}
		}
	}
	return append(all, above...), nil
}

// mayShare says whether someone may change who has access to the first of these things.
func (c *Client) mayShare(ctx context.Context, db querier, user int64, up []thing) (bool, error) {
	acct, ok, err := c.loadAccount(ctx, db, user)
	if err != nil || !ok || !acct.Active || acct.Removed {
		return false, err
	}
	if acct.Administrator {
		return true, nil
	}
	email, err := acct.catalogEmail()
	if err != nil {
		return false, err
	}
	res := opaResource{Type: up[0].kind, ID: up[0].id}
	for i, t := range up {
		if t.owner != "" && strings.EqualFold(t.owner, email) {
			return true, nil
		}
		if i > 0 {
			res.Parents = append(res.Parents, opaResource{Type: t.kind, ID: t.id})
		}
	}
	return c.hasGrant(ctx, db, user, res, "MANAGE")
}

// principal is a person, a service account or a group.
type principal struct {
	user, group *int64
}

// querier is the database or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// principal finds one by name. In a transaction it can't be removed until that ends.
func (s *Service) principal(ctx context.Context, db querier, name string) (p principal, err error) {
	name = strings.TrimSpace(name)
	group := name
	if strings.EqualFold(name, everyone) {
		group = "users"
	}
	if name != "" {
		err = db.QueryRow(ctx, "SELECT user_id FROM users WHERE (email_matches(email, $1) OR application_id::text = lower($1)) AND NOT removed FOR SHARE", name).Scan(&p.user)
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			err = db.QueryRow(ctx, "SELECT group_id FROM groups g WHERE lower(group_name(g)) = lower($1) FOR SHARE", group).Scan(&p.group)
			if errors.Is(err, pgx.ErrNoRows) && p.user != nil {
				err = nil
			}
		}
	}
	if name == "" || errors.Is(err, pgx.ErrNoRows) {
		return p, httpapi.Fail(http.StatusBadRequest, "The principal must be the email address, application ID or group name of someone who exists.")
	}
	if p.user != nil && p.group != nil {
		return principal{}, httpapi.Fail(http.StatusBadRequest, "A person and a group both have this name. Give the group another one.")
	}
	return p, err
}

// right is what one principal has on one thing.
type right struct {
	Kind, ID, Privilege, Principal string
}

// rights reads those on some things. asks is who wants to know: 0 for all rights, or
// a person, who gets their own and those of their groups. only is one principal, or
// with through also the groups that they are in.
func (s *Service) rights(ctx context.Context, db querier, things []thing, asks int64, only *principal, through bool) ([]right, error) {
	kinds, ids := make([]string, len(things)), make([]string, len(things))
	for i, t := range things {
		kinds[i], ids[i] = t.kind, t.id
	}
	if only == nil {
		only = &principal{}
	}
	rows, err := db.Query(ctx, `
		SELECT g.securable_type, g.securable_id, g.privilege,
			coalesce(u.email::text, u.application_id::text, CASE WHEN r.built_in = 'everyone' THEN $7 ELSE group_name(r) END) AS principal
		FROM catalog_grants g JOIN unnest($1::text[], $2::text[]) t (kind, id) ON g.securable_type = t.kind AND g.securable_id = t.id
			LEFT JOIN users u ON u.user_id = g.user_id LEFT JOIN groups r ON r.group_id = g.group_id
		WHERE ($3::bigint = 0 OR g.user_id = $3 OR g.group_id IN (SELECT group_id FROM group_people WHERE user_id = $3))
			AND ($4::bigint IS NULL AND $5::bigint IS NULL OR g.user_id = $4 OR g.group_id = $5
				OR $6 AND g.group_id IN (SELECT group_id FROM group_people WHERE user_id = $4))
		ORDER BY principal, g.privilege`, kinds, ids, asks, only.user, only.group, through, everyone)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[right])
	if err != nil {
		return nil, err
	}
	for _, t := range things {
		if !t.isMain() {
			continue
		}
		var group int64
		if err := db.QueryRow(ctx, "SELECT group_id FROM groups WHERE built_in = 'everyone'").Scan(&group); err != nil {
			return nil, err
		}
		always := right{t.kind, t.id, "USE_CATALOG", everyone}
		if (only.user == nil && only.group == nil || only.group != nil && *only.group == group || only.user != nil && through) && !slices.Contains(all, always) {
			all = append(all, always)
		}
	}
	return all, nil
}

// question is what both reading operations have in common.
type question struct {
	up     []thing
	shares int // of how many of these, from the first on, the person may see all rights
	only   *principal
	other  bool // only is another person
	start  int
	length int // 0 for all
}

func (s *Service) question(r *http.Request, u auth.User) (q question, err error) {
	ctx, query := r.Context(), r.URL.Query()
	if q.length, err = parseMaxResults(query, 0); err != nil {
		return q, err
	}
	if text := query.Get("page_token"); text != "" {
		if q.start, err = strconv.Atoi(text); err != nil || q.start < 0 {
			return q, httpapi.Fail(http.StatusBadRequest, "page_token isn't one that was given out.")
		}
	}
	if q.up, err = s.find(ctx, u, r.PathValue("securable_type"), r.PathValue("full_name")); err != nil {
		return q, err
	}
	for ; q.shares < len(q.up); q.shares++ {
		if may, err := s.Client.mayShare(ctx, s.DB, u.ID, q.up[q.shares:]); err != nil {
			return q, err
		} else if !may {
			break
		}
	}
	if name := query.Get("principal"); name != "" {
		p, err := s.principal(ctx, s.DB, name)
		var unknown *httpapi.Error
		if err != nil && (q.shares > 0 || !errors.As(err, &unknown)) {
			return q, err
		}
		own := p.user != nil && *p.user == u.ID
		if p.group != nil {
			if err := s.DB.QueryRow(ctx, "SELECT EXISTS (SELECT FROM group_people WHERE group_id = $1 AND user_id = $2)", p.group, u.ID).Scan(&own); err != nil {
				return q, err
			}
		}
		if q.shares == 0 && !own {
			// The same answer whether or not they exist.
			return q, &httpapi.Error{Status: http.StatusForbidden, Code: "PERMISSION_DENIED", Message: "You can ask only about yourself and your groups."}
		}
		q.only, q.other = &p, p.user != nil && !own
	}
	return q, nil
}

// grouped sorts rights by principal and cuts out one page. Each of its parts is about
// one principal.
func grouped(all []right, start, length int) (parts [][]right, next *string) {
	slices.SortStableFunc(all, func(a, b right) int { return strings.Compare(a.Principal, b.Principal) })
	for i, r := range all {
		if i == 0 || all[i-1].Principal != r.Principal {
			parts = append(parts, nil)
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], r)
	}
	parts = parts[min(start, len(parts)):]
	if length > 0 && len(parts) > length {
		parts, next = parts[:length], new(strconv.Itoa(start+length))
	}
	return parts, next
}

func assignments(parts [][]right) *[]compatible.CatalogPrivilegeAssignment {
	out := make([]compatible.CatalogPrivilegeAssignment, len(parts))
	for i, part := range parts {
		names := make([]compatible.CatalogPrivilege, len(part))
		for j, r := range part {
			names[j] = compatible.CatalogPrivilege(r.Privilege)
		}
		out[i] = compatible.CatalogPrivilegeAssignment{Principal: &part[0].Principal, Privileges: &names}
	}
	return &out
}

// seen reads what the person may know: all rights on the things that they may share, and
// their own and those of their groups on the rest.
func (s *Service) seen(ctx context.Context, u auth.User, q question, things []thing, through bool) ([]right, error) {
	n := min(q.shares, len(things))
	all, err := s.rights(ctx, s.DB, things[:n], 0, q.only, through)
	if err != nil || n == len(things) || q.other {
		return all, err
	}
	own, err := s.rights(ctx, s.DB, things[n:], u.ID, q.only, through)
	return append(all, own...), err
}

func (s *Service) getGrants(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q, err := s.question(r, u)
	if err != nil {
		return err
	}
	all, err := s.seen(r.Context(), u, q, q.up[:1], false)
	if err != nil {
		return err
	}
	parts, next := grouped(all, q.start, q.length)
	httpapi.JSON(w, http.StatusOK, compatible.CatalogGetPermissionsResponse{PrivilegeAssignments: assignments(parts), NextPageToken: next})
	return nil
}

func (s *Service) getEffectiveGrants(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q, err := s.question(r, u)
	if err != nil {
		return err
	}
	things := q.up
	if len(things) > 1 { // rights on the metastore are about nothing inside
		things = things[:len(things)-1]
	}
	all, err := s.seen(r.Context(), u, q, things, true)
	if err != nil {
		return err
	}
	parts, next := grouped(all, q.start, q.length)
	out := make([]compatible.CatalogEffectivePrivilegeAssignment, len(parts))
	for i, part := range parts {
		rights := make([]compatible.CatalogEffectivePrivilege, len(part))
		for j, one := range part {
			rights[j].Privilege = new(compatible.CatalogPrivilege(one.Privilege))
			from := q.up[slices.IndexFunc(q.up, func(t thing) bool { return t.kind == one.Kind && t.id == one.ID })]
			if from != q.up[0] {
				rights[j].InheritedFromName = &from.name
				rights[j].InheritedFromType = new(compatible.CatalogSecurableType(strings.ToUpper(from.kind)))
			}
		}
		out[i] = compatible.CatalogEffectivePrivilegeAssignment{Principal: &part[0].Principal, Privileges: &rights}
	}
	httpapi.JSON(w, http.StatusOK, compatible.CatalogEffectivePermissionsList{PrivilegeAssignments: &out, NextPageToken: next})
	return nil
}

func (s *Service) updateGrants(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	in, err := readCheckedBody[compatible.GrantsUpdateJSONBody](w, r, map[string]bool{"changes": true, "omit_permissions_in_response": true})
	if err != nil {
		return err
	}
	up, err := s.find(ctx, u, r.PathValue("securable_type"), r.PathValue("full_name"))
	if err != nil {
		return err
	}
	changes := []compatible.CatalogPermissionsChange{}
	if in.Changes != nil {
		changes = *in.Changes
	}
	if len(changes) > 100 {
		return httpapi.Fail(http.StatusBadRequest, "One request can have 100 changes.")
	}
	out := compatible.CatalogUpdatePermissionsResponse{}
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// A role or a group can end at the same moment too. This lock comes before any other.
		if err := auth.LockAdministration(ctx, tx); err != nil {
			return err
		}
		// One at a time, so that nobody shares with a right that is just being taken away.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('catalog grants'))"); err != nil {
			return err
		}
		if may, err := s.Client.mayShare(ctx, tx, u.ID, up); err != nil {
			return err
		} else if !may {
			return errMayNotShare
		}
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		for _, c := range changes {
			if err := s.change(ctx, tx, up, c); err != nil {
				return err
			}
		}
		// Only now, so that the order of the changes doesn't matter.
		for _, c := range changes {
			if err := s.mayCreate(ctx, tx, up, c); err != nil {
				return err
			}
		}
		if in.OmitPermissionsInResponse != nil && *in.OmitPermissionsInResponse {
			return nil
		}
		all, err := s.rights(ctx, tx, up[:1], 0, nil, false)
		if err != nil {
			return err
		}
		parts, _ := grouped(all, 0, 0)
		out.PrivilegeAssignments = assignments(parts)
		return nil
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// change adds and removes what one principal has on the first of these things.
func (s *Service) change(ctx context.Context, tx pgx.Tx, up []thing, c compatible.CatalogPermissionsChange) error {
	on := up[0]
	name := ""
	if c.Principal != nil {
		name = *c.Principal
	}
	who, err := s.principal(ctx, tx, name)
	if err != nil {
		return err
	}
	names := func(list *[]compatible.CatalogPrivilege) ([]string, error) {
		out := []string{}
		if list == nil {
			return out, nil
		}
		for _, p := range *list {
			known := normalizePrivilege(string(p))
			if !slices.Contains(grantable[on.kind], known) {
				return nil, httpapi.Fail(http.StatusBadRequest, "DataWell has no right "+known+" on a "+on.kind+".")
			}
			out = append(out, known)
		}
		return out, nil
	}
	add, err := names(c.Add)
	if err != nil {
		return err
	}
	remove, err := names(c.Remove)
	if err != nil {
		return err
	}
	for _, p := range add {
		if slices.Contains(remove, p) {
			return httpapi.Fail(http.StatusBadRequest, "One change can't add and remove "+p+".")
		}
	}
	if on.isMain() && who.group != nil && slices.Contains(remove, "USE_CATALOG") {
		var all bool
		if err := tx.QueryRow(ctx, "SELECT built_in = 'everyone' IS TRUE FROM groups WHERE group_id = $1", who.group).Scan(&all); err != nil {
			return err
		}
		if all {
			return httpapi.Fail(http.StatusBadRequest, "Everyone may use the catalog main. It shows nothing that isn't shared.")
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM catalog_grants WHERE securable_type = $1 AND securable_id = $2 AND privilege = ANY ($3)
		AND user_id IS NOT DISTINCT FROM $4 AND group_id IS NOT DISTINCT FROM $5`, on.kind, on.id, remove, who.user, who.group); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO catalog_grants (securable_type, securable_id, privilege, user_id, group_id)
		SELECT $1, $2, p, $4, $5 FROM (SELECT DISTINCT unnest($3::text[])) x (p) ON CONFLICT DO NOTHING`, on.kind, on.id, add, who.user, who.group)
	return err
}

// mayCreate refuses a change that gives CREATE_TABLE to someone who still couldn't make
// a table.
func (s *Service) mayCreate(ctx context.Context, tx pgx.Tx, up []thing, c compatible.CatalogPermissionsChange) error {
	if c.Add == nil || !slices.ContainsFunc(*c.Add, func(p compatible.CatalogPrivilege) bool { return normalizePrivilege(string(p)) == "CREATE_TABLE" }) {
		return nil
	}
	who, err := s.principal(ctx, tx, *c.Principal)
	if err != nil {
		return err
	}
	kinds, ids := []string{}, []string{}
	for _, t := range up {
		kinds, ids = append(kinds, t.kind), append(ids, t.id)
	}
	var missing []string
	if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(need), '{}') FROM unnest($5::text[]) need WHERE NOT EXISTS (
		SELECT FROM catalog_grants g JOIN unnest($1::text[], $2::text[]) t (kind, id) ON g.securable_type = t.kind AND g.securable_id = t.id
		WHERE (g.privilege = need OR g.privilege = 'ALL_PRIVILEGES' AND need <> 'MANAGE')
			AND (g.user_id = $3 OR g.group_id = $4 OR g.group_id IN (SELECT group_id FROM group_people WHERE user_id = $3)))`,
		kinds, ids, who.user, who.group, makes).Scan(&missing); err != nil {
		return err
	}
	if len(missing) > 0 {
		return httpapi.Fail(http.StatusBadRequest, "CREATE_TABLE works only together with others on the same schema or catalog. Add "+strings.Join(missing, ", ")+" too, or make them the owner of a schema.")
	}
	return nil
}

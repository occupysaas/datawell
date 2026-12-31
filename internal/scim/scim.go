// Package scim answers the compatible operations for people, service accounts and groups.
// They follow RFC 7643 and RFC 7644, as far as programs written for Databricks use them.
//
// Only administrators may use them. Everyone may ask who they are themselves.
package scim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Service answers the operations.
type Service struct {
	DB   *pgxpool.Pool
	Auth *auth.Service
}

// kind is what users, service accounts and groups have in common.
type kind struct {
	path, schema string
	people       bool
	where        string            // which rows of the table t
	columns      map[string]string // attributes to search and sort by, in lower case
	sort         string
}

const core = "urn:ietf:params:scim:schemas:core:2.0:"

var (
	users = &kind{
		path: "Users", schema: core + "User", people: true, where: "t.application_id IS NULL AND NOT t.removed", sort: "username",
		columns: map[string]string{"id": "t.user_id::text", "username": "t.email::text", "displayname": "t.display_name", "externalid": "t.external_id"},
	}
	services = &kind{
		path: "ServicePrincipals", schema: core + "ServicePrincipal", people: true, where: "t.application_id IS NOT NULL AND NOT t.removed", sort: "displayname",
		columns: map[string]string{"id": "t.user_id::text", "applicationid": "t.application_id::text", "displayname": "t.display_name", "externalid": "t.external_id"},
	}
	groups = &kind{
		path: "Groups", schema: core + "Group", where: "true", sort: "displayname",
		columns: map[string]string{"id": "t.group_id::text", "displayname": "group_name(t)", "externalid": "t.external_id"},
	}
)

const base = "/api/2.0/preview/scim/v2/"

// Routes adds the operations.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+base+"Me", s.Auth.Require(func(w http.ResponseWriter, r *http.Request, u auth.User) error {
		return s.one(w, r, users, u.ID, "true", http.StatusOK)
	}))
	for _, k := range []*kind{users, services, groups} {
		mux.HandleFunc("GET "+base+k.path, s.admin(k, s.list))
		mux.HandleFunc("POST "+base+k.path, s.admin(k, s.create))
		mux.HandleFunc("GET "+base+k.path+"/{id}", s.admin(k, func(w http.ResponseWriter, r *http.Request, _ auth.User, k *kind) error {
			return s.one(w, r, k, httpapi.ID(r, "id"), k.where, http.StatusOK)
		}))
		mux.HandleFunc("PUT "+base+k.path+"/{id}", s.admin(k, s.replace))
		mux.HandleFunc("PATCH "+base+k.path+"/{id}", s.admin(k, s.patch))
		mux.HandleFunc("DELETE "+base+k.path+"/{id}", s.admin(k, s.remove))
	}
}

func (s *Service) admin(k *kind, h func(http.ResponseWriter, *http.Request, auth.User, *kind) error) http.HandlerFunc {
	return s.Auth.Require(func(w http.ResponseWriter, r *http.Request, u auth.User) error {
		if !u.Administrator {
			return httpapi.Fail(http.StatusForbidden, "Only an administrator can manage accounts and groups.")
		}
		return h(w, r, u, k)
	})
}

func bad(format string, a ...any) error {
	return httpapi.Fail(http.StatusBadRequest, fmt.Sprintf(format, a...))
}

func (k *kind) missing() error {
	return httpapi.Fail(http.StatusNotFound, "There is nothing with this id in "+k.path+".")
}

type object = map[string]any

func (k *kind) query(where string) string {
	if k.people {
		return `SELECT t.user_id, t.display_name, coalesce(t.external_id, ''), t.active, coalesce(t.email::text, ''), coalesce(t.application_id::text, ''),
				(SELECT coalesce(array_agg(e.name ORDER BY e.name), '{}') FROM entitlements e WHERE e.user_id = t.user_id),
				(SELECT coalesce(jsonb_agg(jsonb_build_object('value', g.group_id::text, 'display', group_name(g), 'type', 'direct', '$ref', 'Groups/' || g.group_id) ORDER BY group_name(g)), '[]')
					FROM group_people p JOIN groups g USING (group_id) WHERE p.user_id = t.user_id)
			FROM users t WHERE ` + where
	}
	return `SELECT t.group_id, group_name(t), coalesce(t.external_id, ''), true, '', '',
			(SELECT coalesce(array_agg(e.name ORDER BY e.name), '{}') FROM entitlements e WHERE e.group_id = t.group_id),
			(SELECT coalesce(jsonb_agg(jsonb_build_object('value', u.user_id::text, 'display', u.display_name,
					'$ref', CASE WHEN u.application_id IS NULL THEN 'Users/' ELSE 'ServicePrincipals/' END || u.user_id) ORDER BY u.display_name, u.user_id), '[]')
				FROM users u WHERE NOT u.removed AND u.user_id IN (SELECT user_id FROM group_people WHERE group_id = t.group_id
					UNION SELECT user_id FROM group_members WHERE group_id = t.group_id))
		FROM groups t WHERE ` + where
}

func (s *Service) read(ctx context.Context, k *kind, where string, args ...any) ([]object, error) {
	rows, err := s.DB.Query(ctx, k.query(where), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (object, error) {
		var id int64
		var name, external, email, application string
		var active bool
		var rights []string
		var related json.RawMessage
		if err := row.Scan(&id, &name, &external, &active, &email, &application, &rights, &related); err != nil {
			return nil, err
		}
		entitlements := make([]object, len(rights))
		for i, right := range rights {
			entitlements[i] = object{"value": right}
		}
		out := object{"schemas": []string{k.schema}, "id": strconv.FormatInt(id, 10), "displayName": name, "entitlements": entitlements}
		if external != "" {
			out["externalId"] = external
		}
		if !k.people {
			out["members"], out["meta"] = related, object{"resourceType": "WorkspaceGroup"}
			return out, nil
		}
		out["active"], out["groups"] = active, related
		if application != "" {
			out["applicationId"] = application
		}
		if k == users {
			out["userName"] = email + application // a program that asks who it is
			if email != "" {
				out["emails"] = []object{{"value": email, "type": "work", "primary": true}}
			}
		}
		return out, nil
	})
}

// choose keeps the attributes that a request asks for.
func choose(q url.Values, all []object) {
	names := func(parameter string) (list []string) {
		for name := range strings.SplitSeq(q.Get(parameter), ",") {
			if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
				list = append(list, name)
			}
		}
		return list
	}
	wanted, unwanted := names("attributes"), names("excludedAttributes")
	has := func(list []string, name string) bool {
		return slices.ContainsFunc(list, func(n string) bool { return n == strings.ToLower(name) })
	}
	for _, o := range all {
		for name := range o {
			if name != "id" && name != "schemas" && (len(wanted) > 0 && !has(wanted, name) || has(unwanted, name)) {
				delete(o, name)
			}
		}
	}
}

func (s *Service) one(w http.ResponseWriter, r *http.Request, k *kind, id int64, where string, status int) error {
	column := "t.group_id"
	if k.people {
		column = "t.user_id"
	}
	found, err := s.read(r.Context(), k, "("+where+") AND "+column+" = $1", id)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return k.missing()
	}
	choose(r.URL.Query(), found)
	httpapi.JSON(w, status, found[0])
	return nil
}

var comparison = regexp.MustCompile(`^\s*([A-Za-z]+)\s+([A-Za-z]{2})\s+("(?:[^"\\]|\\.)*")\s*$`)

// condition turns a filter such as userName eq "ada@example.com" into SQL about $1.
func (k *kind) condition(filter string) (where, value string, err error) {
	if strings.TrimSpace(filter) == "" {
		return "$1::text IS NOT NULL", "", nil
	}
	parts := comparison.FindStringSubmatch(filter)
	if parts == nil {
		return "", "", bad(`Use one comparison as the filter, such as displayName eq "Ada".`)
	}
	column, ok := k.columns[strings.ToLower(parts[1])]
	if !ok {
		return "", "", bad("%s can't be filtered by %s.", k.path, parts[1])
	}
	if err := json.Unmarshal([]byte(parts[3]), &value); err != nil {
		return "", "", bad("The text in the filter isn't valid.")
	}
	column = "coalesce(lower(" + column + "), '')"
	switch strings.ToLower(parts[2]) {
	case "eq":
		return column + " = lower($1)", value, nil
	case "ne":
		return column + " <> lower($1)", value, nil
	case "co":
		return "strpos(" + column + ", lower($1)) > 0", value, nil
	case "sw":
		return "starts_with(" + column + ", lower($1))", value, nil
	}
	return "", "", bad("The filter can use eq, ne, co and sw.")
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ auth.User, k *kind) error {
	q := r.URL.Query()
	where, value, err := k.condition(q.Get("filter"))
	if err != nil {
		return err
	}
	where = "(" + k.where + ") AND " + where
	number := func(name string, fallback int64) int64 {
		if q.Get(name) == "" {
			return fallback
		}
		n, parseErr := strconv.ParseInt(q.Get(name), 10, 64)
		if parseErr != nil {
			err = bad("%s must be a whole number.", name)
		}
		return max(n, 0) // the standard reads a negative number as 0
	}
	start, count := max(number("startIndex", 1), 1), min(number("count", 100), 1000)
	if err != nil {
		return err
	}
	by := strings.ToLower(q.Get("sortBy"))
	if by == "" {
		by = k.sort
	}
	column, ok := k.columns[by]
	if !ok {
		return bad("%s can't be sorted by %s.", k.path, q.Get("sortBy"))
	}
	order := " ASC"
	if q.Get("sortOrder") == "descending" {
		order = " DESC"
	}
	table, id := "groups", "t.group_id"
	if k.people {
		table, id = "users", "t.user_id"
	}
	var total int64
	if err := s.DB.QueryRow(r.Context(), "SELECT count(*) FROM "+table+" t WHERE "+where, value).Scan(&total); err != nil {
		return err
	}
	found, err := s.read(r.Context(), k, where+" ORDER BY lower("+column+")"+order+", "+id+" LIMIT $2 OFFSET $3", value, count, start-1)
	if err != nil {
		return err
	}
	choose(q, found)
	httpapi.JSON(w, http.StatusOK, object{
		"schemas":   []string{"urn:ietf:params:scim:api:messages:2.0:ListResponse"},
		"Resources": found, "totalResults": total, "startIndex": start, "itemsPerPage": len(found),
	})
	return nil
}

// reference is an entry of a list: a member, or a right.
type reference struct {
	Value string `json:"value"`
}

// resource is what a client sends. What it leaves out is nil.
type resource struct {
	UserName      string `json:"userName"`
	ApplicationID string `json:"applicationId"`
	DisplayName   string `json:"displayName"`
	Name          struct {
		Formatted  string `json:"formatted"`
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	} `json:"name"`
	Active       *bool       `json:"active"`
	ExternalID   string      `json:"externalId"`
	Entitlements []reference `json:"entitlements"`
	Members      []reference `json:"members"`
}

func (in resource) name() string {
	for _, name := range []string{in.DisplayName, in.Name.Formatted, in.Name.GivenName + " " + in.Name.FamilyName, in.UserName} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return ""
}

func checkName(name string) error {
	if n := utf8.RuneCountInString(name); n < 1 || n > 255 {
		return bad("displayName must have 1 to 255 characters.")
	}
	return nil
}

func values(list []reference) []string {
	out := make([]string, len(list))
	for i, entry := range list {
		out[i] = entry.Value
	}
	return out
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, u auth.User, k *kind) error {
	in, err := httpapi.Read[resource](w, r)
	if err != nil {
		return err
	}
	name, ctx := in.name(), r.Context()
	if err := checkName(name); err != nil {
		return err
	}
	if k == users {
		in.UserName = strings.TrimSpace(in.UserName)
		if a, err := mail.ParseAddress(in.UserName); err != nil || a.Address != in.UserName {
			return bad("userName must be an email address.")
		}
		if auth.ReservedEmail(in.UserName) {
			return bad("That userName is reserved.")
		}
	}
	var id int64
	err = s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		var err error
		switch k {
		case groups:
			err = tx.QueryRow(ctx, "INSERT INTO groups (name, external_id) VALUES ($1, nullif($2, '')) RETURNING group_id", name, in.ExternalID).Scan(&id)
		case services:
			err = tx.QueryRow(ctx, `INSERT INTO users (application_id, display_name, external_id, password_hash, active)
				VALUES (coalesce(nullif($1, '')::uuid, gen_random_uuid()), $2, nullif($3, ''), '', coalesce($4, true)) RETURNING user_id`,
				in.ApplicationID, name, in.ExternalID, in.Active).Scan(&id)
		default:
			// Someone who was removed comes back as the same person, without what they could do.
			err = tx.QueryRow(ctx, `INSERT INTO users (email, display_name, external_id, password_hash, active)
				VALUES ($1, $2, nullif($3, ''), '', coalesce($4, true))
				ON CONFLICT (email) DO UPDATE SET removed = false, active = excluded.active, display_name = excluded.display_name,
					external_id = excluded.external_id, password_hash = '' WHERE users.removed
				RETURNING user_id`, in.UserName, name, in.ExternalID, in.Active).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return taken
			}
		}
		if err != nil {
			return err
		}
		if err := k.setRights(ctx, tx, id, "add", values(in.Entitlements)); err != nil {
			return err
		}
		if k == groups {
			return setMembers(ctx, tx, id, "add", values(in.Members))
		}
		return nil
	})
	if err != nil {
		return explain(err)
	}
	return s.one(w, r, k, id, k.where, http.StatusCreated)
}

var taken = &httpapi.Error{Status: http.StatusConflict, Code: "RESOURCE_ALREADY_EXISTS", Message: "This name is taken."}

func explain(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505": // not unique
			return taken
		case "22P02":
			return bad("applicationId must be a UUID.")
		}
		if pg.ConstraintName == "groups_reserved" {
			return taken
		}
	}
	return err
}

// lock finds what a change is about, and keeps others from changing it.
func (k *kind) lock(ctx context.Context, tx pgx.Tx, id int64) (builtIn string, err error) {
	sql := "SELECT coalesce(built_in, '') FROM groups t WHERE group_id = $1 FOR UPDATE"
	if k.people {
		sql = "SELECT '' FROM users t WHERE user_id = $1 AND " + k.where + " FOR UPDATE"
	}
	err = tx.QueryRow(ctx, sql, id).Scan(&builtIn)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", k.missing()
	}
	return builtIn, err
}

func (s *Service) change(w http.ResponseWriter, r *http.Request, u auth.User, k *kind, do func(tx pgx.Tx, id int64) error) error {
	id := httpapi.ID(r, "id")
	err := s.Auth.Administer(r.Context(), u, func(tx pgx.Tx) error {
		if _, err := k.lock(r.Context(), tx, id); err != nil {
			return err
		}
		return do(tx, id)
	})
	if err != nil {
		return explain(err)
	}
	return s.one(w, r, k, id, k.where, http.StatusOK)
}

func (s *Service) replace(w http.ResponseWriter, r *http.Request, u auth.User, k *kind) error {
	in, err := httpapi.Read[resource](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	return s.change(w, r, u, k, func(tx pgx.Tx, id int64) error {
		if k == users && in.UserName != "" {
			var same bool
			if err := tx.QueryRow(ctx, "SELECT email_matches(email, $2) FROM users WHERE user_id = $1", id, in.UserName).Scan(&same); err != nil {
				return err
			}
			if !same {
				return bad("userName can't be changed.")
			}
			in.UserName = "" // it isn't a name to show
		}
		if name := in.name(); name != "" {
			if err := k.set(ctx, tx, id, "displayname", name); err != nil {
				return err
			}
		}
		if err := k.set(ctx, tx, id, "externalid", in.ExternalID); err != nil {
			return err
		}
		if k.people && in.Active != nil {
			if err := auth.ChangeAccount(ctx, tx, id, in.Active, nil); err != nil {
				return err
			}
		}
		if err := k.setRights(ctx, tx, id, "replace", values(in.Entitlements)); err != nil {
			return err
		}
		if k == groups {
			return setMembers(ctx, tx, id, "replace", values(in.Members))
		}
		return nil
	})
}

// set changes a text.
func (k *kind) set(ctx context.Context, tx pgx.Tx, id int64, attribute, value string) error {
	table, key := "users", "user_id"
	if !k.people {
		table, key = "groups", "group_id"
	}
	if attribute == "externalid" {
		_, err := tx.Exec(ctx, "UPDATE "+table+" SET external_id = nullif($2, '') WHERE "+key+" = $1", id, value)
		return err
	}
	value = strings.TrimSpace(value)
	if err := checkName(value); err != nil {
		return err
	}
	if k.people {
		_, err := tx.Exec(ctx, "UPDATE users SET display_name = $2 WHERE user_id = $1", id, value)
		return err
	}
	builtIn, err := k.lock(ctx, tx, id)
	if err != nil {
		return err
	}
	if builtIn != "" {
		if strings.EqualFold(value, map[string]string{"everyone": "users", "administrators": "admins"}[builtIn]) {
			return nil
		}
		return bad("This group is built in and keeps its name.")
	}
	_, err = tx.Exec(ctx, "UPDATE groups SET name = $2 WHERE group_id = $1", id, value)
	return err
}

// setRights adds, removes or replaces rights.
func (k *kind) setRights(ctx context.Context, tx pgx.Tx, id int64, op string, names []string) error {
	column := "group_id"
	if k.people {
		column = "user_id"
	}
	for _, name := range names {
		if !slices.Contains([]string{"workspace-access", "databricks-sql-access", "allow-cluster-create", "allow-instance-pool-create"}, name) {
			return bad("DataWell has no right called %q.", name)
		}
	}
	var err error
	switch op {
	case "remove":
		_, err = tx.Exec(ctx, "DELETE FROM entitlements WHERE "+column+" = $1 AND name = ANY($2)", id, names)
		return err
	case "replace":
		if _, err = tx.Exec(ctx, "DELETE FROM entitlements WHERE "+column+" = $1 AND name <> ALL($2)", id, names); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, "INSERT INTO entitlements (name, "+column+") SELECT DISTINCT n, $1::bigint FROM unnest($2::text[]) n ON CONFLICT DO NOTHING", id, names)
	return err
}

// setMembers adds, removes or replaces who is in a group.
func setMembers(ctx context.Context, tx pgx.Tx, id int64, op string, members []string) error {
	var builtIn string
	var managed bool
	if err := tx.QueryRow(ctx, `SELECT coalesce(built_in, ''), EXISTS (SELECT FROM provider_groups p WHERE p.group_id = g.group_id)
		FROM groups g WHERE group_id = $1`, id).Scan(&builtIn, &managed); err != nil {
		return err
	}
	ids := make([]int64, len(members))
	for i, text := range members {
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return bad("Each member needs the id of a person or a service account.")
		}
		ids[i] = n
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	current, err := memberIDs(ctx, tx, id)
	if err != nil {
		return err
	}
	var add, remove []int64
	for _, n := range ids {
		if in := slices.Contains(current, n); op != "remove" && !in {
			add = append(add, n)
		} else if op == "remove" && in {
			remove = append(remove, n)
		}
	}
	if op == "replace" {
		for _, n := range current {
			if !slices.Contains(ids, n) {
				remove = append(remove, n)
			}
		}
	}
	if len(add)+len(remove) == 0 {
		return nil
	}
	switch {
	case builtIn == "everyone":
		return bad("Everyone is in this group. That can't be changed.")
	case managed:
		return bad("The identity provider manages this group. Change who is in it there.")
	}
	var there int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE user_id = ANY($1) AND NOT removed", add).Scan(&there); err != nil {
		return err
	}
	if there != len(add) {
		return bad("Members must be people or service accounts that exist. A group can't be in a group.")
	}
	if builtIn == "administrators" {
		for _, n := range add {
			if err := auth.ChangeAccount(ctx, tx, n, nil, new(true)); err != nil {
				return err
			}
		}
		for _, n := range remove {
			if err := auth.ChangeAccount(ctx, tx, n, nil, new(false)); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := tx.Exec(ctx, "INSERT INTO group_members (group_id, user_id) SELECT $1::bigint, unnest($2::bigint[])", id, add); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "DELETE FROM group_members WHERE group_id = $1 AND user_id = ANY($2)", id, remove)
	return err
}

func memberIDs(ctx context.Context, tx pgx.Tx, id int64) ([]int64, error) {
	rows, err := tx.Query(ctx, "SELECT user_id FROM group_people WHERE group_id = $1 UNION SELECT user_id FROM group_members WHERE group_id = $1", id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

type operation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// entry is a path such as members[value eq "7"].
var entry = regexp.MustCompile(`^([A-Za-z]+)(?:\[\s*value\s+eq\s+"([^"]*)"\s*\])?$`)

func (s *Service) patch(w http.ResponseWriter, r *http.Request, u auth.User, k *kind) error {
	in, err := httpapi.Read[struct{ Operations []operation }](w, r)
	if err != nil {
		return err
	}
	return s.change(w, r, u, k, func(tx pgx.Tx, id int64) error {
		for _, o := range in.Operations {
			o.Op = strings.ToLower(o.Op)
			if !slices.Contains([]string{"add", "remove", "replace"}, o.Op) {
				return bad("op must be add, remove or replace.")
			}
			if o.Path != "" {
				if err := k.apply(r.Context(), tx, id, o); err != nil {
					return err
				}
				continue
			}
			// Without a path, the value holds the attributes.
			var attributes map[string]json.RawMessage
			if json.Unmarshal(o.Value, &attributes) != nil || o.Op == "remove" {
				return bad("An operation without a path needs an object as its value.")
			}
			for name, value := range attributes {
				if name == "schemas" || name == "id" {
					continue
				}
				if err := k.apply(r.Context(), tx, id, operation{Op: o.Op, Path: name, Value: value}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (k *kind) apply(ctx context.Context, tx pgx.Tx, id int64, o operation) error {
	parts := entry.FindStringSubmatch(o.Path)
	if parts == nil {
		return bad("DataWell can't change %q.", o.Path)
	}
	attribute := strings.ToLower(parts[1])
	switch {
	case attribute == "entitlements" || attribute == "members" && k == groups:
		list, err := references(o.Value)
		if err != nil {
			return err
		}
		if parts[2] != "" {
			if o.Op != "remove" {
				return bad("Only remove can name one entry in its path.")
			}
			list = []string{parts[2]}
		} else if o.Op == "remove" && len(list) == 0 { // all of them
			o.Op = "replace"
		}
		if attribute == "members" {
			return setMembers(ctx, tx, id, o.Op, list)
		}
		return k.setRights(ctx, tx, id, o.Op, list)
	case parts[2] != "":
		return bad("DataWell can't change %q.", o.Path)
	case attribute == "active" && k.people:
		var on bool
		var text string
		if json.Unmarshal(o.Value, &on) != nil {
			// Some identity providers send it as text.
			if json.Unmarshal(o.Value, &text) != nil || !strings.EqualFold(text, "true") && !strings.EqualFold(text, "false") {
				return bad("active must be true or false.")
			}
			on = strings.EqualFold(text, "true")
		}
		return auth.ChangeAccount(ctx, tx, id, &on, nil)
	case attribute == "displayname" || attribute == "externalid":
		var text string
		if o.Op != "remove" && json.Unmarshal(o.Value, &text) != nil {
			return bad("%s must be text.", parts[1])
		}
		return k.set(ctx, tx, id, attribute, text)
	}
	return bad("DataWell can't change %q.", o.Path)
}

// references reads entries as {"value": "7"}, as a list of those, or as nothing.
func references(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var list []reference
	if json.Unmarshal(raw, &list) == nil {
		return values(list), nil
	}
	var single reference
	if json.Unmarshal(raw, &single) != nil {
		return nil, bad("The value must be a list of objects with a value.")
	}
	return []string{single.Value}, nil
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request, u auth.User, k *kind) error {
	ctx, id := r.Context(), httpapi.ID(r, "id")
	err := s.Auth.Administer(ctx, u, func(tx pgx.Tx) error {
		builtIn, err := k.lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if k == groups {
			if builtIn != "" {
				return bad("This group is built in and can't be deleted.")
			}
			_, err := tx.Exec(ctx, "DELETE FROM groups WHERE group_id = $1", id)
			return err
		}
		// The history and what they made still name them, so the account stays, turned off.
		if err := auth.ChangeAccount(ctx, tx, id, new(false), new(false)); err != nil {
			return err
		}
		for _, sql := range []string{
			"UPDATE users SET removed = true, password_hash = '' WHERE user_id = $1",
			"DELETE FROM group_members WHERE user_id = $1",
			"DELETE FROM entitlements WHERE user_id = $1",
			"DELETE FROM object_grants WHERE user_id = $1 AND level <> 'IS_OWNER'",
			"DELETE FROM catalog_grants WHERE user_id = $1",
			"DELETE FROM oidc_links WHERE user_id = $1",
		} {
			if _, err := tx.Exec(ctx, sql, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

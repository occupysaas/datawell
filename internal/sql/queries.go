package sql

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
)

// Saved queries. Whoever may read one sees its text. Running it is an ordinary
// statement, as the person who runs it and with their rights to the tables.

const (
	queries  = "queries" // in object_kinds
	canRead  = compatible.IamPermissionLevelCANREAD
	canEdit  = compatible.IamPermissionLevelCANEDIT
	trashFor = "interval '30 days'"
)

var noQuery = httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")

type query struct {
	ID, Name, Description, Text, Warehouse, Catalog, Schema string
	AutoLimit                                               bool
	Tags                                                    []string
	Parameters                                              json.RawMessage
	Owner                                                   int64
	OwnerName, ModifierName                                 string
	Version                                                 int
	Created, Updated                                        time.Time
	Trashed                                                 *time.Time
	Chart                                                   json.RawMessage // of DataWell's page, or nil
	Level                                                   string          // the best that the person who asks has
}

const selectQueries = `SELECT q.query_id, q.name, q.description, q.sql, q.warehouse_id, q.catalog, q.schema, q.auto_limit, q.tags, q.parameters,
	q.owner, coalesce(o.email::text, o.application_id::text, ''), coalesce(m.email::text, m.application_id::text, ''), q.version, q.created_at, q.updated_at, q.trashed_at, q.chart,
	coalesce((SELECT level FROM object_levels WHERE kind = 'queries' AND rank = mine.rank), '')
	FROM queries q JOIN users o ON o.user_id = q.owner JOIN users m ON m.user_id = q.modifier,
	LATERAL (SELECT access_rank($1, 'queries', q.query_id) AS rank) mine WHERE mine.rank > 0 AND `

func readQueries(ctx context.Context, db access.Querier, person int64, where string, args ...any) ([]query, error) {
	rows, err := db.Query(ctx, selectQueries+where, append([]any{person}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[query])
}

// oneQuery returns a query if the person has the level on it. Only those who manage it
// see it in the trash.
func oneQuery(ctx context.Context, db access.Querier, person int64, id string, level access.Level) (query, error) {
	if err := access.Check(ctx, db, person, queries, id, level); err != nil {
		return query{}, err
	}
	found, err := readQueries(ctx, db, person, "q.query_id = $2", id)
	if err != nil {
		return query{}, err
	}
	if len(found) == 0 || found[0].Trashed != nil && found[0].Level != string(manage) {
		return query{}, noQuery
	}
	return found[0], nil
}

// maySQL keeps those out who may not use SQL at all.
func (s *Service) maySQL(do func(http.ResponseWriter, *http.Request, auth.User) error) http.HandlerFunc {
	return s.Auth.Require(func(w http.ResponseWriter, r *http.Request, u auth.User) error {
		ok, err := access.Entitled(r.Context(), s.DB, u.ID, "databricks-sql-access")
		if err == nil && !ok {
			err = httpapi.Fail(http.StatusForbidden, "You may not run SQL. An administrator can allow it for you or your group.")
		}
		if err != nil {
			return err
		}
		return do(w, r, u)
	})
}

func (s *Service) queryRoutes(mux *http.ServeMux) {
	const base, own = "/api/2.0/sql/queries", "/datawell/1/query"
	mux.HandleFunc("GET "+base, s.maySQL(s.listQueries))
	mux.HandleFunc("POST "+base, s.maySQL(s.createQuery))
	mux.HandleFunc("GET "+base+"/{id}", s.maySQL(s.getQuery))
	mux.HandleFunc("PATCH "+base+"/{id}", s.maySQL(s.updateQuery))
	mux.HandleFunc("DELETE "+base+"/{id}", s.maySQL(s.trashQuery))
	mux.HandleFunc("GET "+own, s.maySQL(s.findQueries))
	mux.HandleFunc("POST "+own, s.maySQL(s.newQuery))
	mux.HandleFunc("GET "+own+"/{id}", s.maySQL(s.openQuery))
	mux.HandleFunc("PUT "+own+"/{id}", s.maySQL(s.saveQuery))
	mux.HandleFunc("POST "+own+"/{id}/restore", s.maySQL(s.restoreQuery))
}

// answerQuery is a query as the compatible API shows it. Lists leave out the folder.
func answerQuery(q query, folder bool) map[string]any {
	state := compatible.SqlLifecycleStateACTIVE
	if q.Trashed != nil {
		state = compatible.SqlLifecycleStateTRASHED
	}
	out := map[string]any{
		"id": q.ID, "display_name": q.Name, "description": q.Description, "query_text": q.Text, "warehouse_id": q.Warehouse,
		"catalog": q.Catalog, "schema": q.Schema, "apply_auto_limit": q.AutoLimit, "tags": q.Tags, "parameters": q.Parameters,
		"owner_user_name": q.OwnerName, "last_modifier_user_name": q.ModifierName, "run_as_mode": compatible.SqlRunAsModeVIEWER, "lifecycle_state": state,
		"create_time": q.Created.UTC().Format(time.RFC3339), "update_time": q.Updated.UTC().Format(time.RFC3339),
	}
	if folder {
		out["parent_path"] = "/Users/" + q.OwnerName
	}
	return out
}

func line(text string, most int) bool {
	return utf8.RuneCountInString(text) <= most && !strings.ContainsFunc(text, unicode.IsControl)
}

// intoQuery changes q to what the named fields say. newOwner is empty if they don't name
// another one.
func (f fields) intoQuery(q *query, names []string) (newOwner string, err error) {
	for _, name := range names {
		raw, given := f[name]
		if !given || string(raw) == "null" {
			raw = nil // the mask names it, so it becomes empty
		}
		take := func(into any) {
			if raw != nil && json.Unmarshal(raw, into) != nil {
				err = bad("%s has the wrong type.", name)
			}
		}
		text := func() (v string) { take(&v); return v }
		switch name {
		case "display_name":
			q.Name = strings.TrimSpace(text())
		case "description":
			q.Description = text()
		case "query_text":
			q.Text = text()
		case "warehouse_id":
			q.Warehouse = text()
		case "catalog":
			q.Catalog = text()
		case "schema":
			q.Schema = text()
		case "apply_auto_limit":
			q.AutoLimit = false
			take(&q.AutoLimit)
		case "tags":
			q.Tags = []string{}
			take(&q.Tags)
			if q.Tags == nil {
				q.Tags = []string{}
			}
		case "parameters":
			// Only fields that the contract has are kept.
			list := []compatible.SqlQueryParameter{}
			take(&list)
			if q.Parameters, _ = json.Marshal(list); list == nil {
				q.Parameters = json.RawMessage("[]")
			}
		case "run_as_mode":
			if mode := text(); err == nil && mode != "" && mode != string(compatible.SqlRunAsModeVIEWER) {
				err = bad("run_as_mode must be VIEWER. With OWNER, others would see tables that nobody shared with them.")
			}
		case "owner_user_name":
			newOwner = text()
		case "parent_path", "id": // read elsewhere, or repeated from the address
		default:
			err = bad("DataWell doesn't know %s.", name)
		}
		if err != nil {
			return "", err
		}
	}
	switch {
	case q.Name == "" || !line(q.Name, 255):
		err = bad("display_name must have 1 to 255 characters on one line.")
	case strings.Contains(q.Text+q.Description, "\x00"):
		err = bad("The text can't have the character U+0000.")
	case utf8.RuneCountInString(q.Description) > 10_000:
		err = bad("description can have 10000 characters.")
	case !line(q.Warehouse, 255) || !line(q.Catalog, 255) || !line(q.Schema, 255):
		err = bad("warehouse_id, catalog and schema must have at most 255 characters on one line.")
	case len(q.Tags) > 100 || slices.ContainsFunc(q.Tags, func(tag string) bool { return !line(tag, 255) }):
		err = bad("Use at most 100 tags, each with at most 255 characters on one line.")
	case strings.Contains(string(q.Parameters), `\u0000`):
		err = bad("parameters can't have the character U+0000.")
	}
	return newOwner, err
}

// mayUse refuses a warehouse that the person can't use, so that a query isn't saved with
// one that never works for them.
func mayUse(ctx context.Context, db access.Querier, person int64, warehouse string) error {
	if warehouse == "" {
		return nil
	}
	err := access.Check(ctx, db, person, compute.Warehouses, warehouse, use)
	if e := (*httpapi.Error)(nil); errors.As(err, &e) {
		return bad("There is no warehouse with this warehouse_id, or you may not use it.")
	}
	return err
}

func (s *Service) createQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[struct {
		Query fields `json:"query"`
		// Names can repeat, so there is nothing to resolve.
		AutoResolve bool `json:"auto_resolve_display_name"`
	}](w, r)
	if err != nil {
		return err
	}
	made := query{Tags: []string{}, Parameters: json.RawMessage("[]")}
	names := slices.Sorted(maps.Keys(in.Query))
	if slices.Contains(names, "owner_user_name") {
		return bad("A new query belongs to whoever makes it. Leave out owner_user_name.")
	}
	if _, err := in.Query.intoQuery(&made, names); err != nil {
		return err
	}
	var folder string
	if raw, ok := in.Query["parent_path"]; ok && json.Unmarshal(raw, &folder) != nil {
		return bad("parent_path has the wrong type.")
	}
	if made, err = s.addQuery(r.Context(), u, func(tx pgx.Tx, home string) (query, error) {
		if at := strings.TrimSuffix(strings.TrimPrefix(folder, "/Workspace"), "/"); folder != "" && !strings.EqualFold(at, "/Users/"+home) {
			return made, bad("DataWell keeps saved queries in your own folder only. Leave out parent_path, or use /Users/%s.", home)
		}
		return made, nil
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, answerQuery(made, true))
	return nil
}

// addQuery saves what do returns as a new query, which only its maker can see.
func (s *Service) addQuery(ctx context.Context, u auth.User, do func(tx pgx.Tx, home string) (query, error)) (made query, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		var home string
		if err := tx.QueryRow(ctx, "SELECT coalesce(email::text, application_id::text, '') FROM users WHERE user_id = $1 AND active AND NOT removed FOR SHARE", u.ID).Scan(&home); errors.Is(err, pgx.ErrNoRows) {
			return httpapi.Fail(http.StatusForbidden, "Your account was turned off.")
		} else if err != nil {
			return err
		}
		if made, err = do(tx, home); err != nil {
			return err
		}
		if err := mayUse(ctx, tx, u.ID, made.Warehouse); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO queries (name, description, sql, warehouse_id, catalog, schema, auto_limit, tags, parameters, chart, owner, modifier)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11) RETURNING query_id`, made.Name, made.Description, made.Text, made.Warehouse, made.Catalog, made.Schema,
			made.AutoLimit, made.Tags, made.Parameters, made.Chart, u.ID).Scan(&made.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO objects (kind, id) VALUES ($1, $2)", queries, made.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO object_grants (kind, id, level, user_id) VALUES ($1, $2, $3, $4)", queries, made.ID, string(manage), u.ID); err != nil {
			return err
		}
		made, err = oneQuery(ctx, tx, u.ID, made.ID, canRead)
		return err
	})
	return made, err
}

// newQuery saves what is on the page. A copy also takes over what the page doesn't show,
// such as parameters, but only from the version that the person saw.
func (s *Service) newQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[api.NewSavedQuery](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	made, err := s.addQuery(ctx, u, func(tx pgx.Tx, _ string) (q query, err error) {
		q = query{Tags: []string{}, Parameters: json.RawMessage("[]")}
		if in.CopyOf != nil {
			if q, err = oneQuery(ctx, tx, u.ID, in.CopyOf.Id, canRead); err != nil {
				return q, err
			}
			if q.Version != in.CopyOf.Version {
				return q, changedSince
			}
		}
		q.Name, q.Description, q.Text, q.Warehouse = strings.TrimSpace(in.Name), in.Description, in.Text, in.WarehouseId
		if q.Chart, err = chartOf(in.Chart); err != nil {
			return q, err
		}
		_, err = (fields{}).intoQuery(&q, nil)
		return q, err
	})
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, ownAnswer(made))
	return nil
}

func (s *Service) getQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	found, err := oneQuery(r.Context(), s.DB, u.ID, r.PathValue("id"), canRead)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, answerQuery(found, true))
	return nil
}

func (s *Service) listQueries(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	size := 20
	if text := q.Get("page_size"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			return bad("page_size must be a whole number.")
		}
		if n > 0 {
			size = min(n, perPage)
		}
	}
	// The token is where the page before ended, and works after that query was deleted too.
	var after time.Time
	id := ""
	if token := q.Get("page_token"); token != "" {
		at, rest, ok := strings.Cut(token, "_")
		micros, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || micros < 0 || micros > 253_402_300_799_999_999 || !line(rest, 100) { // until the year 9999
			return bad("page_token isn't from an answer of this operation.")
		}
		after, id = time.UnixMicro(micros), rest
	}
	found, err := readQueries(r.Context(), s.DB, u.ID, `q.trashed_at IS NULL AND (q.created_at, q.query_id) > ($2, $3)
		ORDER BY q.created_at, q.query_id LIMIT $4`, after, id, size+1)
	if err != nil {
		return err
	}
	out := map[string]any{}
	if len(found) > size {
		found = found[:size]
		out["next_page_token"] = strconv.FormatInt(found[size-1].Created.UnixMicro(), 10) + "_" + found[size-1].ID
	}
	all := make([]any, len(found))
	for i, one := range found {
		all[i] = answerQuery(one, false)
	}
	out["results"] = all
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// changeQuery lets do change a query while nobody else does, and nobody loses the right to.
func (s *Service) changeQuery(ctx context.Context, u auth.User, id string, level access.Level, do func(tx pgx.Tx, q query) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind = $1 AND id = $2 FOR UPDATE", queries, id); err != nil {
			return err
		}
		q, err := oneQuery(ctx, tx, u.ID, id, level)
		if err != nil {
			return err
		}
		return do(tx, q)
	})
}

var inTrash = &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "This query is in the trash. Take it back first."}

func writeQuery(ctx context.Context, tx pgx.Tx, person int64, q query) error {
	_, err := tx.Exec(ctx, `UPDATE queries SET name = $2, description = $3, sql = $4, warehouse_id = $5, catalog = $6, schema = $7, auto_limit = $8, tags = $9,
		parameters = $10, owner = $11, modifier = $12, chart = $13, version = version + 1, updated_at = now() WHERE query_id = $1`,
		q.ID, q.Name, q.Description, q.Text, q.Warehouse, q.Catalog, q.Schema, q.AutoLimit, q.Tags, q.Parameters, q.Owner, person, q.Chart)
	return err
}

// changed lists the fields that the mask names.
func changed(mask string, given fields) ([]string, error) {
	var names []string
	for name := range strings.SplitSeq(mask, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, bad("update_mask must name the fields to change, such as display_name,query_text.")
	}
	if slices.Contains(names, "*") {
		names = slices.Sorted(maps.Keys(given))
	}
	if slices.Contains(names, "parent_path") || slices.Contains(names, "id") {
		return nil, bad("id and parent_path can't change.")
	}
	slices.Sort(names)
	return slices.Compact(names), nil // naming one often would only take time
}

func (s *Service) updateQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[struct {
		Query       fields `json:"query"`
		Mask        string `json:"update_mask"`
		AutoResolve bool   `json:"auto_resolve_display_name"`
	}](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out query
	if err := s.changeQuery(ctx, u, r.PathValue("id"), canEdit, func(tx pgx.Tx, q query) error {
		if q.Trashed != nil {
			return inTrash
		}
		names, err := changed(in.Mask, in.Query) // now, so that a stranger only hears that there is no such query
		if err != nil {
			return err
		}
		before := q.Warehouse
		owner, err := in.Query.intoQuery(&q, names)
		if err != nil {
			return err
		}
		if q.Warehouse != before {
			if err := mayUse(ctx, tx, u.ID, q.Warehouse); err != nil {
				return err
			}
		}
		if owner != "" && !strings.EqualFold(owner, q.OwnerName) {
			if q.Level != string(manage) {
				return httpapi.Fail(http.StatusForbidden, "Only those who can manage a query may give it another owner.")
			}
			err := tx.QueryRow(ctx, "SELECT user_id FROM users WHERE (email_matches(email, $1) OR application_id::text = lower($1)) AND active AND NOT removed FOR SHARE", owner).Scan(&q.Owner)
			if errors.Is(err, pgx.ErrNoRows) {
				return bad("The person in owner_user_name doesn't exist, or their account is turned off.")
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO object_grants (kind, id, level, user_id) VALUES ($1, $2, $3, $4)
				ON CONFLICT (kind, id, user_id, group_id) DO UPDATE SET level = excluded.level`, queries, q.ID, string(manage), q.Owner); err != nil {
				return err
			}
		}
		if err := writeQuery(ctx, tx, u.ID, q); err != nil {
			return err
		}
		out, err = oneQuery(ctx, tx, u.ID, q.ID, canRead)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, answerQuery(out, true))
	return nil
}

// trashQuery deletes a query, which can be taken back for a while.
func (s *Service) trashQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	if err := s.changeQuery(ctx, u, r.PathValue("id"), manage, func(tx pgx.Tx, q query) error {
		_, err := tx.Exec(ctx, "UPDATE queries SET trashed_at = now() WHERE query_id = $1 AND trashed_at IS NULL", q.ID)
		return err
	}); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) restoreQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	ctx := r.Context()
	if err := s.changeQuery(ctx, u, r.PathValue("id"), manage, func(tx pgx.Tx, q query) error {
		_, err := tx.Exec(ctx, "UPDATE queries SET trashed_at = NULL WHERE query_id = $1", q.ID)
		return err
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

var changedSince = httpapi.Fail(http.StatusConflict, "Someone changed this query since you opened it.")

// ownAnswer is a query as DataWell's page needs it.
func ownAnswer(q query) api.SavedQuery {
	var parameters []json.RawMessage
	_ = json.Unmarshal(q.Parameters, &parameters)
	var chart *api.QueryChart
	_ = json.Unmarshal(q.Chart, &chart) // null, or what saveQuery wrote
	return api.SavedQuery{
		Chart: chart,
		Id:    q.ID, Name: q.Name, Description: q.Description, Text: q.Text, WarehouseId: q.Warehouse, Owner: q.OwnerName, ChangedBy: q.ModifierName,
		UpdatedAt: q.Updated, TrashedAt: q.Trashed, Version: q.Version, Level: api.SavedQueryLevel(q.Level), HasParameters: len(parameters) > 0,
	}
}

// findQueries lists someone's own queries, those of others that they may see, or the trash.
func (s *Service) findQueries(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	start, size, err := httpapi.Page(q, 25, perPage)
	if err != nil {
		return err
	}
	where := map[string]string{
		"mine":   "q.owner = $1 AND q.trashed_at IS NULL",
		"shared": "q.owner <> $1 AND q.trashed_at IS NULL",
		"trash":  "q.trashed_at IS NOT NULL AND mine.rank = (SELECT rank FROM object_levels WHERE kind = 'queries' AND level = 'CAN_MANAGE')",
	}[q.Get("scope")]
	if where == "" {
		return bad("scope must be mine, shared or trash.")
	}
	ctx, find := r.Context(), q.Get("query")
	where += " AND strpos(lower(q.name), lower($2)) > 0"
	out := api.SavedQueriesPage{StartAt: start, MaxResults: size, Values: []api.SavedQuery{}}
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM ("+selectQueries+where+") all_of_them", u.ID, find).Scan(&out.Total); err != nil {
		return err
	}
	found, err := readQueries(ctx, s.DB, u.ID, where+" ORDER BY q.updated_at DESC, q.query_id OFFSET $3 LIMIT $4", find, start, size)
	if err != nil {
		return err
	}
	for _, one := range found {
		one.Text = "" // a page of them could be large
		out.Values = append(out.Values, ownAnswer(one))
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) openQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	found, err := oneQuery(r.Context(), s.DB, u.ID, r.PathValue("id"), canRead)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, ownAnswer(found))
	return nil
}

// chartOf checks a chart. Its columns are names in a result, which can be anything.
func chartOf(c *api.QueryChart) (json.RawMessage, error) {
	if c == nil {
		return nil, nil
	}
	names := append([]string{c.X}, c.Y...)
	switch {
	case c.Kind != "bar" && c.Kind != "line":
		return nil, bad("The kind of a chart must be bar or line.")
	case len(c.Y) == 0 || len(c.Y) > 5:
		return nil, bad("A chart has 1 to 5 columns of values.")
	case len(slices.Compact(slices.Sorted(slices.Values(c.Y)))) != len(c.Y):
		return nil, bad("A chart can have each column of values once.")
	case slices.ContainsFunc(names, func(name string) bool {
		return name == "" || utf8.RuneCountInString(name) > 1000 || strings.Contains(name, "\x00")
	}):
		return nil, bad("A column in a chart has a name that can't be saved.")
	}
	return json.Marshal(c)
}

// saveQuery saves over the version that the person saw, and no other.
func (s *Service) saveQuery(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[api.SavedQueryChange](w, r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out query
	if err := s.changeQuery(ctx, u, r.PathValue("id"), canEdit, func(tx pgx.Tx, q query) error {
		if q.Trashed != nil {
			return inTrash
		}
		if q.Version != in.Version {
			return changedSince
		}
		if in.WarehouseId != q.Warehouse {
			if err := mayUse(ctx, tx, u.ID, in.WarehouseId); err != nil {
				return err
			}
		}
		q.Name, q.Description, q.Text, q.Warehouse = strings.TrimSpace(in.Name), in.Description, in.Text, in.WarehouseId
		if q.Chart, err = chartOf(in.Chart); err != nil {
			return err
		}
		if _, err := (fields{}).intoQuery(&q, nil); err != nil {
			return err
		}
		if err := writeQuery(ctx, tx, u.ID, q); err != nil {
			return err
		}
		out, err = oneQuery(ctx, tx, u.ID, q.ID, canRead)
		return err
	}); err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, ownAnswer(out))
	return nil
}

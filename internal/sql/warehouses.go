package sql

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/occupysaas/datawell/internal/access"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/audit"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
)

const (
	use     = compatible.IamPermissionLevelCANUSE
	manage  = compatible.IamPermissionLevelCANMANAGE
	perPage = 100
)

// The names that programs know, and what the runner has.
var sizes = map[string]string{"2X-Small": "small", "X-Small": "small", "Small": "small", "Medium": "medium", "Large": "large"}

type warehouse struct {
	ID, Name, Asked, Type string
	IdleMinutes           *int
	Tags                  json.RawMessage
	Creator               string
}

const selectWarehouses = `SELECT w.warehouse_id, w.name, w.asked_size, w.type, w.idle_minutes, w.tags, coalesce(u.email::text, u.application_id::text, '')
	FROM warehouses w LEFT JOIN users u ON u.user_id = w.creator WHERE `

func read(ctx context.Context, db access.Querier, where string, args ...any) ([]warehouse, error) {
	rows, err := db.Query(ctx, selectWarehouses+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[warehouse])
}

// one returns a warehouse if the person has the level on it.
func one(ctx context.Context, db access.Querier, person int64, id string, level access.Level) (warehouse, error) {
	if err := access.Check(ctx, db, person, compute.Warehouses, id, level); err != nil {
		return warehouse{}, err
	}
	found, err := read(ctx, db, "w.warehouse_id = $1", id)
	if err == nil && len(found) == 0 { // deleted since
		err = httpapi.Fail(http.StatusNotFound, "There is no such object, or you may not see it.")
	}
	if err != nil {
		return warehouse{}, err
	}
	return found[0], nil
}

func (s *Service) answer(w warehouse, own map[string]compatible.ComputeState) map[string]any {
	minutes := s.Compute.IdleMinutes
	if w.IdleMinutes != nil {
		minutes = *w.IdleMinutes
	}
	state, running, health := compatible.SqlStateSTOPPED, 0, map[string]any{"status": "HEALTHY"}
	switch own[w.ID] {
	case compatible.ComputeStateRUNNING:
		state, running = compatible.SqlStateRUNNING, 1
	case compatible.ComputeStatePENDING:
		state = compatible.SqlStateSTARTING
	case compatible.ComputeStateUNKNOWN:
		state, health = compatible.SqlStateSTARTING, map[string]any{"status": "FAILED", "message": "The program that runs code doesn't answer."}
	}
	return map[string]any{
		"id": w.ID, "name": w.Name, "cluster_size": w.Asked, "auto_stop_mins": minutes, "creator_name": w.Creator, "state": state, "health": health,
		"num_clusters": running, "min_num_clusters": 1, "max_num_clusters": 1, "warehouse_type": w.Type, "tags": map[string]any{"custom_tags": w.Tags},
		"enable_photon": false, "enable_serverless_compute": false, "channel": map[string]any{"name": "CHANNEL_NAME_CURRENT"},
	}
}

func (s *Service) getWarehouse(w http.ResponseWriter, r *http.Request, u auth.User) error {
	found, err := one(r.Context(), s.DB, u.ID, r.PathValue("id"), use)
	if err != nil {
		return err
	}
	own, err := s.Compute.Own(r.Context(), u.ID)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, s.answer(found, own))
	return nil
}

func (s *Service) listWarehouses(w http.ResponseWriter, r *http.Request, u auth.User) error {
	q := r.URL.Query()
	size := perPage
	if text := q.Get("page_size"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			return bad("page_size must be a whole number.")
		}
		if n > 0 {
			size = min(n, perPage)
		}
	}
	if id := q.Get("run_as_user_id"); id != "" && id != "0" {
		return bad("DataWell doesn't support run_as_user_id.")
	}
	// A page starts after the warehouse that its token names.
	found, err := read(r.Context(), s.DB, `access_rank($1, 'warehouses', w.warehouse_id) > 0
		AND ($2 = '' OR (lower(w.name), w.warehouse_id) > (SELECT lower(name), warehouse_id FROM warehouses WHERE warehouse_id = $2))
		ORDER BY lower(w.name), w.warehouse_id LIMIT $3`, u.ID, q.Get("page_token"), size+1)
	if err != nil {
		return err
	}
	next := ""
	if len(found) > size {
		found = found[:size]
		next = found[size-1].ID
	}
	own, err := s.Compute.Own(r.Context(), u.ID)
	if err != nil {
		return err
	}
	all := make([]any, len(found))
	for i, one := range found {
		all[i] = s.answer(one, own)
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"warehouses": all, "next_page_token": next})
	return nil
}

type fields map[string]json.RawMessage

// into changes w to what was asked for. What DataWell can't do is refused, so that
// nobody believes that a setting works.
func (f fields) into(w *warehouse) error {
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range f {
			if !yield(name) {
				return
			}
		}
	}) {
		raw := f[name]
		if string(raw) == "null" {
			continue
		}
		var err error
		text := func() (v string) { err = json.Unmarshal(raw, &v); return v }
		number := func() (v int) { err = json.Unmarshal(raw, &v); return v }
		flag := func() (v bool) { err = json.Unmarshal(raw, &v); return v }
		wrong := error(nil)
		switch name {
		case "id": // some programs repeat it from the address
		case "name":
			w.Name = strings.TrimSpace(text())
		case "cluster_size":
			if w.Asked = text(); err == nil && sizes[w.Asked] == "" {
				wrong = bad("cluster_size must be 2X-Small, X-Small, Small, Medium or Large. DataWell runs a warehouse on one machine.")
			}
		case "auto_stop_mins":
			minutes := number()
			if w.IdleMinutes = &minutes; err == nil && !compute.ValidIdle(minutes) {
				wrong = bad("auto_stop_mins must be between 10 and 43200, or 0 for never.")
			}
		case "warehouse_type":
			switch kind := text(); kind {
			case "", "TYPE_UNSPECIFIED":
			case "CLASSIC", "PRO":
				w.Type = kind
			default:
				wrong = bad("warehouse_type must be PRO or CLASSIC. They are the same in DataWell.")
			}
		case "min_num_clusters", "max_num_clusters":
			if n := number(); n > 1 {
				wrong = bad("DataWell doesn't share the work of one person between machines. Leave out %s, or use 1.", name)
			}
		case "enable_photon", "enable_serverless_compute":
			if flag() {
				wrong = bad("DataWell doesn't have what %s turns on. Leave it out, or use false.", name)
			}
		case "channel":
			var channel struct {
				Name    string `json:"name"`
				Version string `json:"dbsql_version"`
			}
			if err = json.Unmarshal(raw, &channel); err == nil && (channel.Version != "" || channel.Name != "" && channel.Name != "CHANNEL_NAME_CURRENT") {
				wrong = bad("DataWell has one version. Leave out channel, or use CHANNEL_NAME_CURRENT.")
			}
		case "tags":
			var tags struct {
				Custom []struct {
					Key   string `json:"key"`
					Value string `json:"value"`
				} `json:"custom_tags"`
			}
			if err = json.Unmarshal(raw, &tags); err == nil {
				if len(tags.Custom) > 45 {
					wrong = bad("A warehouse can have 45 tags.")
				}
				w.Tags, _ = json.Marshal(tags.Custom)
				if len(tags.Custom) == 0 {
					w.Tags = json.RawMessage("[]")
				}
			}
		default:
			if !slices.Contains([]string{`""`, "0", "false", `"POLICY_UNSPECIFIED"`}, string(raw)) {
				wrong = bad("DataWell doesn't support %s.", name)
			}
		}
		if err != nil {
			return bad("%s has the wrong type.", name)
		}
		if wrong != nil {
			return wrong
		}
	}
	if w.Name == "" || utf8.RuneCountInString(w.Name) > 100 || strings.ContainsAny(w.Name, "\r\n\x00") {
		return bad("Give the warehouse a name of at most 100 characters, on one line.")
	}
	if w.Asked == "" {
		return bad("cluster_size is required.")
	}
	return nil
}

func taken(err error) error {
	if e := (*pgconn.PgError)(nil); errors.As(err, &e) && e.ConstraintName == "warehouses_name" {
		return httpapi.Fail(http.StatusConflict, "There is already a warehouse with this name.")
	}
	return err
}

func (s *Service) createWarehouse(w http.ResponseWriter, r *http.Request, u auth.User) error {
	administrator := func(ctx context.Context, db access.Querier) error {
		var ok bool // as it is now
		err := db.QueryRow(ctx, "SELECT administrator FROM users WHERE user_id = $1 AND active", u.ID).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !ok {
			return httpapi.Fail(http.StatusForbidden, "Only an administrator can make a warehouse.")
		}
		return err
	}
	if err := administrator(r.Context(), s.DB); err != nil {
		return err
	}
	in, err := httpapi.Read[fields](w, r)
	if err != nil {
		return err
	}
	made := warehouse{Type: "PRO", Tags: json.RawMessage("[]")}
	if err := in.into(&made); err != nil {
		return err
	}
	if err := pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(r.Context(), tx, u.ID, "api"); err != nil {
			return err
		}
		if err := administrator(r.Context(), tx); err != nil {
			return err
		}
		if err := tx.QueryRow(r.Context(), `INSERT INTO warehouses (warehouse_id, name, asked_size, size, type, idle_minutes, tags, creator)
			VALUES (left(replace(gen_random_uuid()::text, '-', ''), 16), $1, $2, $3, $4, $5, $6, $7) RETURNING warehouse_id`,
			made.Name, made.Asked, sizes[made.Asked], made.Type, made.IdleMinutes, made.Tags, u.ID).Scan(&made.ID); err != nil {
			return taken(err)
		}
		if _, err := tx.Exec(r.Context(), "INSERT INTO objects (kind, id) VALUES ($1, $2)", compute.Warehouses, made.ID); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), "INSERT INTO object_grants (kind, id, level, user_id) VALUES ($1, $2, $3, $4)", compute.Warehouses, made.ID, string(manage), u.ID)
		return err
	}); err != nil {
		return err
	}
	// Programs expect a new one to start by itself.
	if s.Compute.Runner != nil {
		if _, err := s.Compute.Open(r.Context(), u.ID, made.ID); err != nil {
			slog.Error("a new SQL warehouse didn't start", "warehouse", made.ID, "error", err)
		}
	}
	httpapi.JSON(w, http.StatusOK, compatible.SqlCreateWarehouseResponse{Id: &made.ID})
	return nil
}

// change lets do change a warehouse while nobody loses the right to.
func (s *Service) change(ctx context.Context, u auth.User, id string, do func(tx pgx.Tx, w warehouse) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := audit.Record(ctx, tx, u.ID, "api"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT FROM objects WHERE kind = $1 AND id = $2 FOR UPDATE", compute.Warehouses, id); err != nil {
			return err
		}
		w, err := one(ctx, tx, u.ID, id, manage)
		if err != nil {
			return err
		}
		return do(tx, w)
	})
}

// editWarehouse changes what the request names. A new size counts when an environment
// starts the next time.
func (s *Service) editWarehouse(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id := r.PathValue("id")
	if _, err := one(r.Context(), s.DB, u.ID, id, manage); err != nil {
		return err
	}
	in, err := httpapi.Read[fields](w, r)
	if err != nil {
		return err
	}
	if err := s.change(r.Context(), u, id, func(tx pgx.Tx, now warehouse) error {
		if err := in.into(&now); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "UPDATE warehouses SET name = $2, asked_size = $3, size = $4, type = $5, idle_minutes = $6, tags = $7 WHERE warehouse_id = $1",
			id, now.Name, now.Asked, sizes[now.Asked], now.Type, now.IdleMinutes, now.Tags); err != nil {
			return taken(err)
		}
		_, err := tx.Exec(r.Context(), "UPDATE clusters SET name = $2, idle_minutes = $3 WHERE warehouse_id = $1", id, now.Name, now.IdleMinutes)
		return err
	}); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) deleteWarehouse(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id := r.PathValue("id")
	var behind []string
	if err := s.change(r.Context(), u, id, func(tx pgx.Tx, _ warehouse) error {
		rows, err := tx.Query(r.Context(), "SELECT cluster_id FROM clusters WHERE warehouse_id = $1", id)
		if err != nil {
			return err
		}
		if behind, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "DELETE FROM warehouses WHERE warehouse_id = $1", id); err != nil {
			return err
		}
		_, err = tx.Exec(r.Context(), "DELETE FROM objects WHERE kind = $1 AND id = $2", compute.Warehouses, id)
		return err
	}); err != nil {
		return err
	}
	// One that starts just now has no row any more, so Tidy stops it.
	if err := s.Compute.Close(r.Context(), u.ID, behind); err != nil {
		return err
	}
	return done(w)
}

func (s *Service) startWarehouse(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if _, err := s.Compute.Open(r.Context(), u.ID, r.PathValue("id")); err != nil {
		return err
	}
	return done(w)
}

// stopWarehouse stops someone's own environment, or everyone's for whoever manages it.
func (s *Service) stopWarehouse(w http.ResponseWriter, r *http.Request, u auth.User) error {
	id, whose := r.PathValue("id"), u.ID
	if _, err := one(r.Context(), s.DB, u.ID, id, use); err != nil {
		return err
	}
	if _, err := one(r.Context(), s.DB, u.ID, id, manage); err == nil {
		whose = 0
	} else if refused := (*httpapi.Error)(nil); !errors.As(err, &refused) {
		return err
	}
	ids, err := s.Compute.Behind(r.Context(), id, whose)
	if err != nil {
		return err
	}
	if err := s.Compute.Close(r.Context(), u.ID, ids); err != nil {
		return err
	}
	return done(w)
}

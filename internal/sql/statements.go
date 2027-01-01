package sql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/auth"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/httpapi"
	"github.com/occupysaas/datawell/internal/spark"
)

const (
	atOnce         = 10 // statements of one person
	mostParameters = 255
	usualWait      = 10 * time.Second
)

// request is what someone wants to run.
type request struct {
	Statement   string                                     `json:"statement"`
	Warehouse   string                                     `json:"warehouse_id"`
	Catalog     string                                     `json:"catalog"`
	Schema      string                                     `json:"schema"`
	Parameters  []compatible.SqlStatementParameterListItem `json:"parameters"`
	RowLimit    int64                                      `json:"row_limit"`
	ByteLimit   int64                                      `json:"byte_limit"`
	Disposition string                                     `json:"disposition"`
	Format      string                                     `json:"format"`
	WaitTimeout string                                     `json:"wait_timeout"`
	OnTimeout   string                                     `json:"on_wait_timeout"`
	Tags        []json.RawMessage                          `json:"query_tags"`
}

var parameterName = regexp.MustCompile(`^[\pL_][\pL\pN_]*$`)

// read checks a request, and says how long to wait for the result.
func (in *request) read() (wait time.Duration, err error) {
	switch {
	case strings.TrimSpace(in.Statement) == "":
		return 0, bad("statement is required.")
	case strings.ContainsRune(in.Statement+in.Catalog+in.Schema, 0):
		return 0, bad("A statement can't have a zero byte in it.")
	case in.Warehouse == "":
		return 0, bad("warehouse_id is required.")
	case in.Disposition != "" && in.Disposition != "INLINE":
		return 0, bad("DataWell doesn't support the disposition %s. Use INLINE.", in.Disposition)
	case in.Format != "" && in.Format != "JSON_ARRAY":
		return 0, bad("DataWell doesn't support the format %s. Use JSON_ARRAY.", in.Format)
	case in.RowLimit < 0 || in.RowLimit >= math.MaxInt32:
		return 0, bad("row_limit must be between 1 and %d.", math.MaxInt32-1)
	case in.ByteLimit < 0:
		return 0, bad("byte_limit can't be negative.")
	case len(in.Tags) > 0:
		return 0, bad("DataWell doesn't support query_tags.")
	case len(in.Parameters) > mostParameters:
		return 0, bad("A statement can have %d parameters.", mostParameters)
	case in.OnTimeout != "" && in.OnTimeout != "CONTINUE" && in.OnTimeout != "CANCEL":
		return 0, bad("on_wait_timeout must be CONTINUE or CANCEL.")
	}
	seen := map[string]bool{}
	for _, p := range in.Parameters {
		// Spark doesn't tell :Name and :name apart.
		if name := strings.ToLower(p.Name); !parameterName.MatchString(p.Name) || seen[name] {
			return 0, bad("Each parameter needs a name of its own, of letters, digits and underscores.")
		} else {
			seen[name] = true
		}
	}
	wait = usualWait
	if in.WaitTimeout != "" {
		seconds, err := strconv.Atoi(strings.TrimSuffix(in.WaitTimeout, "s"))
		if err != nil || !strings.HasSuffix(in.WaitTimeout, "s") || seconds != 0 && (seconds < 5 || seconds > 50) {
			return 0, bad("wait_timeout must be 0s, or between 5s and 50s.")
		}
		wait = time.Duration(seconds) * time.Second
	}
	if wait == 0 && in.OnTimeout == "CANCEL" {
		return 0, bad("on_wait_timeout can't be CANCEL if wait_timeout is 0s.")
	}
	return wait, nil
}

func (s *Service) execute(w http.ResponseWriter, r *http.Request, u auth.User) error {
	in, err := httpapi.Read[request](w, r)
	if err != nil {
		return err
	}
	wait, err := in.read()
	if err != nil {
		return err
	}
	if s.Compute.Runner == nil {
		return bad("Running code isn't set up on this server.")
	}
	var id string
	var stops int
	if err := pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
		if err := compute.MayQuery(r.Context(), tx, u.ID, in.Warehouse); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock(hashtextextended('statements of ' || $1::bigint, 0))", u.ID); err != nil {
			return err
		}
		var running int
		if err := tx.QueryRow(r.Context(), "SELECT count(*) FROM statements WHERE person = $1 AND finished_at IS NULL AND NOT job", u.ID).Scan(&running); err != nil {
			return err
		}
		if running >= atOnce {
			return &httpapi.Error{Status: http.StatusTooManyRequests, Code: "RESOURCE_EXHAUSTED", Message: fmt.Sprintf("You already have %d statements that run or wait. Let one end first, or cancel it.", atOnce)}
		}
		if _, stops, err = compute.Stops(r.Context(), tx, u.ID, in.Warehouse); err != nil {
			return err
		}
		return tx.QueryRow(r.Context(), "INSERT INTO statements (person, warehouse_id, sql) VALUES ($1, $2, $3) RETURNING statement_id", u.ID, in.Warehouse, in.Statement).Scan(&id)
	}); err != nil {
		return err
	}
	// It goes on after this request.
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		s.work(context.WithoutCancel(r.Context()), id, u.ID, stops, in)
	}()
	if wait > 0 {
		select {
		case <-ended:
		case <-r.Context().Done():
			return nil
		case <-time.After(wait):
			if in.OnTimeout == "CANCEL" {
				if err := s.end(r.Context(), id, u.ID); err != nil {
					return err
				}
			}
		}
	}
	return s.tell(w, r, u, id)
}

// statement is a row.
type statement struct {
	ID, State, Code, Error, SQLState string
	Columns                          json.RawMessage
	Rows, Bytes                      int64
	Chunks                           int
	Truncated                        bool
	Gone                             bool // its rows were deleted
}

// find returns a statement of this person. For anyone else it doesn't exist.
func (s *Service) find(ctx context.Context, person int64, id string) (statement, error) {
	rows, err := s.DB.Query(ctx, `SELECT statement_id, state, error_code, error, sql_state, columns, row_count, byte_count, chunk_count, truncated,
		chunk_count > 0 AND NOT EXISTS (SELECT FROM statement_chunks c WHERE c.statement_id = s.statement_id)
		FROM statements s WHERE statement_id = $1 AND person = $2 AND NOT job`, id, person)
	if err != nil {
		return statement{}, err
	}
	found, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[statement])
	if errors.Is(err, pgx.ErrNoRows) {
		err = httpapi.Fail(http.StatusNotFound, "There is no such statement, or someone else ran it.")
	}
	return found, err
}

func link(id string, chunk int) string {
	return "/api/2.0/sql/statements/" + id + "/result/chunks/" + strconv.Itoa(chunk)
}

// result reads one chunk of a result.
func (s *Service) result(ctx context.Context, st statement, chunk int) (map[string]any, error) {
	if st.Chunks == 0 && chunk == 0 {
		return map[string]any{"chunk_index": 0, "row_offset": 0, "row_count": 0, "data_array": []any{}}, nil
	}
	if chunk >= st.Chunks {
		return nil, httpapi.Fail(http.StatusNotFound, "The result has no such chunk.")
	}
	var offset, count int64
	var data []byte
	err := s.DB.QueryRow(ctx, "SELECT row_offset, row_count, data FROM statement_chunks WHERE statement_id = $1 AND chunk = $2", st.ID, chunk).Scan(&offset, &count, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpapi.Fail(http.StatusNotFound, "The result was deleted.")
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{"chunk_index": chunk, "row_offset": offset, "row_count": count, "byte_count": len(data), "data_array": json.RawMessage(data)}
	if chunk+1 < st.Chunks {
		out["next_chunk_index"], out["next_chunk_internal_link"] = chunk+1, link(st.ID, chunk+1)
	}
	return out, nil
}

// tell answers with the state of a statement, and with the start of its result.
func (s *Service) tell(w http.ResponseWriter, r *http.Request, u auth.User, id string) error {
	st, err := s.find(r.Context(), u.ID, id)
	if err != nil {
		return err
	}
	status := map[string]any{"state": st.State}
	out := map[string]any{"statement_id": id, "status": status}
	if st.SQLState != "" {
		status["sql_state"] = st.SQLState
	}
	if st.State == "FAILED" {
		status["error"] = map[string]any{"error_code": st.Code, "message": st.Error}
	}
	if st.State == "SUCCEEDED" {
		if st.Gone {
			status["state"] = compatible.SqlStatementStateCLOSED
		}
		chunks := []any{}
		if !st.Gone {
			rows, err := s.DB.Query(r.Context(), "SELECT chunk, row_offset, row_count, length(data) FROM statement_chunks WHERE statement_id = $1 ORDER BY chunk", id)
			if err != nil {
				return err
			}
			var chunk, bytes int
			var offset, count int64
			if _, err := pgx.ForEachRow(rows, []any{&chunk, &offset, &count, &bytes}, func() error {
				chunks = append(chunks, map[string]any{"chunk_index": chunk, "row_offset": offset, "row_count": count, "byte_count": bytes})
				return nil
			}); err != nil {
				return err
			}
			if out["result"], err = s.result(r.Context(), st, 0); err != nil {
				return err
			}
		}
		columns := []json.RawMessage{}
		if err := json.Unmarshal(st.Columns, &columns); err != nil {
			return err
		}
		out["manifest"] = map[string]any{
			"format": "JSON_ARRAY", "schema": map[string]any{"column_count": len(columns), "columns": columns}, "truncated": st.Truncated,
			"total_row_count": st.Rows, "total_byte_count": st.Bytes, "total_chunk_count": st.Chunks, "chunks": chunks,
		}
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, u auth.User) error {
	return s.tell(w, r, u, r.PathValue("id"))
}

func (s *Service) chunk(w http.ResponseWriter, r *http.Request, u auth.User) error {
	st, err := s.find(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	if st.State != "SUCCEEDED" {
		return &httpapi.Error{Status: http.StatusBadRequest, Code: "INVALID_STATE", Message: "The statement is " + st.State + ", so it has no result."}
	}
	chunk, err := strconv.Atoi(r.PathValue("chunk"))
	if err != nil || chunk < 0 {
		return bad("chunk_index must be a whole number.")
	}
	out, err := s.result(r.Context(), st, chunk)
	if err != nil {
		return err
	}
	httpapi.JSON(w, http.StatusOK, out)
	return nil
}

// end cancels a statement unless it has ended. The server that runs it sees that and
// stops the work.
func (s *Service) end(ctx context.Context, id string, person int64) error {
	_, err := s.DB.Exec(ctx, "UPDATE statements SET state = 'CANCELED', finished_at = now() WHERE statement_id = $1 AND person = $2 AND finished_at IS NULL", id, person)
	return err
}

func (s *Service) cancel(w http.ResponseWriter, r *http.Request, u auth.User) error {
	if _, err := s.find(r.Context(), u.ID, r.PathValue("id")); err != nil {
		return err
	}
	if err := s.end(r.Context(), r.PathValue("id"), u.ID); err != nil {
		return err
	}
	return done(w)
}

// describe writes the columns as the compatible API does.
func describe(columns []spark.Column) ([]byte, error) {
	all := make([]map[string]any, len(columns))
	for i, c := range columns {
		one := map[string]any{"name": c.Name, "position": i, "type_text": c.Text}
		if c.Type != "VARIANT" { // which the client library doesn't know
			one["type_name"] = c.Type
		}
		if c.Precision != nil && c.Scale != nil {
			one["type_precision"], one["type_scale"] = *c.Precision, *c.Scale
		}
		all[i] = one
	}
	return json.Marshal(all)
}

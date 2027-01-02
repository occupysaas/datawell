package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/occupysaas/datawell/internal/api/compatible"
	"github.com/occupysaas/datawell/internal/compute"
	"github.com/occupysaas/datawell/internal/runner"
	"github.com/occupysaas/datawell/internal/spark/connect"
	"github.com/occupysaas/datawell/internal/sql"
	"github.com/occupysaas/datawell/internal/store/storetest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const sqlPath = "/api/2.0/sql/"

// pretendSpark is in every environment of a pretendRunner. It knows a few statements:
// "rows N" gives N rows, "hang" runs until it is stopped, "fail" fails, "env" gives the
// environment, "long" gives more than fits, and "nonsense" isn't a result at all.
type pretendSpark struct {
	connect.UnimplementedSparkConnectServiceServer
	environment string
	hanging     chan struct{}
	mu          sync.Mutex
	stops       map[string]chan struct{}
}

// Dial starts a Spark for each connection.
func (p *pretendRunner) Dial(ctx context.Context, id string) (net.Conn, error) {
	p.mu.Lock()
	_, ok := p.env[id]
	p.mu.Unlock()
	if !ok {
		return nil, runner.ErrMissing
	}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	connect.RegisterSparkConnectServiceServer(server, &pretendSpark{environment: id, hanging: p.hanging, stops: map[string]chan struct{}{}})
	go func() { _ = server.Serve(listener) }()
	return listener.DialContext(ctx)
}

func (p *pretendRunner) Notebook(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("this runner has no notebooks")
}

func (p *pretendSpark) Config(context.Context, *connect.ConfigRequest) (*connect.ConfigResponse, error) {
	return &connect.ConfigResponse{}, nil
}

func (p *pretendSpark) ReleaseSession(context.Context, *connect.ReleaseSessionRequest) (*connect.ReleaseSessionResponse, error) {
	return &connect.ReleaseSessionResponse{}, nil
}

func (p *pretendSpark) AnalyzePlan(context.Context, *connect.AnalyzePlanRequest) (*connect.AnalyzePlanResponse, error) {
	text := &connect.DataType{Kind: &connect.DataType_String_{String_: &connect.DataType_String{}}}
	return &connect.AnalyzePlanResponse{Result: &connect.AnalyzePlanResponse_Schema_{Schema: &connect.AnalyzePlanResponse_Schema{
		Schema: &connect.DataType{Kind: &connect.DataType_Struct_{Struct: &connect.DataType_Struct{Fields: []*connect.DataType_StructField{{Name: "a\"b", DataType: text}}}}},
	}}}, nil
}

func (p *pretendSpark) stop(operation string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stops[operation] == nil {
		p.stops[operation] = make(chan struct{}, 1000)
	}
	return p.stops[operation]
}

func (p *pretendSpark) Interrupt(_ context.Context, in *connect.InterruptRequest) (*connect.InterruptResponse, error) {
	p.stop(in.GetOperationId()) <- struct{}{}
	return &connect.InterruptResponse{}, nil
}

func (p *pretendSpark) ExecutePlan(in *connect.ExecutePlanRequest, out connect.SparkConnectService_ExecutePlanServer) error {
	if c := in.GetPlan().GetCommand().GetSqlCommand(); c != nil {
		if c.GetInput().GetSql().GetQuery() == "fail" {
			return status.Error(codes.Internal, "[NO] <b>it failed</b>\x00")
		}
		if c.GetInput().GetSql().GetQuery() == "vanish" {
			return status.Error(codes.Unavailable, "gone")
		}
		return out.Send(&connect.ExecutePlanResponse{ResponseType: &connect.ExecutePlanResponse_SqlCommandResult_{SqlCommandResult: &connect.ExecutePlanResponse_SqlCommandResult{Relation: c.Input}}})
	}
	from := in.GetPlan().GetRoot().GetProject().GetInput()
	if from.GetLimit() != nil {
		from = from.GetLimit().GetInput()
	}
	query, rows := from.GetToDf().GetInput().GetSql().GetQuery(), []string{}
	send := func(data []byte) error {
		return out.Send(&connect.ExecutePlanResponse{ResponseType: &connect.ExecutePlanResponse_ArrowBatch_{ArrowBatch: &connect.ExecutePlanResponse_ArrowBatch{Data: data}}})
	}
	switch what, n, _ := strings.Cut(query, " "); what {
	case "hang":
		if p.hanging != nil {
			p.hanging <- struct{}{}
		}
		select {
		case <-p.stop(in.GetOperationId()):
		case <-out.Context().Done():
		}
		return status.Error(codes.Internal, "[OPERATION_CANCELED]")
	case "env":
		rows = append(rows, p.environment)
	case "nonsense":
		return send([]byte("\xff\xff\xff\xff\x10\x00\x00\x00nonsense nonsense"))
	case "long":
		for range 30 {
			if err := send(textRows(strings.Repeat("\"", 1<<19))); err != nil {
				return err
			}
		}
		return nil
	case "wide":
		for range 9 {
			if err := send(textRows(strings.Repeat("x", 1<<20))); err != nil {
				return err
			}
		}
		return nil
	case "rows":
		count := 0
		_, _ = fmt.Sscan(n, &count)
		for i := range count {
			rows = append(rows, fmt.Sprint(i))
		}
	}
	return send(textRows(rows...))
}

func textRows(values ...string) []byte {
	column := array.NewStringBuilder(memory.DefaultAllocator)
	column.AppendValues(values, nil)
	schema := arrow.NewSchema([]arrow.Field{{Name: "c0", Type: arrow.BinaryTypes.String, Nullable: true}}, nil)
	var out bytes.Buffer
	w := ipc.NewWriter(&out, ipc.WithSchema(schema))
	if err := errors.Join(w.Write(array.NewRecordBatch(schema, []arrow.Array{column.NewArray()}, int64(len(values)))), w.Close()); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// newSQLSite also gives the ID of the warehouse that is there from the start.
func newSQLSite(t *testing.T) (s *site, p *pretendRunner, ada, mei, noam *client, warehouse string) {
	s, p, ada, mei, noam = newComputeSite(t)
	list := mei.want(200, "GET", sqlPath+"warehouses", "")
	strict[compatible.SqlListWarehousesResponse](list)
	return s, p, ada, mei, noam, list.at("warehouses", 0, "id").(string)
}

func (c *client) sql(code int, warehouse, statement, extra string) reply {
	c.site.t.Helper()
	text, _ := json.Marshal(statement)
	got := c.want(code, "POST", sqlPath+"statements", `{"warehouse_id":"`+warehouse+`","statement":`+string(text)+extra+`}`)
	if code == 200 {
		strict[compatible.SqlStatementResponse](got)
	}
	return got
}

// until waits for a statement to have a state.
func (c *client) until(id, state string) reply {
	c.site.t.Helper()
	for range 200 {
		got := c.want(200, "GET", sqlPath+"statements/"+id, "")
		if got.at("status", "state") == state {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.site.t.Fatalf("the statement never got %s", state)
	return reply{}
}

func TestStatements(t *testing.T) {
	t.Parallel()
	s, p, ada, mei, noam, warehouse := newSQLSite(t)
	got := mei.sql(200, warehouse, "rows 3", "")
	if got.at("status", "state") != "SUCCEEDED" || fmt.Sprint(got.at("result", "data_array")) != "[[0] [1] [2]]" || got.at("manifest", "total_row_count") != 3.0 ||
		got.at("manifest", "schema", "columns", 0, "name") != `a"b` || got.at("manifest", "truncated") != false {
		t.Errorf("gives %v", got.body)
	}
	id := got.at("statement_id").(string)
	mei.want(200, "GET", sqlPath+"statements/"+id, "")
	// For others it doesn't exist, whoever they are.
	for _, other := range []*client{ada, noam} {
		other.want(404, "GET", sqlPath+"statements/"+id, "")
		other.want(404, "GET", sqlPath+"statements/"+id+"/result/chunks/0", "")
		other.want(404, "POST", sqlPath+"statements/"+id+"/cancel", "{}")
	}
	// Each has an environment of their own, and none is in the list of clusters.
	mine, theirs := mei.sql(200, warehouse, "env", "").at("result", "data_array", 0, 0).(string), noam.sql(200, warehouse, "env", "").at("result", "data_array", 0, 0).(string)
	if mine == theirs || !p.runs(mine) || !p.runs(theirs) {
		t.Errorf("they use %s and %s", mine, theirs)
	}
	if list := ada.want(200, "GET", clusterPath+"list", ""); len(list.at("clusters").([]any)) != 0 {
		t.Errorf("clusters: %v", list.body)
	}
	cluster := strings.TrimSuffix(mine, "-2")
	for _, c := range []*client{ada, mei} {
		c.want(404, "GET", clusterPath+"get?cluster_id="+cluster, "")
		c.want(404, "POST", clusterPath+"permanent-delete", `{"cluster_id":"`+cluster+`"}`)
	}

	failed := mei.sql(200, warehouse, "fail", "")
	if failed.at("status", "state") != "FAILED" || failed.at("status", "error", "error_code") != "BAD_REQUEST" || failed.at("status", "error", "message") != "[NO] <b>it failed</b>\uFFFD" {
		t.Errorf("a wrong statement gives %s", failed.body)
	}
	mei.want(400, "GET", sqlPath+"statements/"+failed.at("statement_id").(string)+"/result/chunks/0", "")
	if got := mei.sql(200, warehouse, "nonsense", ""); got.at("status", "state") != "FAILED" {
		t.Errorf("nonsense gives %v", got.body)
	}
	if got := mei.sql(200, warehouse, "long", ""); got.at("status", "error", "error_code") != "RESOURCE_EXHAUSTED" || !strings.Contains(fmt.Sprint(got.body), "row_limit") {
		t.Errorf("too much gives %.300v", got.body)
	}
	if got := mei.sql(200, warehouse, "rows 0", ""); fmt.Sprint(got.at("result", "data_array")) != "[]" || got.at("manifest", "total_chunk_count") != 0.0 {
		t.Errorf("no rows give %v", got.body)
	}
	if got := mei.sql(200, warehouse, "rows 9", `,"row_limit":2`); got.at("manifest", "truncated") != true || got.at("manifest", "total_row_count") != 2.0 {
		t.Errorf("row_limit gives %v", got.body)
	}
	if got := mei.sql(200, warehouse, "rows 9", `,"byte_limit":13`); got.at("manifest", "truncated") != true || got.at("manifest", "total_row_count") != 2.0 || got.at("status", "state") != "SUCCEEDED" {
		t.Errorf("byte_limit gives %v", got.body)
	}
	// Several chunks.
	wide := mei.sql(200, warehouse, "wide", "")
	id = wide.at("statement_id").(string)
	rows, chunks := 0, int(wide.at("manifest", "total_chunk_count").(float64))
	for i := range chunks {
		part := mei.want(200, "GET", fmt.Sprintf("%sstatements/%s/result/chunks/%d", sqlPath, id, i), "")
		strict[compatible.SqlResultData](part)
		if part.at("row_offset") != float64(rows) {
			t.Errorf("chunk %d starts at %v instead of %d", i, part.at("row_offset"), rows)
		}
		rows += len(part.at("data_array").([]any))
	}
	if rows != 9 || chunks < 2 || wide.at("result", "next_chunk_internal_link") != sqlPath+"statements/"+id+"/result/chunks/1" {
		t.Errorf("%d rows in %d chunks", rows, chunks)
	}
	mei.want(404, "GET", fmt.Sprintf("%sstatements/%s/result/chunks/%d", sqlPath, id, chunks), "")
	mei.want(404, "GET", fmt.Sprintf("%sstatements/%s/result/chunks/%d", sqlPath, id, 1<<40), "")

	// Results go after an hour, and a statement without a server after a minute.
	if _, err := s.db.Exec(t.Context(), "UPDATE statements SET finished_at = now() - interval '61 minutes' WHERE statement_id = $1", id); err != nil {
		t.Fatal(err)
	}
	service := &sql.Service{DB: s.db, Compute: &compute.Service{DB: s.db, Runner: p}}
	if err := service.Tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := mei.want(200, "GET", sqlPath+"statements/"+id, ""); got.at("status", "state") != "CLOSED" {
		t.Errorf("an old one gives %v", got.body)
	}
	mei.want(404, "GET", sqlPath+"statements/"+id+"/result/chunks/0", "")
	add := func(id, state, environment string, ended bool) {
		t.Helper()
		if _, err := s.db.Exec(t.Context(), `INSERT INTO statements (statement_id, person, warehouse_id, sql, state, environment, loose, seen_at, finished_at)
			VALUES ($1, $2, '', '', $3, $4, true, now() - interval '3 minutes', CASE WHEN $5 THEN now() - interval '31 days' END)`, id, s.mei, state, environment, ended); err != nil {
			t.Fatal(err)
		}
	}
	tidy := func() {
		t.Helper()
		if err := service.Tidy(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	// Its work can go on. But the environment stays while something else runs in it.
	hang := mei.sql(200, warehouse, "hang", `,"wait_timeout":"0s"`).at("statement_id").(string)
	mei.until(hang, "RUNNING")
	add("lost", "RUNNING", mine, false)
	tidy()
	if got := mei.want(200, "GET", sqlPath+"statements/lost", ""); got.at("status", "error", "error_code") != "ABORTED" {
		t.Errorf("a lost one gives %v", got.body)
	}
	if !p.runs(mine) {
		t.Error("a lost statement ended another one")
	}
	mei.want(200, "POST", sqlPath+"statements/"+hang+"/cancel", "{}")
	tidy()
	if p.runs(mine) || !p.runs(theirs) {
		t.Error("the work of a lost statement could go on")
	}
	// The next environment has nothing to do with it. Cancelling doesn't always end the work.
	next := mei.sql(200, warehouse, "env", "").at("result", "data_array", 0, 0).(string)
	add("old", "FAILED", mine, true)
	tidy()
	if next == mine || !p.runs(next) {
		t.Errorf("%s ended because of %s", next, mine)
	}
	add("cancelled", "CANCELED", next, true)
	tidy()
	if p.runs(next) {
		t.Error("the work of a cancelled statement could go on")
	}
	var loose int
	if err := s.db.QueryRow(t.Context(), "SELECT count(*) FROM statements WHERE loose AND statement_id <> $1", hang).Scan(&loose); err != nil || loose != 0 {
		t.Errorf("%d are still loose, %v", loose, err)
	}
}

func TestRefusedStatements(t *testing.T) {
	t.Parallel()
	_, p, _, mei, _, warehouse := newSQLSite(t)
	for _, extra := range []string{
		`,"disposition":"EXTERNAL_LINKS"`, `,"format":"ARROW_STREAM"`, `,"format":"CSV"`, `,"wait_timeout":"3s"`, `,"wait_timeout":"51s"`, `,"wait_timeout":"10"`,
		`,"wait_timeout":"0s","on_wait_timeout":"CANCEL"`, `,"on_wait_timeout":"MAYBE"`, `,"row_limit":-1`, `,"query_tags":[{"key":"a"}]`,
		`,"parameters":[{"name":"a b"}]`, `,"parameters":[{"name":"a"},{"name":"A"}]`, `,"catalog":"a\u0000"`,
	} {
		mei.sql(400, warehouse, "rows 1", extra)
	}
	mei.sql(400, warehouse, " ", "")
	mei.sql(400, "", "rows 1", "")
	mei.sql(404, "0000000000000000", "rows 1", "")
	if len(p.asked) != 0 {
		t.Errorf("the runner was asked for %v", p.asked)
	}
}

func TestCancelledStatements(t *testing.T) {
	t.Parallel()
	_, p, ada, mei, noam, warehouse := newSQLSite(t)
	hang := mei.sql(200, warehouse, "hang", `,"wait_timeout":"0s"`)
	id := hang.at("statement_id").(string)
	mei.until(id, "RUNNING")
	mei.want(400, "GET", sqlPath+"statements/"+id+"/result/chunks/0", "")
	mei.want(200, "POST", sqlPath+"statements/"+id+"/cancel", "{}")
	mei.want(200, "POST", sqlPath+"statements/"+id+"/cancel", "{}")
	if got := mei.want(200, "GET", sqlPath+"statements/"+id, ""); got.at("status", "state") != "CANCELED" {
		t.Errorf("gives %v", got.body)
	}
	if got := mei.sql(200, warehouse, "hang", `,"wait_timeout":"5s","on_wait_timeout":"CANCEL"`); got.at("status", "state") != "CANCELED" {
		t.Errorf("after the time is up: %v", got.body)
	}
	// While it waits for room.
	p.mu.Lock()
	p.room = 1
	p.mu.Unlock()
	waits := noam.sql(200, warehouse, "rows 1", `,"wait_timeout":"0s"`).at("statement_id").(string)
	time.Sleep(700 * time.Millisecond)
	if got := noam.want(200, "GET", sqlPath+"statements/"+waits, ""); got.at("status", "state") != "PENDING" {
		t.Errorf("without room: %v", got.body)
	}
	noam.want(200, "POST", sqlPath+"statements/"+waits+"/cancel", "{}")
	noam.until(waits, "CANCELED")
	// Someone who manages the warehouse stops it for all.
	id = mei.sql(200, warehouse, "hang", `,"wait_timeout":"0s"`).at("statement_id").(string)
	mei.until(id, "RUNNING")
	ada.want(200, "POST", sqlPath+"warehouses/"+warehouse+"/stop", "{}")
	if len(p.env) != 0 {
		t.Errorf("still there: %v", p.env)
	}
}

func TestStatementsAtOnce(t *testing.T) {
	t.Parallel()
	_, _, _, mei, noam, warehouse := newSQLSite(t)
	var all sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 14 {
		all.Go(func() {
			status, err := mei.send("POST", sqlPath+"statements", `{"warehouse_id":"`+warehouse+`","statement":"hang","wait_timeout":"0s"}`)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			codes[status]++
			mu.Unlock()
		})
	}
	all.Wait()
	if codes[200] != 10 || codes[429] != 4 {
		t.Errorf("answers: %v", codes)
	}
	noam.sql(200, warehouse, "rows 1", "")
}

func TestWarehouses(t *testing.T) {
	t.Parallel()
	s, p, ada, mei, noam, first := newSQLSite(t)
	mei.want(403, "POST", sqlPath+"warehouses", `{"name":"Mine","cluster_size":"Small"}`)
	made := ada.want(200, "POST", sqlPath+"warehouses", `{"name":"Big","cluster_size":"Medium","auto_stop_mins":20,"min_num_clusters":1,"max_num_clusters":1,"enable_photon":false,"warehouse_type":"CLASSIC","tags":{"custom_tags":[{"key":"team","value":"a"}]}}`)
	strict[compatible.SqlCreateWarehouseResponse](made)
	big := sqlPath + "warehouses/" + made.at("id").(string)
	got := ada.want(200, "GET", big, "")
	strict[compatible.SqlGetWarehouseResponse](got)
	if got.at("cluster_size") != "Medium" || got.at("auto_stop_mins") != 20.0 || got.at("state") != "RUNNING" || got.at("creator_name") != "ada@example.com" || got.at("tags", "custom_tags", 0, "key") != "team" {
		t.Errorf("made %v", got.body)
	}
	ada.want(200, "POST", big+"/stop", "{}")
	for _, wrong := range []string{
		`{"name":"x"}`, `{"cluster_size":"Small"}`, `{"name":"x","cluster_size":"4X-Large"}`, `{"name":"x","cluster_size":"Small","auto_stop_mins":5}`, `{"name":"x","cluster_size":"Small","max_num_clusters":3}`,
		`{"name":"x","cluster_size":"Small","enable_photon":true}`, `{"name":"x","cluster_size":"Small","enable_serverless_compute":true}`, `{"name":"x","cluster_size":"Small","instance_profile_arn":"a"}`,
		`{"name":"x","cluster_size":"Small","channel":{"name":"CHANNEL_NAME_PREVIEW"}}`, `{"name":7,"cluster_size":"Small"}`, `{"name":"x","cluster_size":"Small","warehouse_type":"REALTIME"}`,
	} {
		ada.want(400, "POST", sqlPath+"warehouses", wrong)
	}
	ada.want(409, "POST", sqlPath+"warehouses", `{"name":"BIG","cluster_size":"Small"}`)

	// Someone who may not use it doesn't see it.
	mei.want(404, "GET", big, "")
	mei.sql(404, made.at("id").(string), "rows 1", "")
	share := func(level string) {
		ada.want(200, "PATCH", "/api/2.0/permissions/warehouses/"+made.at("id").(string), `{"access_control_list":[{"user_name":"mei@example.com","permission_level":"`+level+`"}]}`)
	}
	share("CAN_USE")
	mei.sql(200, made.at("id").(string), "rows 1", "")
	if got := mei.want(200, "GET", big, ""); got.at("state") != "RUNNING" || got.at("num_clusters") != 1.0 {
		t.Errorf("mei's is %v", got.body)
	}
	if got := ada.want(200, "GET", big, ""); got.at("state") != "STOPPED" {
		t.Errorf("ada's own is %v", got.body)
	}
	mei.want(403, "POST", big+"/edit", `{"name":"Mei's"}`)
	mei.want(403, "DELETE", big, "")
	ada.want(200, "POST", big+"/start", "{}")
	mei.want(200, "POST", big+"/stop", "{}") // only their own
	if got := ada.want(200, "GET", big, ""); got.at("state") != "RUNNING" || len(p.env) != 1 {
		t.Errorf("after mei stopped it, ada's is %v, and there are %d", got.body, len(p.env))
	}
	// A larger one counts from the next start.
	ada.want(200, "POST", big+"/edit", `{"cluster_size":"Large"}`)
	mei.want(200, "POST", big+"/start", "{}")
	if last := p.asked[len(p.asked)-1]; last != "start large" {
		t.Errorf("the last was %s", last)
	}
	// What was taken away counts from the next statement.
	ada.want(200, "PUT", "/api/2.0/permissions/warehouses/"+made.at("id").(string), `{"access_control_list":[]}`)
	mei.sql(404, made.at("id").(string), "rows 1", "")
	ada.want(200, "DELETE", big, "")
	ada.want(404, "GET", big, "")
	if len(p.env) != 0 {
		t.Errorf("still there: %v", p.env)
	}
	// Without the right to use SQL, nothing runs.
	if _, err := s.db.Exec(t.Context(), "DELETE FROM entitlements WHERE name = 'databricks-sql-access'"); err != nil {
		t.Fatal(err)
	}
	noam.sql(403, first, "rows 1", "")
	noam.want(403, "POST", sqlPath+"warehouses/"+first+"/start", "{}")
	ada.sql(200, first, "rows 1", "")
}

func TestWarehousePages(t *testing.T) {
	t.Parallel()
	_, _, ada, _, _, _ := newSQLSite(t)
	for i := range 4 {
		ada.want(200, "POST", sqlPath+"warehouses", fmt.Sprintf(`{"name":"w%d","cluster_size":"Small"}`, i))
	}
	names, token := []string{}, ""
	for range 9 {
		page := ada.want(200, "GET", sqlPath+"warehouses?page_size=2&page_token="+token, "")
		for _, w := range page.at("warehouses").([]any) {
			names = append(names, w.(map[string]any)["name"].(string))
		}
		if token = page.at("next_page_token").(string); token == "" {
			break
		}
	}
	if strings.Join(names, " ") != "SQL w0 w1 w2 w3" {
		t.Errorf("pages give %v", names)
	}
}

func TestSQLWithoutARunner(t *testing.T) {
	t.Parallel()
	db := storetest.New(t)
	handler, err := New(Config{App: fstest.MapFS{}, DB: db})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	s := &site{t: t, url: srv.URL, db: db}
	s.addUser("ada@example.com", "Ada Bello", true)
	ada := s.signIn("ada@example.com")
	id := ada.want(200, "GET", sqlPath+"warehouses", "").at("warehouses", 0, "id").(string)
	ada.sql(400, id, "rows 1", "")
	ada.want(400, "POST", sqlPath+"warehouses/"+id+"/start", "{}")
}

// The computer restarted, or someone stopped the preview: the environment is gone without
// anyone noting it, and only just started.
func TestAStatementAfterItsEnvironmentVanished(t *testing.T) {
	t.Parallel()
	_, p, _, mei, _, warehouse := newSQLSite(t)
	vanish := func() { p.mu.Lock(); clear(p.env); p.mu.Unlock() }
	first := mei.sql(200, warehouse, "env", "").at("result", "data_array", 0, 0)
	vanish()
	again := mei.sql(200, warehouse, "env", "")
	if again.at("status", "state") != "SUCCEEDED" || again.at("result", "data_array", 0, 0) == first {
		t.Errorf("the next statement gives %v", again.body)
	}
	// Someone can start a cluster again too, without waiting.
	id := mei.cluster("")
	vanish()
	mei.want(200, "POST", clusterPath+"start", body(id))
	if state := mei.state(id); state != "RUNNING" {
		t.Errorf("the cluster is %v", state)
	}
}

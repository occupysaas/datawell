// Package spark runs SQL in an environment, over Spark Connect.
//
// Code of people can run beside that Spark. So nothing that it sends is trusted: sizes
// are limited, and what doesn't fit the protocol is an error.
package spark

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/occupysaas/datawell/internal/spark/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

const (
	largestMessage = 16 << 20
	mostColumns    = 10_000
	longestError   = 10_000
)

// ErrTooLarge says that a result is larger than the statement allows.
var ErrTooLarge = errors.New("the result is too large")

// Error is what Spark says about a statement that failed. It is text from the
// environment: show it only as text.
type Error struct {
	Class, State, Message string
}

func (e *Error) Error() string { return e.Message }

// Column is one column of a result.
type Column struct {
	Name             string
	Type             string // as the compatible API names it, such as DECIMAL
	Text             string // as in SQL, such as DECIMAL(10,2)
	Precision, Scale *int
}

// Parameter fills in :name in a statement. A missing value is NULL.
type Parameter struct {
	Name, Type string
	Value      *string
}

// Statement is one SQL statement.
type Statement struct {
	SQL        string
	Parameters []Parameter
	Rows       int // at most so many come back; 0 for all
	// Each gets one row after another, every value as text, or nil for NULL. The row is
	// used again for the next one. An error from it ends the statement.
	Each func(row []*string) error
}

// Result is what a statement gave besides its rows.
type Result struct {
	Columns   []Column
	Truncated bool // there were more than Statement.Rows
}

// Session is one session in one Spark. After a statement was cancelled or got too large,
// only Close is left to call: it ends the work.
type Session struct {
	id      string
	conn    *grpc.ClientConn
	api     connect.SparkConnectServiceClient
	secrets []string // which Spark knows, so it could say them in an error
	mu      sync.Mutex
	stopped []string       // operations that didn't run to their end
	ending  sync.WaitGroup // until Spark has ended these
}

// Open starts a session with these settings. dial connects to the environment.
func Open(ctx context.Context, dial func(context.Context) (net.Conn, error), settings map[string]string) (*Session, error) {
	conn, err := grpc.NewClient("passthrough:///environment",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return dial(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableServiceConfig(), grpc.WithDisableRetry(), grpc.WithNoProxy(),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(largestMessage), grpc.MaxCallSendMsgSize(largestMessage)))
	if err != nil {
		return nil, err
	}
	s := &Session{id: uuid(), conn: conn, api: connect.NewSparkConnectServiceClient(conn)}
	// Delta's parser drops parameters, so Spark has to fill them in after parsing.
	late := "true"
	pairs := []*connect.KeyValue{{Key: "spark.sql.legacy.parameterSubstitution.constantsOnly", Value: &late}}
	for name, value := range settings {
		if strings.HasSuffix(name, ".token") && value != "" {
			s.secrets = append(s.secrets, value)
		}
		pairs = append(pairs, &connect.KeyValue{Key: name, Value: &value})
	}
	_, err = s.api.Config(ctx, &connect.ConfigRequest{SessionId: s.id, UserContext: who, Operation: &connect.ConfigRequest_Operation{
		OpType: &connect.ConfigRequest_Operation_Set{Set: &connect.ConfigRequest_Set{Pairs: pairs}},
	}}, grpc.WaitForReady(true))
	if err != nil {
		wrong := s.failure(ctx, err)
		go func() { _ = s.Close() }() // only the answer may have been lost
		return nil, wrong
	}
	return s, nil
}

// who is the same for everyone: an environment has only one person.
var who = &connect.UserContext{UserId: "datawell"}

func uuid() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Close ends the session and what still runs in it. After a cancelled statement that takes
// a few seconds, so don't let anyone wait for it.
func (s *Session) Close() error {
	defer s.conn.Close()
	s.ending.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if len(s.stopped) > 0 {
		for _, wait := range []time.Duration{100 * time.Millisecond, 2 * time.Second} {
			time.Sleep(wait)
			if err := s.sweep(ctx, s.stopped); err != nil {
				return err
			}
		}
	}
	return s.release(ctx, false)
}

func (s *Session) release(ctx context.Context, again bool) (err error) {
	for range 5 { // Spark can fail while one of its operations is just beginning or ending
		if _, err = s.api.ReleaseSession(ctx, &connect.ReleaseSessionRequest{SessionId: s.id, UserContext: who, AllowReconnect: again}); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("Spark didn't release the session: %v", status.Code(err)) // as in failure
}

// sweep ends work that outlived its operation. Spark 4.3 prepares parts of a query in
// other threads, and these can still start work after Spark has cancelled the query. It
// ends everything with the label of an operation when that fails. So this lets one with
// the same label fail, in a new session of the same name because Spark takes each only
// once. The first has to be over, or Spark never takes it again.
func (s *Session) sweep(ctx context.Context, operations []string) error {
	if err := s.release(ctx, true); err != nil {
		return err
	}
	for _, operation := range operations {
		wrong := relation(&connect.Relation{RelType: &connect.Relation_Sql{Sql: &connect.SQL{Query: "this fails"}}})
		answers, err := s.api.ExecutePlan(ctx, &connect.ExecutePlanRequest{SessionId: s.id, UserContext: who, OperationId: &operation, Plan: wrong})
		for err == nil {
			_, err = answers.Recv()
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
	}
	return nil
}

// Use sets where names without a catalog or schema are looked up.
func (s *Session) Use(ctx context.Context, catalog, schema string) error {
	set := func(t *connect.Catalog) error {
		_, err := s.execute(ctx, relation(&connect.Relation{RelType: &connect.Relation_Catalog{Catalog: t}}), nil)
		return err
	}
	if catalog != "" {
		if err := set(&connect.Catalog{CatType: &connect.Catalog_SetCurrentCatalog{SetCurrentCatalog: &connect.SetCurrentCatalog{CatalogName: catalog}}}); err != nil {
			return err
		}
	}
	if schema != "" {
		return set(&connect.Catalog{CatType: &connect.Catalog_SetCurrentDatabase{SetCurrentDatabase: &connect.SetCurrentDatabase{DbName: schema}}})
	}
	return nil
}

func relation(r *connect.Relation) *connect.Plan {
	return &connect.Plan{OpType: &connect.Plan_Root{Root: r}}
}

// Run runs one statement and reads its result. When ctx ends, it stops in Spark too.
func (s *Session) Run(ctx context.Context, in Statement) (out Result, err error) {
	arguments, err := s.arguments(ctx, in.Parameters)
	if err != nil {
		return out, err
	}
	sql := &connect.Relation{RelType: &connect.Relation_Sql{Sql: &connect.SQL{Query: in.SQL, NamedArguments: arguments}}}
	// Spark runs a command now, such as CREATE TABLE. A query comes back as it is.
	from, err := s.execute(ctx, &connect.Plan{OpType: &connect.Plan_Command{Command: &connect.Command{
		CommandType: &connect.Command_SqlCommand{SqlCommand: &connect.SqlCommand{Input: sql}},
	}}}, nil)
	if err != nil {
		return out, err
	}
	if from == nil {
		return out, errors.New("Spark gave no result")
	}
	if from.GetSql() != nil && len(arguments) > 0 {
		// It is a query, and Spark parses it once more, now without filling in parameters.
		// With another relation beside it, Spark does it the first way.
		none := &connect.Relation{RelType: &connect.Relation_Range{Range: &connect.Range{Step: 1}}}
		from = &connect.Relation{RelType: &connect.Relation_WithRelations{WithRelations: &connect.WithRelations{Root: sql, References: []*connect.Relation{
			{RelType: &connect.Relation_SubqueryAlias{SubqueryAlias: &connect.SubqueryAlias{Input: none, Alias: "datawell_nothing"}}},
		}}}}
	}
	if out.Columns, err = s.columns(ctx, from); err != nil || len(out.Columns) == 0 {
		return out, err
	}
	given := 0
	rows := reader{columns: len(out.Columns), each: func(row []*string) error {
		if given++; in.Rows > 0 && given > in.Rows {
			out.Truncated = true
			return nil
		}
		return in.Each(row)
	}}
	_, err = s.execute(ctx, relation(asText(from, out.Columns, in.Rows)), &rows)
	return out, err
}

func cast(e *connect.Expression, to string) *connect.Expression {
	return &connect.Expression{ExprType: &connect.Expression_Cast_{Cast: &connect.Expression_Cast{Expr: e, CastToType: &connect.Expression_Cast_TypeStr{TypeStr: to}}}}
}

// asText lets Spark turn every column into text. The columns get names of their own
// first, because a result can have the same name twice.
func asText(from *connect.Relation, columns []Column, rows int) *connect.Relation {
	names, values := make([]string, len(columns)), make([]*connect.Expression, len(columns))
	for i, c := range columns {
		names[i] = fmt.Sprintf("c%d", i)
		value := &connect.Expression{ExprType: &connect.Expression_UnresolvedAttribute_{UnresolvedAttribute: &connect.Expression_UnresolvedAttribute{UnparsedIdentifier: names[i]}}}
		switch c.Type {
		case "ARRAY", "MAP", "STRUCT", "VARIANT":
			value = call("to_json", value)
		case "BINARY":
			value = call("base64", value)
		default:
			value = cast(value, "STRING")
		}
		values[i] = &connect.Expression{ExprType: &connect.Expression_Alias_{Alias: &connect.Expression_Alias{Expr: value, Name: []string{names[i]}}}}
	}
	from = &connect.Relation{RelType: &connect.Relation_ToDf{ToDf: &connect.ToDF{Input: from, ColumnNames: names}}}
	if rows > 0 { // one more, to know whether there are more
		from = &connect.Relation{RelType: &connect.Relation_Limit{Limit: &connect.Limit{Input: from, Limit: int32(rows + 1)}}}
	}
	return &connect.Relation{RelType: &connect.Relation_Project{Project: &connect.Project{Input: from, Expressions: values}}}
}

// execute runs one plan. If ctx ends first, it returns at once, and Spark ends the work
// while Close waits for that.
func (s *Session) execute(ctx context.Context, plan *connect.Plan, rows *reader) (*connect.Relation, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	type end struct {
		from *connect.Relation
		err  error
	}
	operation, ended := uuid(), make(chan end, 1)
	// Not ctx: Spark has to keep telling when the operation is really over.
	stream, cut := context.WithCancel(context.WithoutCancel(ctx))
	stop := sync.OnceFunc(func() { s.stop(stream, cut, operation) })
	s.ending.Go(func() {
		defer cut()
		var e end
		e.from, e.err = s.follow(stream, operation, plan, rows, stop)
		ended <- e
	})
	select {
	case e := <-ended:
		return e.from, e.err
	case <-ctx.Done():
		stop()
		if rows != nil {
			rows.end()
		}
		return nil, context.Cause(ctx)
	}
}

// follow reads until Spark says that an operation is over.
func (s *Session) follow(ctx context.Context, operation string, plan *connect.Plan, rows *reader, stop func()) (from *connect.Relation, wrong error) {
	answers, err := s.api.ExecutePlan(ctx, &connect.ExecutePlanRequest{SessionId: s.id, UserContext: who, OperationId: &operation, Plan: plan})
	if err != nil {
		return nil, s.failure(ctx, err)
	}
	for {
		answer, err := answers.Recv()
		if err != nil {
			if wrong == nil {
				wrong = s.failure(ctx, err)
			}
			return from, wrong
		}
		switch part := answer.ResponseType.(type) {
		case *connect.ExecutePlanResponse_SqlCommandResult_:
			from = part.SqlCommandResult.GetRelation()
		case *connect.ExecutePlanResponse_ArrowBatch_:
			if rows == nil || wrong != nil {
				continue
			}
			if wrong = rows.read(part.ArrowBatch.GetData()); wrong != nil {
				stop()
			}
		}
	}
}

// stop tells Spark to end an operation, until it is over. Spark may not know it yet if
// it has only just begun. After a while this gives up, and closing the session has to do.
func (s *Session) stop(stream context.Context, cut func(), operation string) {
	s.mu.Lock()
	s.stopped = append(s.stopped, operation)
	s.mu.Unlock()
	s.ending.Go(func() {
		defer cut()
		ctx, done := context.WithTimeout(stream, 15*time.Second)
		defer done()
		for ctx.Err() == nil {
			_, _ = s.api.Interrupt(ctx, &connect.InterruptRequest{SessionId: s.id, UserContext: who, InterruptType: connect.InterruptRequest_INTERRUPT_TYPE_OPERATION_ID,
				Interrupt: &connect.InterruptRequest_OperationId{OperationId: operation}})
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
}

func (s *Session) schema(ctx context.Context, from *connect.Relation) ([]*connect.DataType_StructField, error) {
	answer, err := s.api.AnalyzePlan(ctx, &connect.AnalyzePlanRequest{SessionId: s.id, UserContext: who, Analyze: &connect.AnalyzePlanRequest_Schema_{
		Schema: &connect.AnalyzePlanRequest_Schema{Plan: relation(from)},
	}})
	if err != nil {
		return nil, s.failure(ctx, err)
	}
	fields := answer.GetSchema().GetSchema().GetStruct().GetFields()
	if len(fields) > mostColumns {
		return nil, ErrTooLarge
	}
	return fields, nil
}

func (s *Session) columns(ctx context.Context, from *connect.Relation) ([]Column, error) {
	fields, err := s.schema(ctx, from)
	if err != nil {
		return nil, err
	}
	out := make([]Column, len(fields))
	for i, f := range fields {
		out[i] = column(f.GetName(), f.GetDataType())
	}
	return out, nil
}

// failure turns an error from Spark into one to show, and the end of a stream into none.
// anyToken is what a token of the catalog looks like.
var anyToken = regexp.MustCompile(`eyJ[\w-]+\.[\w-]+\.[\w-]*`)

var sqlState = regexp.MustCompile(`^[0-9A-Z]{5}$`)

func (s *Session) failure(ctx context.Context, err error) error {
	if isEnd(err) {
		return nil
	}
	st, ok := status.FromError(err)
	if _, limited := ctx.Deadline(); limited && st.Code() == codes.DeadlineExceeded {
		select { // gRPC can notice it a moment before
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if !ok || slices.Contains([]codes.Code{codes.Unavailable, codes.DeadlineExceeded}, st.Code()) {
		return fmt.Errorf("no answer from Spark: %v", st.Code()) // not its words, because this gets into the log
	}
	if st.Code() == codes.ResourceExhausted {
		return ErrTooLarge
	}
	e := &Error{Message: st.Message()}
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			if e.Class = info.Metadata["errorClass"]; sqlState.MatchString(info.Metadata["sqlState"]) {
				e.State = info.Metadata["sqlState"]
			}
		}
	}
	e.Message, _, _ = strings.Cut(e.Message, "\n\nJVM stacktrace:")
	// Before it is cut, or a part of one could stay. The last one is of an earlier session.
	for _, secret := range s.secrets {
		e.Message = strings.ReplaceAll(e.Message, secret, "[token]")
	}
	e.Message = anyToken.ReplaceAllString(e.Message, "[token]")
	if len(e.Message) > longestError {
		e.Message = strings.ToValidUTF8(e.Message[:longestError], "") + "…"
	}
	return e
}

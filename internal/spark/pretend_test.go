package spark

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/occupysaas/datawell/internal/spark/connect"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// pretend is a Spark whose results are whatever a test wants. People's code runs beside
// the real one, so it could send any of this.
type pretend struct {
	connect.UnimplementedSparkConnectServiceServer
	fields  int                                                           // columns that it says a query has
	command func() error                                                  // the answer to the statement itself
	send    func(out connect.SparkConnectService_ExecutePlanServer) error // the result of a query
	release error
	mu      sync.Mutex
	stops   map[string]chan struct{}
	asked   int // to stop something
}

func (p *pretend) Config(context.Context, *connect.ConfigRequest) (*connect.ConfigResponse, error) {
	return &connect.ConfigResponse{}, nil
}

func (p *pretend) ReleaseSession(context.Context, *connect.ReleaseSessionRequest) (*connect.ReleaseSessionResponse, error) {
	if p.release != nil {
		return nil, p.release
	}
	return &connect.ReleaseSessionResponse{}, nil
}

func (p *pretend) AnalyzePlan(context.Context, *connect.AnalyzePlanRequest) (*connect.AnalyzePlanResponse, error) {
	all := &connect.DataType_Struct{}
	for range p.fields {
		all.Fields = append(all.Fields, &connect.DataType_StructField{Name: "a", DataType: &connect.DataType{Kind: &connect.DataType_String_{String_: &connect.DataType_String{}}}})
	}
	return &connect.AnalyzePlanResponse{Result: &connect.AnalyzePlanResponse_Schema_{Schema: &connect.AnalyzePlanResponse_Schema{
		Schema: &connect.DataType{Kind: &connect.DataType_Struct_{Struct: all}},
	}}}, nil
}

func (p *pretend) stop(operation string) chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stops == nil {
		p.stops = map[string]chan struct{}{}
	}
	if p.stops[operation] == nil {
		p.stops[operation] = make(chan struct{})
	}
	return p.stops[operation]
}

func (p *pretend) Interrupt(_ context.Context, in *connect.InterruptRequest) (*connect.InterruptResponse, error) {
	stop := p.stop(in.GetOperationId())
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked++
	select {
	case <-stop:
	default:
		close(stop)
	}
	return &connect.InterruptResponse{}, nil
}

func (p *pretend) ExecutePlan(in *connect.ExecutePlanRequest, out connect.SparkConnectService_ExecutePlanServer) error {
	if sql := in.GetPlan().GetCommand().GetSqlCommand(); sql != nil {
		if p.command != nil {
			return p.command()
		}
		return out.Send(&connect.ExecutePlanResponse{ResponseType: &connect.ExecutePlanResponse_SqlCommandResult_{
			SqlCommandResult: &connect.ExecutePlanResponse_SqlCommandResult{Relation: sql.Input},
		}})
	}
	if p.send == nil { // it hangs until someone stops it
		<-p.stop(in.GetOperationId())
		return status.Error(codes.Internal, "OPERATION_CANCELED")
	}
	return p.send(out)
}

func (p *pretend) open(t *testing.T) *Session {
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.MaxSendMsgSize(1 << 30))
	connect.RegisterSparkConnectServiceServer(server, p)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	s, err := Open(t.Context(), func(ctx context.Context) (net.Conn, error) { return listener.DialContext(ctx) }, map[string]string{"spark.sql.catalog.main.token": "secret-of-now"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func batch(data []byte) *connect.ExecutePlanResponse {
	return &connect.ExecutePlanResponse{ResponseType: &connect.ExecutePlanResponse_ArrowBatch_{ArrowBatch: &connect.ExecutePlanResponse_ArrowBatch{Data: data}}}
}

func sends(all ...[]byte) func(connect.SparkConnectService_ExecutePlanServer) error {
	return func(out connect.SparkConnectService_ExecutePlanServer) error {
		for _, data := range all {
			if err := out.Send(batch(data)); err != nil {
				return err
			}
		}
		return nil
	}
}

func arrowOf(t testing.TB, column arrow.Array, columns int) []byte {
	fields, all := []arrow.Field{}, []arrow.Array{}
	for range columns {
		fields, all = append(fields, arrow.Field{Name: "a", Type: column.DataType(), Nullable: true}), append(all, column)
	}
	schema := arrow.NewSchema(fields, nil)
	var out bytes.Buffer
	w := ipc.NewWriter(&out, ipc.WithSchema(schema))
	if err := errors.Join(w.Write(array.NewRecordBatch(schema, all, int64(column.Len()))), w.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func textColumn(values ...string) arrow.Array {
	b := array.NewStringBuilder(memory.DefaultAllocator)
	b.AppendValues(values, nil)
	return b.NewArray()
}

func TestPretend(t *testing.T) {
	numbers := array.NewInt64Builder(memory.DefaultAllocator)
	numbers.Append(1)
	good := arrowOf(t, textColumn("a", "b\xff"), 1)
	for name, c := range map[string]struct {
		p     *pretend
		rows  int
		wrong string // in the error, or empty if there is none
	}{
		"good":           {&pretend{fields: 1, send: sends(good)}, 2, ""},
		"nothing":        {&pretend{fields: 1, send: sends()}, 0, ""},
		"no columns":     {&pretend{}, 0, ""},
		"no Arrow":       {&pretend{fields: 1, send: sends([]byte("this isn't Arrow at all"))}, 0, "invalid"},
		"empty batch":    {&pretend{fields: 1, send: sends(nil)}, 0, "invalid"},
		"cut off":        {&pretend{fields: 1, send: sends(good[:len(good)/2])}, 0, "invalid"},
		"other columns":  {&pretend{fields: 1, send: sends(arrowOf(t, textColumn("a"), 2))}, 0, "other columns"},
		"not text":       {&pretend{fields: 1, send: sends(arrowOf(t, numbers.NewArray(), 1))}, 0, "something else"},
		"a huge message": {&pretend{fields: 1, send: sends(make([]byte, largestMessage+1))}, 0, ErrTooLarge.Error()},
		"no result":      {&pretend{command: func() error { return nil }}, 0, "no result"},
		"an error":       {&pretend{command: func() error { return status.Error(codes.Internal, "[SOME_CLASS] <b>no</b>") }}, 0, "<b>no</b>"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := c.p.open(t)
			got, err := collect(t.Context(), s, Statement{SQL: "SELECT 1"})
			if c.wrong == "" && err != nil || c.wrong != "" && (err == nil || !strings.Contains(err.Error(), c.wrong)) || len(got.Rows) != c.rows {
				t.Errorf("gives %d rows, %v", len(got.Rows), err)
			}
			if name == "good" && err == nil && *got.Rows[1][0] != "b\uFFFD" {
				t.Errorf("invalid text gives %q", *got.Rows[1][0])
			}
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

// A result can say anything about itself. It never ends the server or takes much room.
func FuzzRead(f *testing.F) {
	good := arrowOf(f, textColumn("a", "b", ""), 2)
	f.Add(good)
	for at := range good {
		for _, wrong := range []byte{0x01, 0x80, 0xff} {
			b := bytes.Clone(good)
			b[at] ^= wrong
			f.Add(b)
		}
		f.Add(good[:at])
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		rows := 0
		r := reader{columns: 2, each: func([]*string) error { rows++; return nil }}
		_ = r.read(data)
		if rows > len(data) {
			t.Errorf("%d rows in %d bytes", rows, len(data))
		}
	})
}

// Spark is told to stop, and the one who asked doesn't wait for that.
func TestPretendCancel(t *testing.T) {
	p := &pretend{fields: 1}
	s := p.open(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	why := errors.New("cancelled")
	time.AfterFunc(50*time.Millisecond, func() { cancel(why) })
	if _, err := collect(ctx, s, Statement{SQL: "SELECT 1"}); !errors.Is(err, why) {
		t.Errorf("gives %v", err)
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	if p.asked == 0 {
		t.Error("nobody told Spark")
	}
}

// Columns that all point to the same text can't claim more than was sent.
func TestSharedColumns(t *testing.T) {
	const columns = 1000
	one := textColumn(strings.Repeat("x", 100_000))
	data := arrowOf(t, one, columns)
	// Every buffer after the first column's becomes a copy of the first column's.
	about := flat(data[8:])
	size, _ := flat(data).i32(4)
	about = flat(data[8+size+8:])
	_, table, _, ok := about.message()
	if !ok {
		t.Fatal("no message")
	}
	at, ok := about.list(table, 2, 3*columns)
	if !ok {
		t.Fatal("no buffers")
	}
	for i := 1; i < columns; i++ {
		copy(about[at+48*i:at+48*i+48], about[at:at+48])
	}
	rows := 0
	r := reader{columns: columns, each: func([]*string) error { rows++; return nil }}
	if err := r.read(data); err != nil || rows != 1 { // as much as was sent
		t.Fatalf("%d rows, %v", rows, err)
	}
	// The same without the data that the other columns had.
	size2, _ := flat(data).i32(8 + size + 4)
	start := 8 + size + 8 + size2
	short := append(bytes.Clone(data[:start]), data[start:start+200_000]...)
	b := flat(short[8+size+8:])
	message, _ := b.follow(0)
	where, _ := b.field(message, 3)
	binary.LittleEndian.PutUint64(b[where:], 200_000)
	if err := r.read(short); !errors.Is(err, errInvalid) || rows != 1 {
		t.Errorf("%d rows, %v", rows, err)
	}
}

// Nothing is handed over after Run has returned.
func TestCancelWhileReading(t *testing.T) {
	part := arrowOf(t, textColumn(make([]string, 1000)...), 1)
	p := &pretend{fields: 1, send: func(out connect.SparkConnectService_ExecutePlanServer) error {
		for {
			if err := out.Send(batch(part)); err != nil {
				return err
			}
		}
	}}
	s := p.open(t)
	ctx, cancel := context.WithCancel(t.Context())
	rows := 0
	_, err := s.Run(ctx, Statement{SQL: "SELECT 1", Rows: 5000, Each: func([]*string) error {
		if rows++; rows == 4000 {
			cancel()
		}
		return nil
	}})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("gives %v", err)
	}
	rows = 0 // the race detector tells if it is still used
}

// Spark knows tokens. None gets into an error, nor a part of one.
func TestTokensInErrors(t *testing.T) {
	const earlier = "eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl"
	said := strings.Repeat("x", longestError-20) + "secret-of-now " + earlier
	p := &pretend{command: func() error { return status.Error(codes.Internal, said) }, release: status.Error(codes.Internal, "secret-of-now")}
	s := p.open(t)
	_, err := s.Run(t.Context(), Statement{SQL: "SELECT 1"})
	if e := (*Error)(nil); !errors.As(err, &e) || strings.Contains(e.Message, "secret") || strings.Contains(e.Message, "eyJ") || !strings.Contains(e.Message, "[token]") {
		t.Errorf("gives %.50v", err)
	}
	if err := s.Close(); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("closing gives %v", err)
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.release(over, false); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("releasing gives %v", err)
	}
}

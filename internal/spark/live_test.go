package spark

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// live opens a session in the Spark at DATAWELL_TEST_SPARK, such as localhost:15002.
func live(t *testing.T) *Session {
	s := open(t)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func open(t *testing.T) *Session {
	address := os.Getenv("DATAWELL_TEST_SPARK")
	if address == "" {
		t.Skip("DATAWELL_TEST_SPARK names no Spark")
	}
	s, err := Open(t.Context(), func(ctx context.Context) (net.Conn, error) { return new(net.Dialer).DialContext(ctx, "tcp", address) },
		map[string]string{"spark.sql.defaultCatalog": "spark_catalog", "spark.sql.session.timeZone": "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// all is a result with its rows.
type all struct {
	Result
	Rows [][]*string
}

func collect(ctx context.Context, s *Session, in Statement) (got all, err error) {
	in.Each = func(row []*string) error { got.Rows = append(got.Rows, slices.Clone(row)); return nil }
	got.Result, err = s.Run(ctx, in)
	return got, err
}

func text(row []*string) string {
	all := make([]string, len(row))
	for i, v := range row {
		if all[i] = "NULL"; v != nil {
			all[i] = *v
		}
	}
	return strings.Join(all, " | ")
}

func TestTypes(t *testing.T) {
	t.Parallel()
	s := live(t)
	for _, c := range []struct{ sql, kind, text, value string }{
		{"1Y", "BYTE", "TINYINT", "1"}, {"1S", "SHORT", "SMALLINT", "1"}, {"1", "INT", "INT", "1"}, {"1L", "LONG", "BIGINT", "1"},
		{"CAST(1.5 AS FLOAT)", "FLOAT", "FLOAT", "1.5"}, {"1e300", "DOUBLE", "DOUBLE", "1.0E300"}, {"double('NaN')", "DOUBLE", "DOUBLE", "NaN"},
		{"1.50", "DECIMAL", "DECIMAL(3,2)", "1.50"}, {"true", "BOOLEAN", "BOOLEAN", "true"}, {"'a\"b,\n'", "STRING", "STRING", "a\"b,\n"},
		{"X'00FF'", "BINARY", "BINARY", "AP8="}, {"DATE'2026-01-02'", "DATE", "DATE", "2026-01-02"},
		{"TIMESTAMP'2026-01-02 03:04:05.6'", "TIMESTAMP", "TIMESTAMP", "2026-01-02 03:04:05.6"},
		{"TIMESTAMP_NTZ'2026-01-02 03:04:05'", "TIMESTAMP", "TIMESTAMP_NTZ", "2026-01-02 03:04:05"},
		{"INTERVAL '3' DAY", "INTERVAL", "INTERVAL", "INTERVAL '3' DAY"}, {"NULL", "NULL", "VOID", "NULL"},
		{"array(1, NULL)", "ARRAY", "ARRAY<INT>", "[1,null]"}, {"map('a', 1.5)", "MAP", "MAP<STRING, DECIMAL(2,1)>", `{"a":1.5}`},
		{"named_struct('d', DATE'2026-01-02', 'x', array('y'))", "STRUCT", "STRUCT<d: DATE, x: ARRAY<STRING>>", `{"d":"2026-01-02","x":["y"]}`},
	} {
		got, err := collect(t.Context(), s, Statement{SQL: "SELECT " + c.sql})
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		if col := got.Columns[0]; col.Type != c.kind || col.Text != c.text || text(got.Rows[0]) != c.value {
			t.Errorf("%s is %s, %s, %s", c.sql, col.Type, col.Text, text(got.Rows[0]))
		}
	}
}

func TestStatements(t *testing.T) {
	t.Parallel()
	s := live(t)
	run := func(in Statement) (all, error) { return collect(t.Context(), s, in) }
	// The same name twice, and parameters that try to be more than values.
	nasty := "x' OR 1=1; DROP TABLE a --"
	got, err := run(Statement{SQL: "SELECT :a AS v, :b + 1 AS v, :c AS n", Parameters: []Parameter{{"a", "", &nasty}, {"b", "INT", new("41")}, {"c", "DATE", nil}}})
	if err != nil || text(got.Rows[0]) != nasty+" | 42 | NULL" || got.Columns[1].Name != "v" || got.Columns[2].Type != "DATE" {
		t.Errorf("parameters give %+v, %v", got, err)
	}
	for _, p := range []struct{ kind, value, want string }{
		{"TINYINT", "7", "7"}, {"bigint", "9007199254740993", "9007199254740993"}, {"DOUBLE", "1.5", "1.5"}, {"DECIMAL(10,2)", "3.456", "3.46"}, {"BOOLEAN", "true", "true"},
		{"DATE", "2026-01-02", "2026-01-02"}, {"DATE", "1969-12-31", "1969-12-31"}, {"TIMESTAMP", "2026-01-02 03:04:05.6", "2026-01-02 03:04:05.6"}, {"TIMESTAMP_NTZ", "2026-01-02T03:04:05", "2026-01-02 03:04:05"},
		{"BINARY", "ab", "YWI="},
	} {
		if got, err := run(Statement{SQL: "SELECT :p", Parameters: []Parameter{{"p", p.kind, &p.value}}}); err != nil || text(got.Rows[0]) != p.want {
			t.Errorf("%s as %s gives %+v, %v", p.value, p.kind, got, err)
		}
	}
	var invalid *Error
	if _, err := run(Statement{SQL: "SELECT :p", Parameters: []Parameter{{"p", "INT", new("a")}}}); !errors.As(err, &invalid) || invalid.State != "22018" {
		t.Errorf("a wrong parameter gives %v", err)
	}
	if _, err := run(Statement{SQL: "SELECT :p", Parameters: []Parameter{{"p", "INT) FROM x --", new("1")}}}); !errors.As(err, &invalid) {
		t.Errorf("a type that isn't one gives %v", err)
	}
	// Commands run once.
	for _, sql := range []string{"CREATE TEMPORARY VIEW few AS SELECT * FROM range(5)", "SET x.y = 1"} {
		if _, err := run(Statement{SQL: sql}); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
	if got, err = run(Statement{SQL: "SELECT * FROM few ORDER BY id DESC", Rows: 2}); err != nil || len(got.Rows) != 2 || !got.Truncated || text(got.Rows[0]) != "4" {
		t.Errorf("the first two are %+v, %v", got, err)
	}
	if got, err = run(Statement{SQL: "SELECT * FROM few", Rows: 5}); err != nil || len(got.Rows) != 5 || got.Truncated {
		t.Errorf("all five are %+v, %v", got, err)
	}
	if got, err = run(Statement{SQL: "SELECT id FROM range(100000)"}); err != nil || len(got.Rows) != 100_000 {
		t.Errorf("many rows: %d, %v", len(got.Rows), err)
	}
	enough := errors.New("enough")
	if _, err = s.Run(t.Context(), Statement{SQL: "SELECT repeat('x', 1000) FROM range(100000)", Each: func([]*string) error { return enough }}); !errors.Is(err, enough) {
		t.Errorf("too much: %v", err)
	}
	// Mistakes.
	var wrong *Error
	if _, err = run(Statement{SQL: "SELEC 1"}); !errors.As(err, &wrong) || wrong.State != "42601" || strings.Contains(wrong.Message, "\tat ") {
		t.Errorf("a mistake gives %+v, %v", wrong, err)
	}
	if _, err = run(Statement{SQL: "SELECT * FROM missing"}); !errors.As(err, &wrong) || wrong.State != "42P01" {
		t.Errorf("a missing table gives %+v, %v", wrong, err)
	}
	if _, err = run(Statement{SQL: "SELECT CAST('a' AS INT)"}); !errors.As(err, &wrong) || wrong.State != "22018" {
		t.Errorf("a wrong value gives %+v, %v", wrong, err)
	}
}

// Parameters also work where Spark wants a number or a name.
func TestParameterPlaces(t *testing.T) {
	t.Parallel()
	s := live(t)
	n, name, evil := "2", "range", "x' OR '1'='1"
	for _, c := range []struct {
		sql, want string
		p         Parameter
	}{
		{"SELECT count(*) FROM (SELECT * FROM range(10) LIMIT :p)", "2", Parameter{Name: "p", Type: "INT", Value: &n}},
		{"SELECT count(*) FROM IDENTIFIER(:p)(10)", "10", Parameter{Name: "p", Value: &name}},
		{"WITH a AS (SELECT :p AS v) SELECT v FROM a WHERE v = :p", evil, Parameter{Name: "p", Value: &evil}},
	} {
		got, err := collect(t.Context(), s, Statement{SQL: c.sql, Parameters: []Parameter{c.p}})
		if err != nil || len(got.Rows) != 1 || text(got.Rows[0]) != c.want {
			t.Errorf("%s gives %+v, %v", c.sql, got, err)
		}
	}
}

// Cancelling ends the work in Spark, at whatever moment it comes. Otherwise one of these
// would fill every core, and the last statement would never get one.
func TestCancel(t *testing.T) {
	t.Parallel()
	var all sync.WaitGroup
	for i := range 24 {
		all.Go(func() {
			s := open(t)
			after := time.Duration(i) * 25 * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), after)
			defer cancel()
			_, err := collect(ctx, s, Statement{SQL: "SELECT count(*) FROM range(0, 1000000000000000, 1, 200) WHERE hash(id) = 1"})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("after %v: %v", after, err)
			}
			if err := s.Close(); err != nil {
				t.Errorf("after %v, at the end: %v", after, err)
			}
		})
	}
	all.Wait()
	if got, err := collect(t.Context(), live(t), Statement{SQL: "SELECT count(*) FROM range(0, 1000, 1, 50)"}); err != nil || text(got.Rows[0]) != "1000" {
		t.Errorf("the next one gives %+v, %v", got, err)
	}
}

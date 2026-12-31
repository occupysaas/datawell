package spark

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/occupysaas/datawell/internal/spark/connect"
)

func isEnd(err error) bool { return errors.Is(err, io.EOF) }

// reader collects rows of text.
type reader struct {
	columns, bytes, used int
	rows                 [][]*string
}

// limited refuses to make room for more than left, because a small message can claim to
// hold a lot.
type limited struct {
	memory.Allocator
	left int
}

func (l *limited) take(n int) {
	if l.left -= n; n < 0 || l.left < 0 {
		panic(ErrTooLarge)
	}
}

func (l *limited) Allocate(n int) []byte {
	l.take(n)
	return l.Allocator.Allocate(n)
}

func (l *limited) Reallocate(n int, b []byte) []byte {
	l.take(max(n-len(b), 0))
	return l.Allocator.Reallocate(n, b)
}

// read adds one batch in Arrow's format. The library panics on some invalid ones.
func (r *reader) read(data []byte) (err error) {
	defer func() {
		switch p := recover().(type) {
		case nil:
		case error:
			if err = fmt.Errorf("Spark sent an invalid result: %w", p); errors.Is(p, ErrTooLarge) {
				err = ErrTooLarge
			}
		default:
			err = fmt.Errorf("Spark sent an invalid result: %v", p)
		}
	}()
	in, err := ipc.NewReader(bytes.NewReader(data), ipc.WithAllocator(&limited{memory.DefaultAllocator, 4 * largestMessage}))
	if err != nil {
		return fmt.Errorf("Spark sent an invalid result: %w", err)
	}
	defer in.Release()
	for in.Next() {
		batch := in.RecordBatch()
		if int(batch.NumCols()) != r.columns {
			return errors.New("Spark sent a result with other columns than it said")
		}
		texts := make([]*array.String, r.columns)
		for i := range texts {
			var ok bool
			if texts[i], ok = batch.Column(i).(*array.String); !ok {
				return errors.New("Spark sent something else than text")
			}
		}
		for i := range int(batch.NumRows()) {
			row := make([]*string, r.columns)
			for j, t := range texts {
				r.used += 8 // so that many empty values count too
				if t.IsNull(i) {
					continue
				}
				value := t.Value(i)
				if r.used += len(value); r.used > r.bytes {
					return ErrTooLarge
				}
				row[j] = new(strings.ToValidUTF8(value, "\uFFFD"))
			}
			if r.used > r.bytes {
				return ErrTooLarge
			}
			r.rows = append(r.rows, row)
		}
	}
	if err := in.Err(); err != nil && !isEnd(err) {
		return fmt.Errorf("Spark sent an invalid result: %w", err)
	}
	return nil
}

// column names a type as the compatible API does.
func column(name string, t *connect.DataType) Column {
	c := Column{Name: name, Text: typeText(t, 0)}
	switch k := t.GetKind().(type) {
	case *connect.DataType_Byte_:
		c.Type = "BYTE"
	case *connect.DataType_Short_:
		c.Type = "SHORT"
	case *connect.DataType_Long_:
		c.Type = "LONG"
	case *connect.DataType_Null:
		c.Type = "NULL"
	case *connect.DataType_Decimal_:
		c.Type, c.Precision, c.Scale = "DECIMAL", new(int(k.Decimal.GetPrecision())), new(int(k.Decimal.GetScale()))
	case *connect.DataType_VarChar_:
		c.Type = "STRING"
	case *connect.DataType_CalendarInterval_, *connect.DataType_YearMonthInterval_, *connect.DataType_DayTimeInterval_:
		c.Type = "INTERVAL"
	case *connect.DataType_TimestampNtz, *connect.DataType_TimestampNtzNanos, *connect.DataType_TimestampLtzNanos:
		c.Type = "TIMESTAMP"
	case *connect.DataType_Udt:
		c.Type = "USER_DEFINED_TYPE"
	default:
		c.Type, _, _ = strings.Cut(c.Text, "<")
		c.Type, _, _ = strings.Cut(c.Type, "(")
	}
	return c
}

// typeText writes a type as in SQL.
func typeText(t *connect.DataType, depth int) string {
	if depth > 50 {
		return "…"
	}
	inside := func(t *connect.DataType) string { return typeText(t, depth+1) }
	switch k := t.GetKind().(type) {
	case *connect.DataType_Null:
		return "VOID"
	case *connect.DataType_Binary_:
		return "BINARY"
	case *connect.DataType_Boolean_:
		return "BOOLEAN"
	case *connect.DataType_Byte_:
		return "TINYINT"
	case *connect.DataType_Short_:
		return "SMALLINT"
	case *connect.DataType_Integer_:
		return "INT"
	case *connect.DataType_Long_:
		return "BIGINT"
	case *connect.DataType_Float_:
		return "FLOAT"
	case *connect.DataType_Double_:
		return "DOUBLE"
	case *connect.DataType_Decimal_:
		return fmt.Sprintf("DECIMAL(%d,%d)", k.Decimal.GetPrecision(), k.Decimal.GetScale())
	case *connect.DataType_String_:
		return "STRING"
	case *connect.DataType_Char_:
		return fmt.Sprintf("CHAR(%d)", k.Char.GetLength())
	case *connect.DataType_VarChar_:
		return fmt.Sprintf("VARCHAR(%d)", k.VarChar.GetLength())
	case *connect.DataType_Date_:
		return "DATE"
	case *connect.DataType_Timestamp_:
		return "TIMESTAMP"
	case *connect.DataType_TimestampNtz:
		return "TIMESTAMP_NTZ"
	case *connect.DataType_Time_:
		return "TIME"
	case *connect.DataType_CalendarInterval_, *connect.DataType_YearMonthInterval_, *connect.DataType_DayTimeInterval_:
		return "INTERVAL"
	case *connect.DataType_Variant_:
		return "VARIANT"
	case *connect.DataType_Array_:
		return "ARRAY<" + inside(k.Array.GetElementType()) + ">"
	case *connect.DataType_Map_:
		return "MAP<" + inside(k.Map.GetKeyType()) + ", " + inside(k.Map.GetValueType()) + ">"
	case *connect.DataType_Struct_:
		parts := make([]string, len(k.Struct.GetFields()))
		for i, f := range k.Struct.GetFields() {
			parts[i] = f.GetName() + ": " + inside(f.GetDataType())
		}
		return "STRUCT<" + strings.Join(parts, ", ") + ">"
	}
	return "USER_DEFINED_TYPE"
}

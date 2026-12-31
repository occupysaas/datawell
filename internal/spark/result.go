package spark

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/occupysaas/datawell/internal/spark/connect"
)

func isEnd(err error) bool { return errors.Is(err, io.EOF) }

// reader hands over rows of text.
type reader struct {
	columns int
	each    func(row []*string) error
	mu      sync.Mutex
	over    bool // nobody wants more
}

var errOver = errors.New("nobody waits for this result any more")

func (r *reader) give(row []*string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.over {
		return errOver
	}
	return r.each(row)
}

// end waits for the row that is being handed over. None comes after it.
func (r *reader) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.over = true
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

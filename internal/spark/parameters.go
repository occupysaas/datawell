package spark

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"

	"github.com/occupysaas/datawell/internal/spark/connect"
)

func literal(l *connect.Expression_Literal) *connect.Expression {
	return &connect.Expression{ExprType: &connect.Expression_Literal_{Literal: l}}
}

func textLiteral(v string) *connect.Expression {
	return literal(&connect.Expression_Literal{LiteralType: &connect.Expression_Literal_String_{String_: v}})
}

func call(name string, e *connect.Expression) *connect.Expression {
	return &connect.Expression{ExprType: &connect.Expression_UnresolvedFunction_{UnresolvedFunction: &connect.Expression_UnresolvedFunction{FunctionName: name, Arguments: []*connect.Expression{e}}}}
}

// arguments makes a value of its type for every parameter. None becomes part of the
// statement's text. Spark takes only finished values here, so it converts them first.
func (s *Session) arguments(ctx context.Context, all []Parameter) (map[string]*connect.Expression, error) {
	out := map[string]*connect.Expression{}
	for _, p := range all {
		kind := p.Type
		if kind == "" {
			kind = "STRING"
		}
		value := literal(&connect.Expression_Literal{LiteralType: &connect.Expression_Literal_Null{Null: &connect.DataType{Kind: &connect.DataType_String_{String_: &connect.DataType_String{}}}}})
		if p.Value != nil {
			value = textLiteral(*p.Value)
		}
		one := func(e *connect.Expression) *connect.Relation {
			row := &connect.Relation{RelType: &connect.Relation_Range{Range: &connect.Range{End: 1, Step: 1}}}
			e = &connect.Expression{ExprType: &connect.Expression_Alias_{Alias: &connect.Expression_Alias{Expr: e, Name: []string{"v"}}}}
			return &connect.Relation{RelType: &connect.Relation_Project{Project: &connect.Project{Input: row, Expressions: []*connect.Expression{e}}}}
		}
		converted := cast(value, kind)
		t, err := s.schema(ctx, one(converted))
		if err != nil {
			return nil, err
		}
		if len(t) != 1 {
			return nil, fmt.Errorf("Spark gave no type for a parameter")
		}
		exact := t[0].GetDataType()
		if p.Value == nil {
			out[p.Name] = literal(&connect.Expression_Literal{LiteralType: &connect.Expression_Literal_Null{Null: exact}})
			continue
		}
		switch exact.GetKind().(type) {
		case *connect.DataType_String_:
			out[p.Name] = value
			continue
		case *connect.DataType_Date_:
			converted = call("unix_date", converted)
		case *connect.DataType_Timestamp_:
			converted = call("unix_micros", converted)
		case *connect.DataType_TimestampNtz: // sessions are in UTC
			converted = call("unix_micros", cast(converted, "TIMESTAMP"))
		case *connect.DataType_Binary_:
			converted = call("base64", converted)
		}
		given, v := 0, (*string)(nil)
		rows := reader{columns: 1, each: func(row []*string) error { given, v = given+1, row[0]; return nil }}
		if _, err := s.execute(ctx, relation(one(cast(converted, "STRING"))), &rows); err != nil {
			return nil, err
		}
		if given != 1 {
			return nil, fmt.Errorf("Spark gave no value for a parameter")
		}
		l := &connect.Expression_Literal{LiteralType: &connect.Expression_Literal_Null{Null: exact}}
		if v != nil {
			if l, err = finished(exact, *v); err != nil {
				return nil, &Error{State: "42K08", Message: fmt.Sprintf("The parameter %s can't be %s: %v", p.Name, kind, err)}
			}
		}
		out[p.Name] = literal(l)
	}
	return out, nil
}

// finished reads a value as asText or arguments made it.
func finished(t *connect.DataType, v string) (*connect.Expression_Literal, error) {
	var err error
	number := func(bits int) (n int64) {
		n, err = strconv.ParseInt(v, 10, bits)
		return n
	}
	float := func(bits int) (f float64) {
		f, err = strconv.ParseFloat(v, bits)
		return f
	}
	l := &connect.Expression_Literal{}
	switch k := t.GetKind().(type) {
	case *connect.DataType_Boolean_:
		var b bool
		b, err = strconv.ParseBool(v)
		l.LiteralType = &connect.Expression_Literal_Boolean{Boolean: b}
	case *connect.DataType_Byte_:
		l.LiteralType = &connect.Expression_Literal_Byte{Byte: int32(number(8))}
	case *connect.DataType_Short_:
		l.LiteralType = &connect.Expression_Literal_Short{Short: int32(number(16))}
	case *connect.DataType_Integer_:
		l.LiteralType = &connect.Expression_Literal_Integer{Integer: int32(number(32))}
	case *connect.DataType_Long_:
		l.LiteralType = &connect.Expression_Literal_Long{Long: number(64)}
	case *connect.DataType_Float_:
		l.LiteralType = &connect.Expression_Literal_Float{Float: float32(float(32))}
	case *connect.DataType_Double_:
		l.LiteralType = &connect.Expression_Literal_Double{Double: float(64)}
	case *connect.DataType_Decimal_:
		l.LiteralType = &connect.Expression_Literal_Decimal_{Decimal: &connect.Expression_Literal_Decimal{Value: v, Precision: k.Decimal.Precision, Scale: k.Decimal.Scale}}
	case *connect.DataType_Date_:
		l.LiteralType = &connect.Expression_Literal_Date{Date: int32(number(32))}
	case *connect.DataType_Timestamp_:
		l.LiteralType = &connect.Expression_Literal_Timestamp{Timestamp: number(64)}
	case *connect.DataType_TimestampNtz:
		l.LiteralType = &connect.Expression_Literal_TimestampNtz{TimestampNtz: number(64)}
	case *connect.DataType_Binary_:
		var b []byte
		b, err = base64.StdEncoding.DecodeString(v)
		l.LiteralType = &connect.Expression_Literal_Binary{Binary: b}
	default:
		return nil, fmt.Errorf("parameters of this type aren't supported")
	}
	return l, err
}

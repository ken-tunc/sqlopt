package rt

import (
	"database/sql"
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Drivers cannot encode arrays of types they have not been told about, such as
// enums, and database/sql cannot scan any array. PostgreSQL reads and writes
// all of them as text like {1,2} or {"a b",c}.

// Array returns v as the text of an array. nil is an empty array.
func Array[T any](v []T) any {
	var b strings.Builder
	b.WriteByte('{')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(quote.Replace(fmt.Sprint(x)))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

var quote = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// NullArray is Array, but nil is NULL.
func NullArray[T any](v []T) any {
	if v == nil {
		return nil
	}
	return Array(v)
}

// ScanArray returns a destination for an array column. NULL becomes nil.
func ScanArray[T any](dst *[]T) sql.Scanner { return scanArray[T]{dst} }

type scanArray[T any] struct{ dst *[]T }

func (a scanArray[T]) Scan(src any) error {
	*a.dst = nil
	if src == nil {
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("array expected as text, got %T", src)
	}
	items, err := splitArray(text)
	if err != nil {
		return err
	}
	out := make([]T, len(items))
	for i, s := range items {
		if err := parse(reflect.ValueOf(&out[i]).Elem(), s); err != nil {
			return err
		}
	}
	*a.dst = out
	return nil
}

func parse(v reflect.Value, s string) (err error) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		v.SetBool(s == "t")
	case reflect.Int16, reflect.Int32, reflect.Int64:
		var n int64
		n, err = strconv.ParseInt(s, 10, v.Type().Bits())
		v.SetInt(n)
	case reflect.Float32, reflect.Float64:
		var f float64
		f, err = strconv.ParseFloat(s, v.Type().Bits())
		v.SetFloat(f)
	default:
		if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok { // a UUID
			return u.UnmarshalText([]byte(s))
		}
		err = fmt.Errorf("array of %s is not supported", v.Type())
	}
	return err
}

// splitArray splits a one-dimensional array without NULL.
func splitArray(s string) ([]string, error) {
	bad := func(why string) ([]string, error) { return nil, fmt.Errorf("array %.100q: %s", s, why) }
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return bad("only arrays with one dimension that start at 1 are supported")
	}
	body := s[1 : len(s)-1]
	items := []string{}
	for i := 0; i < len(body); i++ { // the loop skips the comma after an item
		var b strings.Builder
		quoted := body[i] == '"'
		if quoted {
			for i++; i < len(body) && body[i] != '"'; i++ {
				if body[i] == '\\' {
					i++
				}
				if i < len(body) {
					b.WriteByte(body[i])
				}
			}
			if i++; i > len(body) {
				return bad("a closing quote is missing")
			}
		}
		for ; i < len(body) && body[i] != ','; i++ {
			if quoted || body[i] == '{' || body[i] == '"' {
				return bad("only arrays with one dimension are supported")
			}
			b.WriteByte(body[i])
		}
		if !quoted && b.String() == "NULL" {
			return bad("NULL inside an array is not supported")
		}
		items = append(items, b.String())
	}
	return items, nil
}

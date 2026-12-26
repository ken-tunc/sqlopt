// Package roundtrip sends values of every supported type through the driver
// and back. That a statement can be prepared does not prove that the driver
// can encode its values.
package roundtrip

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

var ctx = context.Background()

func pick[T any](r *rand.Rand, v ...T) T { return v[r.Intn(len(v))] }

// text returns text that is likely to break quoting.
func text(r *rand.Rand, max int) string {
	parts := []rune(`ab '"\,{}();$1:%_-` + "\n\tü日😀")
	var b strings.Builder
	for n := r.Intn(max + 1); n > 0; n-- {
		b.WriteRune(parts[r.Intn(len(parts))])
	}
	return pick(r, b.String(), "NULL", "")
}

func random(r *rand.Rand, column string, t reflect.Type) reflect.Value {
	var v any
	switch column {
	case "ID":
		v = r.Int31()
	case "AInt2":
		v = pick(r, math.MinInt16, math.MaxInt16, 0, int16(r.Uint32()))
	case "AInt4":
		v = pick(r, math.MinInt32, math.MaxInt32, 0, int32(r.Uint32()))
	case "AInt8":
		v = pick(r, math.MinInt64, math.MaxInt64, 0, int64(r.Uint64()))
	case "AFloat4":
		v = pick(r, float32(math.NaN()), float32(math.Inf(1)), math.MaxFloat32, math.SmallestNonzeroFloat32, r.Float32())
	case "AFloat8":
		v = pick(r, math.NaN(), math.Inf(-1), math.MaxFloat64, math.SmallestNonzeroFloat64, r.NormFloat64())
	case "ABool":
		v = r.Intn(2) == 0
	case "AText", "ACitext":
		v = text(r, 40)
	case "AVarchar":
		v = text(r, 20)
	case "AChar":
		v = pick(r, "abc", "a\"\\", "日本語")
	case "AName":
		v = text(r, 15)
	case "ANumeric":
		v = pick(r, "0", "-0.10", "123456789012345678901234567890.123456789012345678901234567890", "NaN", fmt.Sprintf("%d.%03d", r.Int63(), r.Intn(1000)))
	case "AUUID":
		v = fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", r.Uint32(), r.Intn(1<<16), r.Intn(1<<16), r.Intn(1<<16), r.Int63n(1<<48))
	case "ATimestamptz":
		v = time.UnixMicro(r.Int63n(4e15) - 1e15).In(pick(r, time.UTC, time.FixedZone("x", 9*3600+1800)))
	case "ATimestamp":
		v = time.UnixMicro(r.Int63n(4e15) - 1e15).UTC()
	case "ADate":
		v = time.Date(r.Intn(3000)+1, time.Month(1+r.Intn(12)), 1+r.Intn(28), 0, 0, 0, 0, time.UTC)
	case "ABytea":
		b := make([]byte, r.Intn(20))
		r.Read(b)
		v = b
	case "AJSON", "AJsonb":
		v, _ = json.Marshal(map[string]any{text(r, 5): text(r, 10), "n": r.Intn(100), "l": []any{nil, true}})
	case "AMood":
		v = pick(r, gen.MoodSad, gen.MoodSoSo, gen.MoodAQuotedOne, gen.MoodX, gen.MoodX10)
	case "ASmall":
		v = int32(r.Intn(1e6))
	default:
		panic("no values for " + column)
	}
	return reflect.ValueOf(v).Convert(t)
}

// fill makes a random row. Pointers and slices may be nil if nulls is set.
func fill[T any](r *rand.Rand, nulls bool) T {
	var row T
	v := reflect.ValueOf(&row).Elem()
	for i := range v.NumField() {
		name, f := v.Type().Field(i).Name, v.Field(i)
		isBytes := f.Type() == reflect.TypeFor[[]byte]()
		if nulls && f.Kind() != reflect.Int32 && r.Intn(3) == 0 {
			continue
		}
		switch {
		case f.Kind() == reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
			f.Elem().Set(random(r, name, f.Type().Elem()))
		case f.Kind() == reflect.Slice && !isBytes:
			f.Set(reflect.MakeSlice(f.Type(), 0, 0))
			for range r.Intn(4) {
				f.Set(reflect.Append(f, random(r, name, f.Type().Elem())))
			}
		default:
			f.Set(random(r, name, f.Type()))
		}
	}
	return row
}

// same compares two values as the database does. nil is only like nil.
func same(name string, a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Pointer:
		return a.IsNil() == b.IsNil() && (a.IsNil() || same(name, a.Elem(), b.Elem()))
	case reflect.Slice:
		if a.IsNil() != b.IsNil() {
			return false
		}
		if name == "AJSON" || name == "AJsonb" {
			var x, y any
			return a.IsNil() || json.Unmarshal(a.Bytes(), &x) == nil && json.Unmarshal(b.Bytes(), &y) == nil && reflect.DeepEqual(x, y)
		}
		if name == "ABytea" {
			return bytes.Equal(a.Bytes(), b.Bytes())
		}
		if a.Len() != b.Len() {
			return false
		}
		for i := range a.Len() {
			if !same(name, a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Float32, reflect.Float64:
		return a.Float() == b.Float() || math.IsNaN(a.Float()) && math.IsNaN(b.Float())
	case reflect.Struct:
		return a.Interface().(time.Time).Equal(b.Interface().(time.Time))
	}
	return a.Interface() == b.Interface()
}

func expect(t *testing.T, want, got any) {
	t.Helper()
	w, g := reflect.ValueOf(want), reflect.ValueOf(got)
	for i := range w.NumField() {
		if name := w.Type().Field(i).Name; !same(name, w.Field(i), g.Field(i)) {
			t.Fatalf("%s: sent %#v, got %#v", name, reflect.Indirect(w.Field(i)), reflect.Indirect(g.Field(i)))
		}
	}
}

// call passes the fields of a row to a query, in order, without those listed.
func call(query, row any, without ...string) reflect.Value {
	v := reflect.ValueOf(row)
	var args []reflect.Value
field:
	for i := range v.NumField() {
		for _, w := range without {
			if v.Type().Field(i).Name == w {
				continue field
			}
		}
		args = append(args, v.Field(i))
	}
	return reflect.ValueOf(query).Call(args)[0]
}

func TestEveryType(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n := 300
	if testing.Short() {
		n = 20
	}
	r := rand.New(rand.NewSource(1))
	for range n {
		a := fill[gen.Required](r, false)
		got, err := call(db.AddRequired, a).Interface().(*gen.AddRequiredQuery).One(ctx)
		if err != nil {
			t.Fatalf("%v\n%+v", err, a)
		}
		expect(t, a, got)
		// Every value as a condition.
		got, err = call(db.FindRequired, a, "AJSON").Interface().(*gen.FindRequiredQuery).One(ctx)
		if err != nil {
			t.Fatalf("%v\n%+v", err, a)
		}
		expect(t, a, got)

		b := fill[gen.Optional](r, true)
		nulls, err := call(db.AddOptional, b).Interface().(*gen.AddOptionalQuery).One(ctx)
		if err != nil {
			t.Fatalf("%v\n%+v", err, b)
		}
		expect(t, b, nulls)

		c := fill[gen.RequiredList](r, false)
		lists, err := call(db.AddRequiredList, c).Interface().(*gen.AddRequiredListQuery).One(ctx)
		if err != nil {
			t.Fatalf("%v\n%+v", err, c)
		}
		expect(t, c, lists)
		if lists, err = call(db.FindRequiredList, c).Interface().(*gen.FindRequiredListQuery).One(ctx); err != nil {
			t.Fatalf("%v\n%+v", err, c)
		}
		expect(t, c, lists)

		d := fill[gen.OptionalList](r, true)
		nullLists, err := call(db.AddOptionalList, d).Interface().(*gen.AddOptionalListQuery).One(ctx)
		if err != nil {
			t.Fatalf("%v\n%+v", err, d)
		}
		expect(t, d, nullLists)
	}
}

// TestNilBytes checks that nil is an empty value where NULL is not possible.
func TestNilBytes(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := fill[gen.Required](rand.New(rand.NewSource(3)), false)
	a.ABytea = nil
	if _, err := call(db.AddRequired, a).Interface().(*gen.AddRequiredQuery).One(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := call(db.FindRequired, a, "AJSON").Interface().(*gen.FindRequiredQuery).One(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestClockTime checks what SPEC.md says about types without a time zone.
func TestClockTime(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := fill[gen.Required](rand.New(rand.NewSource(2)), false)
	a.ATimestamp = time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 9*3600))
	a.ADate = a.ATimestamp
	got, err := call(db.AddRequired, a).Interface().(*gen.AddRequiredQuery).One(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ATimestamp.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) || !got.ADate.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%v %v", got.ATimestamp, got.ADate)
	}
}

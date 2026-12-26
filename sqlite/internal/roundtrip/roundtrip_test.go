// Package roundtrip sends values of every supported type through the driver
// and back. That a statement can be prepared does not prove that the driver
// can encode its values.
package roundtrip

import (
	"context"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/sqlite/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/sqlite/internal/testdb"
)

var ctx = context.Background()

func open(t *testing.T) *gen.DB {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func pick[T any](r *rand.Rand, v ...T) T { return v[r.Intn(len(v))] }

func random(r *rand.Rand, t reflect.Type) reflect.Value {
	var v any
	switch t.Kind() {
	case reflect.Int64:
		v = pick(r, math.MinInt64, math.MaxInt64, 0, 1, int64(r.Uint64()))
	case reflect.Float64:
		v = pick(r, math.Inf(1), math.Inf(-1), math.MaxFloat64, math.SmallestNonzeroFloat64, 0, 3, r.NormFloat64())
	case reflect.Bool:
		v = r.Intn(2) == 0
	case reflect.String: // likely to break quoting, or to look like another type
		parts := []rune(`ab '"\,{}();$1:?%_-` + "\n\tü日😀")
		var b strings.Builder
		for n := r.Intn(30); n > 0; n-- {
			b.WriteRune(parts[r.Intn(len(parts))])
		}
		v = pick(r, b.String(), "NULL", "", "12", "1e3", "0x1", "2026-01-02 03:04:05", "2026-01-02T03:04:05Z")
	case reflect.Slice:
		b := make([]byte, 1+r.Intn(20)) // TestEmptyBytes has the empty value
		r.Read(b)
		v = pick(r, b, []byte("2026-01-02"))
	default:
		panic("no values for " + t.String())
	}
	return reflect.ValueOf(v).Convert(t)
}

// fill makes a random row. Pointers and slices may be nil if nulls is set.
func fill[T any](r *rand.Rand, id int, nulls bool) T {
	var row T
	v := reflect.ValueOf(&row).Elem()
	v.Field(0).SetInt(int64(id))
	for i := 1; i < v.NumField(); i++ {
		f := v.Field(i)
		switch {
		case nulls && r.Intn(3) == 0:
		case f.Kind() == reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
			f.Elem().Set(random(r, f.Type().Elem()))
		default:
			f.Set(random(r, f.Type()))
		}
	}
	return row
}

// call passes the fields of a row to a query, in order.
func call(query, row any) reflect.Value {
	v := reflect.ValueOf(row)
	var args []reflect.Value
	for i := range v.NumField() {
		args = append(args, v.Field(i))
	}
	return reflect.ValueOf(query).Call(args)[0]
}

func TestEveryType(t *testing.T) {
	db := open(t)
	r := rand.New(rand.NewSource(1))
	for i := range 300 {
		a := fill[gen.Required](r, i, false)
		got, err := call(db.AddRequired, a).Interface().(*gen.AddRequiredQuery).One(ctx)
		if err != nil || !reflect.DeepEqual(a, got) {
			t.Fatalf("%v\nsent %+v\ngot  %+v", err, a, got)
		}
		// Every value as a condition.
		got, err = call(db.FindRequired, a).Interface().(*gen.FindRequiredQuery).One(ctx)
		if err != nil || !reflect.DeepEqual(a, got) {
			t.Fatalf("%v\nsent %+v\ngot  %+v", err, a, got)
		}
		b := fill[gen.Optional](r, i, true)
		nulls, err := call(db.AddOptional, b).Interface().(*gen.AddOptionalQuery).One(ctx)
		if err != nil || !reflect.DeepEqual(b, nulls) {
			t.Fatalf("%v\nsent %+v\ngot  %+v", err, b, nulls)
		}
		c, err := db.Casts(a.AInteger, a.AText, a.AReal, a.ABlob, a.ABool).One(ctx)
		if err != nil || *c.A != a.AInteger || *c.B != a.AText || *c.C != a.AReal || string(c.D) != string(a.ABlob) || *c.E != a.ABool || c.N != 1 || !c.X {
			t.Fatalf("%v\nsent %+v\ngot  %+v", err, a, c)
		}
	}
}

// TestEmptyBytes checks that nil is an empty value where NULL is not possible,
// and that an empty value is not NULL in the database. The driver returns nil for
// both.
func TestEmptyBytes(t *testing.T) {
	db := open(t)
	a := fill[gen.Required](rand.New(rand.NewSource(3)), 1, false)
	a.ABlob = nil
	if _, err := call(db.AddRequired, a).Interface().(*gen.AddRequiredQuery).One(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := call(db.FindRequired, a).Interface().(*gen.FindRequiredQuery).One(ctx); err != nil || len(got.ABlob) != 0 {
		t.Fatal(got.ABlob, err)
	}
	for i, v := range [][]byte{nil, {}} {
		if _, err := call(db.AddOptional, gen.Optional{ID: gen.OptionalID(i), ABlob: v}).Interface().(*gen.AddOptionalQuery).One(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.CountEmpty().One(ctx); err != nil || got.N != 1 || got.Nulls != 1 {
		t.Fatal(got, err)
	}
}

// TestNaN checks what SPEC.md says: SQLite has no NaN and stores NULL.
func TestNaN(t *testing.T) {
	db := open(t)
	nan := math.NaN()
	b := gen.Optional{ID: 1, AReal: &nan}
	if got, err := call(db.AddOptional, b).Interface().(*gen.AddOptionalQuery).One(ctx); err != nil || got.AReal != nil {
		t.Fatal(got.AReal, err)
	}
}

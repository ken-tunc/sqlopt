package rt

import (
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"uuid"
)

type mood string

func TestArray(t *testing.T) {
	for _, c := range []struct{ got, want any }{
		{Array([]int64{1, -2}), `{"1","-2"}`},
		{Array([]mood{"a", `b"\`, ""}), `{"a","b\"\\",""}`},
		{Array([]bool{true, false}), `{"true","false"}`},
		{Array([]float64{1.5}), `{"1.5"}`},
		{Array([]string{}), `{}`},
		{Array[string](nil), `{}`},
		{Array([]uuid.UUID{uuid.Max()}), `{"ffffffff-ffff-ffff-ffff-ffffffffffff"}`},
		{NullArray[string](nil), nil},
		{NullArray([]string{}), `{}`},
		{NullArray([]string{"NULL"}), `{"NULL"}`},
	} {
		if c.got != c.want {
			t.Errorf("got %v, want %v", c.got, c.want)
		}
	}
}

func scan[T any](src any) (any, error) {
	dst := []T{*new(T)} // must be overwritten
	err := ScanArray(&dst).Scan(src)
	return dst, err
}

func TestScanArray(t *testing.T) {
	for _, c := range []struct {
		scan func(any) (any, error)
		src  any
		want any // nil for an error
	}{
		{scan[int64], "{1,-2}", []int64{1, -2}},
		{scan[int64], "{}", []int64{}},
		{scan[int64], nil, []int64(nil)},
		{scan[int16], "{32767}", []int16{32767}},
		{scan[int16], "{32768}", nil},
		{scan[int32], "{2147483647}", []int32{2147483647}},
		{scan[int32], "{2147483648}", nil},
		{scan[bool], "{t,f}", []bool{true, false}},
		{scan[float64], "{1.5,1e+100}", []float64{1.5, 1e100}},
		{scan[float32], "{1.5}", []float32{1.5}},
		{scan[float32], "{1e+100}", nil},
		{scan[float64], "{x}", nil},
		{scan[mood], `{a,"b c","",d}`, []mood{"a", "b c", "", "d"}},
		{scan[string], `{"\"","\\","a,b","{}","NULL"}`, []string{`"`, `\`, "a,b", "{}", "NULL"}},
		{scan[string], `{""}`, []string{""}},
		{scan[string], "{NULL}", nil},
		{scan[string], "{a,NULL}", nil},
		{scan[string], "{{a},{b}}", nil},
		{scan[string], "[0:1]={a,b}", nil},
		{scan[string], "{a", nil},
		{scan[string], "a}", nil},
		{scan[string], "{", nil},
		{scan[string], "}", nil},
		{scan[string], "", nil},
		{scan[string], `{"a"b}`, nil},
		{scan[string], `{a"b"}`, nil},
		{scan[string], `{"a}`, nil},
		{scan[string], `{"a\}`, nil},
		{scan[string], int64(1), nil},
		{scan[uuid.UUID], "{ffffffff-ffff-ffff-ffff-ffffffffffff,00000000-0000-0000-0000-000000000000}", []uuid.UUID{uuid.Max(), uuid.Nil()}},
		{scan[uuid.UUID], "{ffffffff}", nil},
		{scan[struct{}], "{a}", nil},
	} {
		got, err := c.scan(c.src)
		if c.want == nil && err == nil || c.want != nil && (err != nil || !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%v: got %#v, %v", c.src, got, err)
		}
	}
}

func TestArrayRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 2000 {
		in := make([]string, r.Intn(4))
		for i := range in {
			var b strings.Builder
			for range r.Intn(5) {
				b.WriteByte(`{},"\ aNULL`[r.Intn(11)])
			}
			in[i] = b.String()
		}
		var out []string
		if err := ScanArray(&out).Scan(Array(in)); err != nil || !slices.Equal(in, out) {
			t.Fatalf("%q became %q: %v", in, out, err)
		}
	}
}

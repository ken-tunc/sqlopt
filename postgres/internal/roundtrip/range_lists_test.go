package roundtrip

import (
	"cmp"
	"fmt"
	"math/big"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen/pgrange"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

func compare[T element](a, b T) int {
	switch a := any(a).(type) {
	case int32:
		return cmp.Compare(a, any(b).(int32))
	case int64:
		return cmp.Compare(a, any(b).(int64))
	case time.Time:
		return a.Compare(any(b).(time.Time))
	}
	number := func(s string) (int, *big.Rat) {
		if n, ok := new(big.Rat).SetString(s); ok {
			return 0, n
		}
		return map[string]int{"-Infinity": -1, "Infinity": 1, "NaN": 2}[s], new(big.Rat)
	}
	r, m := number(any(a).(string))
	q, n := number(any(b).(string))
	return cmp.Or(cmp.Compare(r, q), m.Cmp(n))
}

// randomMultirange returns ranges in any order, some of which touch or are empty, and
// what PostgreSQL must make of them: joined, in order, without empty ones.
func randomMultirange[T element](r *rand.Rand, k kind[T]) ([]pgrange.Range[T], []ends) {
	var points []T
	for range r.Intn(4) {
		a, b := k.pair(r)
		points = append(points, a, b)
	}
	slices.SortFunc(points, compare)
	points = slices.CompactFunc(points, func(a, b T) bool { return compare(a, b) == 0 })
	points = points[:len(points)/2*2]
	out, want := []pgrange.Range[T]{}, []ends{}
	for i := 0; i < len(points); i += 2 {
		one := k
		one.pair = func(*rand.Rand) (T, T) { return points[i], points[i+1] }
		v, e := randomRange(r, one)
		lower, upper, ok := v.Bounds()
		if ok && i > 0 && e.lower == nil || ok && i+2 < len(points) && e.upper == nil {
			// Only the first and the last one can go on without end.
			v, e = pgrange.Of(points[i], points[i+1]), ends{lower: k.stored(points[i]), upper: k.stored(points[i+1]), lowerInc: true}
			lower, upper, _ = v.Bounds()
		}
		if r.Intn(4) == 0 {
			out = append(out, pgrange.Empty[T]())
		}
		if e.empty {
			out = append(out, v)
			continue
		}
		want = append(want, e)
		if a, has := lower.Value(); has && r.Intn(3) == 0 {
			// The same in two parts, which touch or overlap.
			out = append(out, pgrange.New(lower, pgrange.Including(a)))
			if !lower.Included() {
				out[len(out)-1] = v
			}
		}
		out = append(out, pgrange.New(lower, upper))
	}
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out, want
}

func randomRanges[T element](r *rand.Rand, k kind[T]) ([]pgrange.Range[T], []ends) {
	out, want := []pgrange.Range[T]{}, []ends{}
	for range r.Intn(4) {
		v, e := randomRange(r, k)
		out, want = append(out, v), append(want, e)
	}
	return out, want
}

func sameRanges[T element](t *testing.T, what string, sent, got []pgrange.Range[T], want []ends) {
	t.Helper()
	ok := (got == nil) == (want == nil) && len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = endsOf(got[i]).same(want[i])
	}
	if !ok {
		t.Fatalf("%s\nsent %v\ngot  %v\nwant %+v", what, sent, got, want)
	}
}

// TestRangeLists sends random multiranges and arrays of ranges, and reads them back.
func TestRangeLists(t *testing.T) {
	dsn := testdb.New(t, "schema.sql")
	n := 200
	if testing.Short() {
		n = 10
	}
	id := gen.RangeListID(0)
	for i, zone := range []string{"UTC", "Asia/Kathmandu", "Europe/Amsterdam"} {
		db := openWith(t, dsn, zone, "ISO, DMY")
		r := rand.New(rand.NewSource(int64(i)))
		for range n {
			id++
			a := gen.RangeList{ID: id}
			var m, l [6][]ends
			a.MTstz, m[0] = randomMultirange(r, tstz)
			a.MTs, m[1] = randomMultirange(r, ts)
			a.MDate, m[2] = randomMultirange(r, date)
			a.MInt4, m[3] = randomMultirange(r, int4)
			a.MInt8, m[4] = randomMultirange(r, int8s)
			a.MNum, m[5] = randomMultirange(r, numeric)
			a.LTstz, l[0] = randomRanges(r, tstz)
			a.LTs, l[1] = randomRanges(r, ts)
			a.LDate, l[2] = randomRanges(r, date)
			a.LInt4, l[3] = randomRanges(r, int4)
			a.LInt8, l[4] = randomRanges(r, int8s)
			a.LNum, l[5] = randomRanges(r, numeric)
			var multi, list []ends
			if r.Intn(2) == 0 {
				a.OtherMulti, multi = randomMultirange(r, tstz)
				a.OtherList, list = randomRanges(r, numeric)
			}
			check := func(b gen.RangeList) {
				t.Helper()
				sameRanges(t, "tstzmultirange", a.MTstz, b.MTstz, m[0])
				sameRanges(t, "tsmultirange", a.MTs, b.MTs, m[1])
				sameRanges(t, "datemultirange", a.MDate, b.MDate, m[2])
				sameRanges(t, "int4multirange", a.MInt4, b.MInt4, m[3])
				sameRanges(t, "int8multirange", a.MInt8, b.MInt8, m[4])
				sameRanges(t, "nummultirange", a.MNum, b.MNum, m[5])
				sameRanges(t, "tstzrange[]", a.LTstz, b.LTstz, l[0])
				sameRanges(t, "tsrange[]", a.LTs, b.LTs, l[1])
				sameRanges(t, "stay[]", a.LDate, b.LDate, l[2])
				sameRanges(t, "int4range[]", a.LInt4, b.LInt4, l[3])
				sameRanges(t, "int8range[]", a.LInt8, b.LInt8, l[4])
				sameRanges(t, "numrange[]", a.LNum, b.LNum, l[5])
				sameRanges(t, "shifts", a.OtherMulti, b.OtherMulti, multi)
				sameRanges(t, "other numrange[]", a.OtherList, b.OtherList, list)
			}
			got, err := db.AddRangeList(a.ID, a.MTstz, a.MTs, a.MDate, a.MInt4, a.MInt8, a.MNum, a.LTstz, a.LTs, a.LDate, a.LInt4, a.LInt8, a.LNum, a.OtherMulti, a.OtherList).One(ctx)
			if err != nil {
				t.Fatalf("%v\n%v", err, a)
			}
			check(got)
			for _, f := range []gen.RangeList{a, got} {
				found, err := db.FindRangeList(id, f.MTstz, f.MTs, f.MDate, f.MInt4, f.MInt8, f.MNum, f.LTstz, f.LTs, f.LDate, f.LInt4, f.LInt8, f.LNum).One(ctx)
				if err != nil {
					t.Fatalf("%v\n%v", err, a)
				}
				check(found)
			}
			// PostgreSQL takes the multirange apart itself.
			rows, err := db.UnnestRangeList(id).All(ctx)
			if err != nil {
				t.Fatal(err)
			}
			parts := []pgrange.Range[time.Time]{}
			for _, row := range rows {
				parts = append(parts, *row.One)
			}
			sameRanges(t, "unnest", a.MTstz, parts, m[0])
		}
	}
}

// TestRangeListConditions uses them in conditions, with nil and with nothing in them.
func TestRangeListConditions(t *testing.T) {
	db := openWith(t, testdb.New(t, "schema.sql"), "UTC", "ISO, MDY")
	type numbers = []pgrange.Range[int32]
	day := pgrange.From(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	days, whole, exact := []pgrange.Range[time.Time]{day}, []pgrange.Range[int64]{}, []pgrange.Range[string]{}
	add := func(id gen.RangeListID, m numbers) error {
		_, err := db.AddRangeList(id, days, days, days, m, whole, exact, nil, nil, nil, numbers{pgrange.Of[int32](1, 3)}, nil, nil, nil, nil).One(ctx)
		return err
	}
	if err := add(1, numbers{pgrange.Of[int32](1, 3), pgrange.Of[int32](7, 9), pgrange.Of[int32](3, 5)}); err != nil {
		t.Fatal(err)
	}
	ask := func(point int32, one pgrange.Range[int32], multi numbers) string {
		r, err := db.RangeListContains(point, one, multi, one, multi, 1).One(ctx)
		if err != nil {
			return err.Error()
		}
		return fmt.Sprint(r.Point, r.Range, r.Multi, r.One, r.Part)
	}
	for _, c := range []struct{ got, want string }{
		{ask(8, pgrange.Of[int32](1, 3), numbers{pgrange.Of[int32](4, 5), pgrange.Of[int32](7, 8)}), "1 1 1 1 1"},
		{ask(5, pgrange.Of[int32](1, 6), numbers{pgrange.Of[int32](5, 8)}), "0 0 1 0 0"},
		// Nothing is in everything, so a forgotten slice must not get this far.
		{ask(5, pgrange.Of[int32](1, 6), numbers{}), "0 0 0 0 1"},
		{ask(5, pgrange.Of[int32](1, 6), nil), "RangeListContains: value of :multi: the multirange is nil"},
		{ask(5, pgrange.Of[int32](1, 6), numbers{pgrange.Empty[int32](), {}}), "RangeListContains: value of :multi, number 2: the range or one of its bounds is not set"},
		{fmt.Sprint(add(2, nil)), "AddRangeList: value of :m_int4: the multirange is nil; if it is to contain nothing, use an empty slice"},
	} {
		if !strings.HasPrefix(c.got, c.want) {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	free, err := db.FreeTime().One(ctx)
	if err != nil || free.AllRanges == nil || len(free.AllRanges) != 0 || free.None != nil {
		t.Errorf("%+v %v", free, err)
	}
}

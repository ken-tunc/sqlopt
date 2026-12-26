package roundtrip

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen/pgrange"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

type element interface {
	int32 | int64 | string | time.Time
}

// ends is what PostgreSQL must say about a stored range: lower, upper, whether
// they are included, and whether the range is empty.
type ends struct {
	lower, upper       any // nil for NULL
	lowerInc, upperInc bool
	empty              bool
}

// kind says how to make values of one type of range.
type kind[T element] struct {
	pair   func(*rand.Rand) (T, T) // in order, and more than one step apart
	next   func(T) T               // for types with steps, where PostgreSQL turns every range into [a,b)
	stored func(T) any             // what is left of the value in the database
}

func randomRange[T element](r *rand.Rand, k kind[T]) (pgrange.Range[T], ends) {
	if r.Intn(8) == 0 {
		return pgrange.Empty[T](), ends{empty: true}
	}
	from, to := k.pair(r)
	e := ends{}
	lower, upper := pgrange.Unbounded[T](), pgrange.Unbounded[T]()
	switch r.Intn(5) {
	case 0:
	case 1, 2:
		lower, e.lower, e.lowerInc = pgrange.Including(from), k.stored(from), true
	default:
		if lower, e.lower = pgrange.Excluding(from), k.stored(from); k.next != nil {
			e.lower, e.lowerInc = k.stored(k.next(from)), true
		}
	}
	switch r.Intn(5) {
	case 0:
	case 1, 2:
		upper, e.upper = pgrange.Excluding(to), k.stored(to)
	default:
		if upper, e.upper, e.upperInc = pgrange.Including(to), k.stored(to), true; k.next != nil {
			e.upper, e.upperInc = k.stored(k.next(to)), false
		}
	}
	return pgrange.New(lower, upper), e
}

// endsOf returns the same for a range that was read.
func endsOf[T element](r pgrange.Range[T]) ends {
	lower, upper, ok := r.Bounds()
	if !ok {
		return ends{empty: r.IsEmpty()}
	}
	e := ends{lowerInc: lower.Included(), upperInc: upper.Included()}
	if v, ok := lower.Value(); ok {
		e.lower = v
	}
	if v, ok := upper.Value(); ok {
		e.upper = v
	}
	return e
}

func sameValue(a, b any) bool {
	if t, ok := a.(time.Time); ok {
		u, ok := b.(time.Time)
		return ok && t.Equal(u)
	}
	return a == b
}

func (e ends) same(o ends) bool {
	return sameValue(e.lower, o.lower) && sameValue(e.upper, o.upper) && e.lowerInc == o.lowerInc && e.upperInc == o.upperInc && e.empty == o.empty
}

func inOrder(r *rand.Rand, min, max int64) (int64, int64) {
	for {
		a, b := min+r.Int63n(max-min), min+r.Int63n(max-min)
		if a+1 < b {
			return a, b
		}
	}
}

func identity[T element](v T) any { return v }

// clock is the time of a day in some zone, with nanoseconds, which PostgreSQL does not have.
func clock(r *rand.Rand, micro int64) time.Time {
	return time.UnixMicro(micro).Add(time.Duration(r.Intn(1000))).In(pick(r, time.UTC, time.FixedZone("x", 9*3600+1800), time.FixedZone("y", -11*3600)))
}

func wall(t time.Time, day bool) time.Time {
	y, m, d := t.Date()
	if day {
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), t.Nanosecond()/1000*1000, time.UTC)
}

// From 4713 BC to 294276 AD, the times that PostgreSQL has, without the last days.
var minMicro, maxMicro = time.Date(-4711, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro(), time.Date(290000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()

// moments returns two times, at least three days apart. Most are of our days.
func moments(r *rand.Rand) (time.Time, time.Time) {
	for {
		min, max := minMicro, maxMicro
		switch r.Intn(4) {
		case 0:
			min = time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
		case 1:
			max = time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
		default:
			min, max = time.Date(1850, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro(), time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
		}
		if a, b := inOrder(r, min, max); b-a > 3*24*3600*1e6 {
			return clock(r, a), clock(r, b)
		}
	}
}

var (
	int4 = kind[int32]{func(r *rand.Rand) (int32, int32) {
		a, b := inOrder(r, math.MinInt32, math.MaxInt32)
		return int32(a), int32(b)
	}, func(v int32) int32 { return v + 1 }, identity[int32]}
	int8s = kind[int64]{func(r *rand.Rand) (int64, int64) { return inOrder(r, math.MinInt64/2, math.MaxInt64/2) },
		func(v int64) int64 { return v + 1 }, identity[int64]}
	numeric = kind[string]{func(r *rand.Rand) (string, string) {
		a, b := new(big.Rat), new(big.Rat)
		for a.Cmp(b) >= 0 {
			a.SetFrac64(r.Int63()-r.Int63(), int64(math.Pow10(r.Intn(19))))
			b.SetFrac64(r.Int63()-r.Int63(), int64(math.Pow10(r.Intn(19))))
		}
		return pick(r, a.FloatString(18), a.FloatString(18), "-Infinity"), pick(r, b.FloatString(19), b.FloatString(19), "Infinity", "NaN")
	}, nil, identity[string]}
	tstz = kind[time.Time]{moments, nil, func(t time.Time) any { return time.UnixMicro(t.UnixMicro()) }}
	ts   = kind[time.Time]{moments, nil, func(t time.Time) any { return wall(t, false) }}
	date = kind[time.Time]{moments, func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }, func(t time.Time) any { return wall(t, true) }}
)

func maybeRange[T element](r *rand.Rand, k kind[T]) (*pgrange.Range[T], *ends) {
	if r.Intn(4) == 0 {
		return nil, nil
	}
	v, e := randomRange(r, k)
	return &v, &e
}

func nullEnds[T element](r *pgrange.Range[T]) *ends {
	if r == nil {
		return nil
	}
	e := endsOf(*r)
	return &e
}

// openWith connects with settings for the session.
func openWith(t *testing.T, dsn, zone, style string) *gen.DB {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("timezone", zone)
	q.Set("datestyle", style)
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	db, err := gen.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// described is what lower(), upper() and so on return. These values do not go
// through the code for ranges.
func described(t *testing.T, db *gen.DB, id gen.RangeID) [6]ends {
	t.Helper()
	d, err := db.DescribeRange(id).One(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v := reflect.ValueOf(d)
	var out [6]ends
	value := func(i int) any {
		if f := v.Field(i); !f.IsNil() {
			return f.Elem().Interface()
		}
		return nil
	}
	is := func(i int) bool { return value(i) == true }
	for i := range out {
		out[i] = ends{value(5 * i), value(5*i + 1), is(5*i + 2), is(5*i + 3), is(5*i + 4)}
	}
	return out
}

// TestRanges sends random ranges in sessions with all kinds of settings.
// PostgreSQL has to understand them, and they have to come back. If the settings
// give dates a form that is not ISO 8601, reading them has to fail.
func TestRanges(t *testing.T) {
	dsn := testdb.New(t, "schema.sql")
	n := 150
	if testing.Short() {
		n = 10
	}
	id := gen.RangeID(0)
	for i, s := range []struct{ zone, style string }{
		{"UTC", "ISO, MDY"}, {"Asia/Tokyo", "ISO, DMY"}, {"Europe/Amsterdam", "ISO, YMD"}, {"America/St_Johns", "ISO, MDY"}, {"Asia/Kathmandu", "ISO, DMY"},
		{"Asia/Tokyo", "German"}, {"UTC", "SQL, DMY"}, {"UTC", "SQL, MDY"}, {"America/New_York", "Postgres, MDY"}, {"UTC", "Postgres, DMY"},
	} {
		t.Run(s.zone+" "+s.style, func(t *testing.T) {
			db := openWith(t, dsn, s.zone, s.style)
			r := rand.New(rand.NewSource(int64(i)))
			refused := 0
			for range n {
				id++
				a := gen.Range{ID: id}
				var want [6]ends
				var null [6]*ends
				a.ATstzrange, want[0] = randomRange(r, tstz)
				a.ATsrange, want[1] = randomRange(r, ts)
				a.ADaterange, want[2] = randomRange(r, date)
				a.AInt4range, want[3] = randomRange(r, int4)
				a.AInt8range, want[4] = randomRange(r, int8s)
				a.ANumrange, want[5] = randomRange(r, numeric)
				a.OtherTstzrange, null[0] = maybeRange(r, tstz)
				a.OtherTsrange, null[1] = maybeRange(r, ts)
				a.OtherDaterange, null[2] = maybeRange(r, date)
				a.OtherInt4range, null[3] = maybeRange(r, int4)
				a.OtherInt8range, null[4] = maybeRange(r, int8s)
				a.OtherNumrange, null[5] = maybeRange(r, numeric)
				add := db.AddRange(a.ID, a.ATstzrange, a.ATsrange, a.ADaterange, a.AInt4range, a.AInt8range, a.ANumrange,
					a.OtherTstzrange, a.OtherTsrange, a.OtherDaterange, a.OtherInt4range, a.OtherInt8range, a.OtherNumrange)

				check := func(got gen.Range) {
					t.Helper()
					for i, g := range [6]ends{endsOf(got.ATstzrange), endsOf(got.ATsrange), endsOf(got.ADaterange), endsOf(got.AInt4range), endsOf(got.AInt8range), endsOf(got.ANumrange)} {
						if !g.same(want[i]) {
							t.Fatalf("%d: got %+v, want %+v\nsent %v", i, g, want[i], a)
						}
					}
					for i, g := range [6]*ends{nullEnds(got.OtherTstzrange), nullEnds(got.OtherTsrange), nullEnds(got.OtherDaterange), nullEnds(got.OtherInt4range), nullEnds(got.OtherInt8range), nullEnds(got.OtherNumrange)} {
						if (g == nil) != (null[i] == nil) || g != nil && !g.same(*null[i]) {
							t.Fatalf("other %d: got %+v, want %+v\nsent %v", i, g, null[i], a)
						}
					}
				}
				hasTime := false
				for i := range 3 {
					hasTime = hasTime || want[i].lower != nil || want[i].upper != nil || null[i] != nil && (null[i].lower != nil || null[i].upper != nil)
				}
				got, err := add.One(ctx)
				if !strings.HasPrefix(s.style, "ISO") && hasTime {
					if err == nil || !strings.Contains(err.Error(), "the session needs DateStyle ISO") {
						t.Fatalf("read %v, %v", got, err)
					}
					// The INSERT has not been undone, so go on with what is stored.
					refused++
				} else {
					if err != nil {
						t.Fatalf("%v\n%v", err, a)
					}
					check(got)
					// Every range as a condition, first as it was sent and then as it was read.
					for _, f := range []gen.Range{a, got} {
						found, err := db.FindRange(id, f.ATstzrange, f.ATsrange, f.ADaterange, f.AInt4range, f.AInt8range, f.ANumrange).One(ctx)
						if err != nil {
							t.Fatalf("%v\n%v", err, a)
						}
						check(found)
					}
				}
				for i, g := range described(t, db, id) {
					if !g.same(want[i]) {
						t.Fatalf("%d: PostgreSQL has %+v, want %+v\nsent %v", i, g, want[i], a)
					}
				}
			}
			if !strings.HasPrefix(s.style, "ISO") && refused < n/2 {
				t.Error("too few rows with a time:", refused)
			}
		})
	}
}

// TestBounds compares a bound with the same moment as a value of its own: both
// must lose the same digits.
func TestBounds(t *testing.T) {
	db := openWith(t, testdb.New(t, "schema.sql"), "Asia/Tokyo", "ISO, MDY")
	r := rand.New(rand.NewSource(7))
	for range 300 {
		at, _ := moments(r)
		got, err := db.BoundOf(at, pgrange.From(at), at, pgrange.From(at), at, pgrange.From(at)).One(ctx)
		if err != nil || got.Tstz == nil || !*got.Tstz || !*got.Ts || !*got.Date {
			t.Fatalf("%s: %v %v", at, got, err)
		}
	}
}

// TestRangeConditions finds rows by a point in time, and by a range.
func TestRangeConditions(t *testing.T) {
	db := openWith(t, testdb.New(t, "schema.sql"), "UTC", "ISO, MDY")
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	for i, period := range []pgrange.Range[time.Time]{pgrange.Of(day(1), day(10)), pgrange.From(day(5)), pgrange.Until(day(5)), pgrange.Empty[time.Time]()} {
		stay := pgrange.Of(day(i+1), day(i+3))
		if _, err := db.AddRange(gen.RangeID(i), period, period, period, pgrange.Of(int32(i), 10), pgrange.From[int64](1), pgrange.Until("1.5"), nil, nil, &stay, nil, nil, nil).One(ctx); err != nil {
			t.Fatal(err)
		}
	}
	find := func(at time.Time, part ...pgrange.Range[time.Time]) string {
		t.Helper()
		q := db.Covering(at)
		for _, p := range part {
			q.Around(p)
		}
		rows, err := q.All(ctx)
		if err != nil {
			return err.Error()
		}
		out := ""
		for _, r := range rows {
			out += fmt.Sprintf("%d %s %s; ", *r.ID, r.Next, r.Numbers)
		}
		return out
	}
	for _, c := range []struct{ got, want string }{
		{find(day(5)), "0 [2026-01-02T00:00:00Z,2026-01-04T00:00:00Z) [1,10); 1 [2026-01-03T00:00:00Z,2026-01-05T00:00:00Z) [2,10); "},
		{find(day(5), pgrange.Of(day(6), day(11))), "1 [2026-01-03T00:00:00Z,2026-01-05T00:00:00Z) [2,10); "},
		{find(day(5), pgrange.Range[time.Time]{}), "Covering: value of :part: the range or one of its bounds is not set"},
		{find(day(5), pgrange.Of(day(6), day(6))), "Covering: value of :part: the range [2026-01-06T00:00:00Z,2026-01-06T00:00:00Z) contains nothing; if that is what you want, use Empty"},
	} {
		if c.got != c.want {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	// Nothing is joined to the last row.
	rows, err := db.Covering(day(1)).All(ctx)
	if err != nil || len(rows) != 2 || *rows[1].ID != 2 || rows[1].Next == nil {
		t.Fatal(rows, err)
	}
	stay := pgrange.From(day(1))
	if _, err := db.AddRange(9, stay, stay, stay, pgrange.Of[int32](1, 2), pgrange.From[int64](1), pgrange.Until("1"), nil, nil, nil, nil, nil, nil).One(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, err = db.Covering(day(30)).All(ctx); err != nil || len(rows) != 2 || rows[1].Next != nil || rows[1].Numbers != nil {
		t.Error("nothing was joined, but got", rows, err)
	}
}

// TestUnusualRanges reads ranges that only SQL can make.
func TestUnusualRanges(t *testing.T) {
	db := openWith(t, testdb.New(t, "schema.sql"), "Asia/Tokyo", "ISO, MDY")
	read := func(tstz, ts, date, num string) string {
		r, err := db.ReadRange(tstz, ts, date, num).One(ctx)
		if err != nil {
			return err.Error()
		}
		return fmt.Sprint(r.Tstz, r.Ts, r.Date, r.Num)
	}
	for _, c := range []struct{ got, want string }{
		{read("(,)", "[a,b", "empty", "empty"), "malformed range literal"},
		{read("(,)", "[,]", "[2026-01-01,2026-01-01]", "[NaN,NaN]"), "(,) (,) [2026-01-01T00:00:00Z,2026-01-02T00:00:00Z) [NaN,NaN]"},
		{read("[2026-01-01,2026-01-01)", "(2026-01-01,2026-01-01]", "(2026-01-01,2026-01-02)", "(1,1.0)"), "empty empty empty empty"},
		{read("[2026-01-01,infinity)", "empty", "empty", "empty"), "ReadRange: "},
		{read("[2026-01-01,infinity)", "empty", "empty", "empty"), "time.Time cannot hold the bound infinity"},
		{read("empty", "[-infinity,)", "empty", "empty"), "time.Time cannot hold the bound -infinity"},
		{read("empty", "empty", "(-infinity,infinity)", "empty"), "time.Time cannot hold the bound -infinity"},
		{read("empty", "empty", "empty", "[-Infinity,1.50]"), "empty empty empty [-Infinity,1.50]"},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
}

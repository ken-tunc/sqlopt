package roundtrip

import (
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/sqlite/internal/roundtrip/gen"
)

// randomTime returns times in all zones that are often close to each other,
// or anywhere in the years that can be stored.
func randomTime(r *rand.Rand) time.Time {
	t := time.Date(2026, 12, 31, 23, 59, 58, 0, time.UTC).Add(time.Duration(r.Intn(40)) * 100 * time.Millisecond)
	switch r.Intn(4) {
	case 0:
		t = t.Add(time.Duration(r.Intn(1e9)))
	case 1:
		t = time.Date(r.Intn(10000), 1, 2, 0, 0, 0, r.Intn(1e9), time.UTC).Add(time.Duration(r.Intn(363*24)) * time.Hour)
	}
	return t.In(time.FixedZone("", (r.Intn(27)-12)*3600+r.Intn(4)*900))
}

func stored(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func day(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func storedOr[T any](v *time.Time, f func(time.Time) T) *T {
	if v == nil {
		return nil
	}
	t := f(*v)
	return &t
}

func maybeTime(r *rand.Rand) *time.Time {
	if r.Intn(3) == 0 {
		return nil
	}
	t := randomTime(r)
	return &t
}

// TestTimes checks that times come back the same, and that SQL compares and
// sorts them like Go.
func TestTimes(t *testing.T) {
	db := open(t)
	r := rand.New(rand.NewSource(7))
	var rows []gen.Time
	for i := range 1000 {
		at, other, otherDay := randomTime(r), maybeTime(r), maybeTime(r)
		a := gen.Time{ID: gen.TimeID(i), ATime: stored(at), ADay: day(at), OtherTime: storedOr(other, stored), OtherDay: storedOr(otherDay, day)}
		got, err := db.AddTime(a.ID, at, at, other, otherDay).One(ctx)
		if err != nil || !reflect.DeepEqual(a, got) {
			t.Fatalf("%v\nsent %v\nwant %+v\ngot  %+v", err, at, a, got)
		}
		if r.Intn(4) == 0 {
			at, otherDay := randomTime(r), maybeTime(r)
			if n, err := db.ChangeTime(at, otherDay, a.ID).Exec(ctx); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			a.ATime, a.OtherDay = stored(at), storedOr(otherDay, day)
		}
		rows = append(rows, a)
	}
	for range 300 {
		q := db.FindTimes()
		q.Everything() // the selection may be empty
		want := slices.Clone(rows)
		keep := func(f func(gen.Time) bool) {
			want = slices.DeleteFunc(want, func(a gen.Time) bool { return !f(a) })
		}
		a, b := randomTime(r), randomTime(r)
		if r.Intn(2) == 0 {
			q.From(a)
			keep(func(x gen.Time) bool { return !x.ATime.Before(stored(a)) })
		}
		if r.Intn(2) == 0 {
			q.Before(b)
			keep(func(x gen.Time) bool { return x.ATime.Before(stored(b)) })
		}
		if r.Intn(3) == 0 {
			q.Days(a, b)
			keep(func(x gen.Time) bool { return !x.ADay.Before(day(a)) && !x.ADay.After(day(b)) })
		}
		if r.Intn(5) == 0 {
			c := rows[r.Intn(len(rows))].ATime.Add(time.Duration(r.Intn(2)) * time.Microsecond)
			q.Is(c)
			keep(func(x gen.Time) bool { return x.ATime.Equal(stored(c)) })
		}
		switch r.Intn(3) {
		case 0:
			q.OrderBy(q.Sort.Time.Desc())
			slices.SortStableFunc(want, func(a, b gen.Time) int { return b.ATime.Compare(a.ATime) })
		case 1:
			q.OrderBy(q.Sort.Day.Asc(), q.Sort.Time.Asc())
			slices.SortStableFunc(want, func(a, b gen.Time) int {
				if c := a.ADay.Compare(b.ADay); c != 0 {
					return c
				}
				return a.ATime.Compare(b.ATime)
			})
		}
		got, err := q.All(ctx)
		if err != nil || len(got) != len(want) || len(got) > 0 && !reflect.DeepEqual(got, want) {
			t.Fatalf("%v: got %d rows, want %d", err, len(got), len(want))
		}
	}
}

func TestTimeDetails(t *testing.T) {
	db := open(t)
	now := time.Now()
	if got, err := db.AddDefault(1, now, now).One(ctx); err != nil || got.OtherTime.Sub(now).Abs() > time.Minute {
		t.Fatal(got, err)
	}
	if got, err := db.Recent(now).All(ctx); err != nil || len(got) != 1 || !got[0].At.Equal(stored(now)) || got[0].OtherDay != nil {
		t.Fatal(got, err)
	}
	for _, bad := range []time.Time{time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(9999, 12, 31, 23, 0, 0, 0, time.FixedZone("", -3600))} {
		if _, err := db.Recent(bad).All(ctx); err == nil || !strings.Contains(err.Error(), "does not have four digits") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

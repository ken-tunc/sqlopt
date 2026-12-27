package property

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

// Transactions runs random callbacks in which queries fail in every way, and which
// may ignore that. The rows of a transaction must be there exactly if nothing in it
// has failed. The extra texts insert the number :n in another way.
func Transactions(t *testing.T, db *sql.DB, placeholder string, extra ...string) {
	parallel(t)
	ctx := context.Background()
	if _, err := db.Exec("CREATE TABLE numbers (n int PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(8))
	const insert = "INSERT INTO numbers (n) VALUES (:n)"
	inserts := append([]string{insert, insert + " RETURNING n"}, extra...)
	start := func(e rt.Execer, text string, n int) *rt.State {
		q := &rt.Query{Name: "Q", Placeholder: placeholder, Params: []string{"n"}, Frags: []rt.Frag{{}, {Name: "@opt F"}}}
		before, after, ok := strings.Cut(text, ":n")
		q.Body = []rt.Node{{Kind: rt.Text, Text: before}}
		if ok {
			q.Body = append(q.Body, rt.Node{Kind: rt.Param}, rt.Node{Kind: rt.Text, Text: after})
		}
		s := rt.New(e, q)
		s.Set(0, n)
		return s
	}
	number := func(v *int) []any { return []any{v} }
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	stop, gone := errors.New("stop"), errors.New("no error, but a panic")

	rows := map[int]bool{} // what has been committed
	count := map[string]int{}
	for range 1500 {
		inside := maps.Clone(rows)
		var failed error // of the first query that did
		var log []string
		step := func(e rt.Execer) (err error) {
			n := r.Intn(200)
			var name string
			fails := false
			defer func() {
				if recover() != nil {
					err = gone
				}
				log = append(log, fmt.Sprintf("%s %d: %v", name, n, err))
				switch {
				case failed != nil:
					if err == nil || errors.Is(err, sql.ErrNoRows) || failed != gone && !errors.Is(err, failed) {
						t.Fatalf("a query ran after a failure:\n%s", strings.Join(log, "\n"))
					}
				case fails != (err != nil && !errors.Is(err, sql.ErrNoRows)):
					t.Fatalf("expected a failure: %t\n%s", fails, strings.Join(log, "\n"))
				case fails:
					failed = err
					count[name]++
				}
			}()
			switch k := r.Intn(24); {
			case k < 12:
				name = inserts[r.Intn(len(inserts))]
				fails = inside[n]
				if failed == nil {
					inside[n] = true
				}
				_, err = rt.Exec(ctx, start(e, name, n))
			case k < 16:
				name = "SELECT n FROM numbers WHERE n = :n"
				var got int
				if got, err = rt.One(ctx, start(e, name, n), number); failed == nil && (err == nil) != inside[n] || err == nil && got != n {
					t.Fatalf("%d is there: %t; got %d, %v", n, inside[n], got, err)
				}
			case k == 16:
				name, fails = "SELECT n FROM numbers", len(inside) > 1
				_, err = rt.One(ctx, start(e, name, n), number)
			case k == 17:
				name, fails = "SELECT 'x'", true
				_, err = rt.All(ctx, start(e, name, n), number)
			case k == 18:
				// The row is there, but the callback cannot read what comes back.
				n = 1000
				name, fails = insert+" RETURNING 'x'", true
				_, err = rt.One(ctx, start(e, name, n), number)
			case k == 19:
				n = 1001
				name, fails = insert+" RETURNING n+0", true
				_, err = rt.One(ctx, start(e, name, n), func(*int) []any { panic("scan") })
			case k == 20:
				name, fails = "misuse", true
				s := start(e, insert, n)
				s.Select(1)
				s.Select(1)
				_, err = rt.Exec(ctx, s)
			case k == 21:
				name, fails = "cancelled", true
				_, err = rt.Exec(cancelled, start(e, insert, n))
			default:
				name = "SELECT n FROM numbers ORDER BY n"
				_, err = rt.All(ctx, start(e, name, n), number)
			}
			return err
		}
		end := r.Intn(4)
		steps := 1 + r.Intn(6)
		err := func() (err error) {
			defer func() {
				if v := recover(); v != nil {
					err = v.(error)
				}
			}()
			return rt.InTx(ctx, db, nil, func(e rt.Execer) error {
				for range steps {
					if err := step(e); err != nil && end == 0 && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
				}
				switch end {
				case 1:
					return stop
				case 2:
					if r.Intn(4) == 0 {
						panic(stop)
					}
				}
				return nil
			})
		}()
		switch {
		case failed == nil && err == nil:
			rows = inside
			count["committed"]++
		case errors.Is(err, stop):
			count["stopped"]++
		case failed == nil || err == nil || failed != gone && !errors.Is(err, failed):
			t.Fatalf("the transaction ended with %v:\n%s", err, strings.Join(log, "\n"))
		}
		got, err := rt.All(ctx, start(db, "SELECT n FROM numbers ORDER BY n", 0), number)
		if want := slices.Sorted(maps.Keys(rows)); err != nil || !slices.Equal(got, want) {
			t.Fatalf("%v\n got %v\nwant %v\n%s", err, got, want, strings.Join(log, "\n"))
		}
		if len(rows) > 150 {
			if _, err := rt.Exec(ctx, start(db, "DELETE FROM numbers", 0)); err != nil {
				t.Fatal(err)
			}
			clear(rows)
		}
	}
	t.Log(count)
	if len(count) < 9+len(extra) {
		t.Error("not everything has happened")
	}
}

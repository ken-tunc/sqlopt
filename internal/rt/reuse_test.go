package rt

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

// stmtDriver is a driver that notices a wrong use of its statements. A text is
// the number of rows; the n-th row holds n.
type stmtDriver struct {
	t    *testing.T
	lack string // what this version of the driver does not have

	mu       sync.Mutex
	prepared int
	open     int // statements
	conns    int
}

// register returns the name under which sql.Open finds the driver.
func (d *stmtDriver) register(t *testing.T) string {
	d.t = t
	name := t.Name()
	if d.lack == "context" {
		sql.Register(name, struct{ driver.Driver }{d})
	} else {
		sql.Register(name, d)
	}
	return name
}

func (d *stmtDriver) add(n *int, by int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	*n += by
}

func (d *stmtDriver) counts() (prepared, open, conns int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.prepared, d.open, d.conns
}

var errRefused = errors.New("refused")

func (d *stmtDriver) Open(string) (driver.Conn, error) { return nil, errRefused }
func (d *stmtDriver) OpenConnector(dsn string) (driver.Connector, error) {
	if dsn == "bad" {
		return nil, errRefused
	}
	return stmtConnector{d, dsn}, nil
}

type stmtConnector struct {
	d   *stmtDriver
	dsn string
}

func (c stmtConnector) Driver() driver.Driver { return c.d }
func (c stmtConnector) Connect(context.Context) (driver.Conn, error) {
	if c.dsn == "down" {
		return nil, errRefused
	}
	c.d.add(&c.d.conns, 1)
	k := &stmtConn{d: c.d}
	if c.d.lack == "conn" {
		return struct{ driver.Conn }{k}, nil
	}
	return k, nil
}

type stmtConn struct {
	d    *stmtDriver
	open int // only one goroutine at a time may be here, as the race detector checks
}

func (c *stmtConn) Begin() (driver.Tx, error)                                    { return c, nil }
func (c *stmtConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) { return c, nil }
func (c *stmtConn) Commit() error                                                { return nil }
func (c *stmtConn) Rollback() error                                              { return nil }
func (c *stmtConn) ResetSession(context.Context) error                           { return nil }
func (c *stmtConn) IsValid() bool                                                { return true }
func (c *stmtConn) Prepare(string) (driver.Stmt, error)                          { panic("without context") }

func (c *stmtConn) Close() error {
	if c.open != 0 {
		c.d.t.Errorf("a connection was closed before %d of its statements", c.open)
	}
	c.d.add(&c.d.conns, -1)
	return nil
}

func (c *stmtConn) PrepareContext(_ context.Context, text string) (driver.Stmt, error) {
	if text == "bad" {
		return nil, errRefused
	}
	c.open++
	c.d.add(&c.d.prepared, 1)
	c.d.add(&c.d.open, 1)
	s := &stmtStmt{c: c}
	fmt.Sscan(text, &s.n)
	if c.d.lack == "stmt" {
		return struct{ driver.Stmt }{s}, nil
	}
	return s, nil
}

type stmtStmt struct {
	c            *stmtConn
	n            int
	busy, closed bool
}

func (s *stmtStmt) start() {
	if s.busy || s.closed {
		s.c.d.t.Errorf("statement used while busy (%v) or closed (%v)", s.busy, s.closed)
	}
}

func (s *stmtStmt) Close() error {
	s.start()
	s.closed = true
	s.c.open--
	s.c.d.add(&s.c.d.open, -1)
	return nil
}
func (s *stmtStmt) NumInput() int                              { return -1 }
func (s *stmtStmt) CheckNamedValue(*driver.NamedValue) error   { return nil }
func (s *stmtStmt) Exec([]driver.Value) (driver.Result, error) { panic("without context") }
func (s *stmtStmt) Query([]driver.Value) (driver.Rows, error)  { panic("without context") }
func (s *stmtStmt) ExecContext(context.Context, []driver.NamedValue) (driver.Result, error) {
	s.start()
	return driver.RowsAffected(s.n), nil
}
func (s *stmtStmt) QueryContext(_ context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.start()
	if len(args) > 0 {
		return nil, errRefused
	}
	s.busy = true
	r := &stmtRows{s: s}
	if s.c.d.lack == "rows" {
		return struct{ driver.Rows }{r}, nil
	}
	return r, nil
}

// stmtRows has another column once it runs, like a statement that SQLite
// compiles again.
type stmtRows struct {
	s *stmtStmt
	i int
}

func (r *stmtRows) Columns() []string {
	if r.i == 0 {
		return []string{"n"}
	}
	return []string{"n", "added"}
}
func (r *stmtRows) Close() error              { r.s.busy = false; return nil }
func (r *stmtRows) Next([]driver.Value) error { panic("ScanColumn is there") }
func (r *stmtRows) NextRow() error {
	if r.i++; r.i > r.s.n {
		return io.EOF
	}
	return nil
}
func (r *stmtRows) ScanColumn(_ driver.ScanContext, i int, dest any) error {
	v, ok := dest.(*int)
	if !ok {
		return errRefused
	}
	*v = r.i
	return nil
}

// TestKept compares which statements are kept with a list in the order of use.
func TestKept(t *testing.T) {
	ctx := context.Background()
	d := &stmtDriver{t: t}
	inner, _ := d.OpenConnector("")
	c, err := connector{inner}.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type call struct {
		text string
		stmt driver.Stmt
	}
	var idle []string // the last one was used last
	var running []call
	prepared, evicted, hits, twice := 0, 0, 0, 0
	for range 50000 {
		if len(running) < 3 && rand.IntN(2) == 0 {
			text := fmt.Sprint(rand.IntN(maxIdle * 5 / 4))
			s, err := c.(driver.ConnPrepareContext).PrepareContext(ctx, text)
			if err != nil {
				t.Fatal(err)
			}
			if i := slices.Index(idle, text); i >= 0 {
				idle = slices.Delete(idle, i, i+1)
				hits++
			} else {
				prepared++
			}
			running = append(running, call{text, s})
		} else if len(running) > 0 {
			i := rand.IntN(len(running))
			r := running[i]
			running = slices.Delete(running, i, i+1)
			if err := r.stmt.Close(); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(idle, r.text) {
				twice++
				continue
			}
			if idle = append(idle, r.text); len(idle) > maxIdle {
				idle = idle[1:]
				evicted++
			}
		}
		if p, open, _ := d.counts(); p != prepared || open != len(idle)+len(running) {
			t.Fatalf("%d prepared, %d open; want %d, %d idle and %d running", p, open, prepared, len(idle), len(running))
		}
	}
	if evicted == 0 || hits == 0 || twice == 0 {
		t.Errorf("not tried: %d evicted, %d hits, %d twice", evicted, hits, twice)
	}
	for _, r := range running {
		r.stmt.Close()
	}
	if err := c.Close(); err != nil {
		t.Error(err)
	}
	if _, open, conns := d.counts(); open != 0 || conns != 0 {
		t.Errorf("%d statements and %d connections left open", open, conns)
	}
}

func numbers(v *[2]int) []any { return []any{&v[0], &v[1]} }

func rowsOf(db Execer, n int, dest func(*[2]int) []any) ([][2]int, error) {
	text := Node{Kind: Text, Text: fmt.Sprint(n)}
	return All(context.Background(), New(db, &Query{Name: "Q", Frags: []Frag{{}}, Body: []Node{text}}), dest)
}

// TestConcurrentReuse evicts statements while others run, on several connections
// and in transactions. The driver reports a wrong use; run it with -race.
func TestConcurrentReuse(t *testing.T) {
	d := &stmtDriver{}
	db, err := Open(d.register(t), "")
	if err != nil {
		t.Fatal(err)
	}
	const conns = 3
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 300 {
				n := rand.IntN(maxIdle + 20)
				run := func(e Execer) error {
					got, err := rowsOf(e, n, numbers)
					if len(got) != n || n > 0 && got[n-1][0] != n {
						t.Errorf("%d rows for %d: %v", len(got), n, got)
					}
					return err
				}
				if n%3 > 0 {
					if err := run(db); err != nil {
						t.Error(err)
					}
					continue
				}
				tx, err := db.Begin()
				if err != nil {
					t.Error(err)
					return
				}
				var both sync.WaitGroup
				both.Go(func() { err = run(tx) })
				both.Go(func() {
					if err := run(tx); err != nil {
						t.Error(err)
					}
				})
				both.Wait()
				if err := errors.Join(err, tx.Commit()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if _, open, n := d.counts(); n > conns || open > n*maxIdle {
		t.Errorf("%d statements on %d connections", open, n)
	}
	if err := db.Close(); err != nil {
		t.Error(err)
	}
	if _, open, n := d.counts(); open != 0 || n != 0 {
		t.Errorf("%d statements and %d connections left open", open, n)
	}
}

func TestReuseThroughPool(t *testing.T) {
	ctx := context.Background()
	d := &stmtDriver{}
	db, err := Open(d.register(t), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	want := func(what string, n int) {
		t.Helper()
		if p, _, _ := d.counts(); p != n {
			t.Errorf("%s: prepared %d times, not %d", what, p, n)
		}
	}
	for range 3 {
		got, err := rowsOf(db, 2, numbers)
		if err != nil || !slices.Equal(got, [][2]int{{1, 1}, {2, 2}}) {
			t.Fatal(got, err)
		}
		if n, err := db.ExecContext(ctx, "2"); err != nil {
			t.Fatal(n, err)
		}
	}
	want("query and statement", 1)

	// The columns are those that the statement has when it runs.
	if _, err := rowsOf(db, 2, func(v *[2]int) []any { return []any{&v[0]} }); err == nil || !strings.Contains(err.Error(), "expected 2 destination") {
		t.Errorf("an added column was not noticed: %v", err)
	}
	// database/sql asks for the columns again to describe this error.
	rows, err := db.QueryContext(ctx, "2")
	if err != nil {
		t.Fatal(err)
	}
	var n, m int
	var wrong string
	for want := range 2 {
		if !rows.Next() || rows.Scan(&n, &wrong) == nil || rows.Scan(&n, &m) != nil || n != want+1 {
			t.Errorf("a failed Scan moved from row %d to %d", want+1, n)
		}
	}
	if rows.Next() {
		t.Error("a failed Scan added a row")
	}
	want("errors", 1)

	q := []*Query{{Name: "Q", Frags: []Frag{{}}, Body: []Node{{Kind: Text, Text: "2"}}}}
	if err := Check(ctx, db, q); err != nil {
		t.Error(err)
	}
	want("Check must not trust a kept statement", 2)
	if _, open, _ := d.counts(); open != 1 {
		t.Errorf("Check left %d statements open", open-1)
	}

	if _, err := db.QueryContext(ctx, "bad"); err != errRefused {
		t.Error(err)
	}
	if _, err := db.QueryContext(ctx, "2", 1); err != errRefused {
		t.Error(err)
	}
}

// TestOpenLeavesNothing fails if a goroutine of a pool is left.
func TestOpenLeavesNothing(t *testing.T) {
	name := (&stmtDriver{}).register(t)
	synctest.Test(t, func(t *testing.T) {
		db, err := Open(name, "")
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
	})
}

func TestOpenErrors(t *testing.T) {
	if _, err := Open("no such driver", ""); err == nil {
		t.Error("an unknown driver must be an error")
	}
	name := (&stmtDriver{}).register(t)
	if _, err := Open(name, "bad"); err != errRefused {
		t.Error(err)
	}
	db, err := Open(name, "down")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != errRefused {
		t.Error(err)
	}
	for _, lack := range []string{"context", "conn", "stmt", "rows"} {
		t.Run(lack, func(t *testing.T) {
			d := &stmtDriver{lack: lack}
			db, err := Open(d.register(t), "")
			if err == nil {
				_, err = rowsOf(db, 2, numbers)
				db.Close()
			}
			if !errors.Is(err, errDriver) {
				t.Error(err)
			}
			if _, open, conns := d.counts(); open != 0 || conns != 0 {
				t.Errorf("%d statements and %d connections left open", open, conns)
			}
		})
	}
}

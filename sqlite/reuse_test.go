package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ncruces/go-sqlite3"
	sqlitedriver "github.com/ncruces/go-sqlite3/driver"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

// These tests run the part of the generated runtime that keeps prepared
// statements on the real driver. Its own tests use a fake one.

// counter is the real driver and counts statements.
type counter struct{ sqlitedriver.SQLite }

var prepared, opened atomic.Int64

func init() { sql.Register("counting", &counter{}) }

func (c *counter) OpenConnector(dsn string) (driver.Connector, error) {
	inner, err := c.SQLite.OpenConnector(dsn)
	return countingConnector{inner}, err
}

type countingConnector struct{ driver.Connector }

func (countingConnector) Driver() driver.Driver { return &counter{} }

func (c countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return countingConn{inner.(realConn)}, nil
}

type realConn interface {
	sqlitedriver.Conn
	driver.SessionResetter
	driver.Validator
}

type countingConn struct{ realConn }

func (c countingConn) PrepareContext(ctx context.Context, text string) (driver.Stmt, error) {
	inner, err := c.realConn.PrepareContext(ctx, text)
	if err != nil {
		return nil, err
	}
	prepared.Add(1)
	opened.Add(1)
	return countingStmt{inner.(realStmt)}, nil
}

type realStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
	driver.NamedValueChecker
}

type countingStmt struct{ realStmt }

func (s countingStmt) Close() error {
	opened.Add(-1)
	return s.realStmt.Close()
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// pools returns a pool that keeps statements, one that does not, and the DSN.
func pools(t testing.TB, ddl string) (kept, plain *sql.DB, dsn string) {
	dsn = "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "app.db")) + "?_pragma=busy_timeout(0)&_pragma=synchronous(off)"
	kept, plain = must(rt.Open("counting", dsn)), must(sql.Open("sqlite3", dsn))
	t.Cleanup(func() {
		if err := errors.Join(kept.Close(), plain.Close()); err != nil {
			t.Error(err)
		}
		if n := opened.Load(); n != 0 {
			t.Errorf("%d statements left open", n)
		}
	})
	must(plain.Exec(ddl))
	return kept, plain, dsn
}

func compiled(f func()) int64 {
	before := prepared.Load()
	f()
	return prepared.Load() - before
}

// TestReuseStatements checks that the driver compiles a text again.
func TestReuseStatements(t *testing.T) {
	db := must(sql.Open("counting", "file::memory:"))
	defer db.Close()
	db.SetMaxOpenConns(1)
	n := compiled(func() {
		for range 3 {
			must(0, must(db.Query("SELECT 1")).Close())
		}
	})
	if keeps := n < 3; (Dialect{}).ReuseStatements() == keeps {
		t.Errorf("the driver keeps statements: %v (compiled %d times)", keeps, n)
	}
}

func TestReuse(t *testing.T) {
	db, _, _ := pools(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT)")
	db.SetMaxOpenConns(1)
	run := func(e rt.Execer) {
		must(e.ExecContext(ctx, "INSERT INTO t (a) VALUES (?1)", "x"))
		must(e.ExecContext(ctx, "DELETE FROM t"))
		must(0, must(e.QueryContext(ctx, "SELECT a FROM t WHERE id = ?1", 1)).Close())
	}
	if n := compiled(func() { run(db); run(db) }); n != 3 {
		t.Errorf("3 texts were compiled %d times", n)
	}
	for _, o := range []*sql.TxOptions{nil, {Isolation: sql.LevelLinearizable}} {
		if n := compiled(func() {
			tx := must(db.BeginTx(ctx, o))
			run(tx)
			run(tx)
			must(0, tx.Commit())
			run(db)
		}); n != 0 {
			t.Errorf("a transaction compiled %d known texts again", n)
		}
	}

	// A text that a transaction sees first is kept too.
	tx := must(db.Begin())
	must(tx.Exec("UPDATE t SET a = 'y'"))
	must(0, tx.Rollback())
	if n := compiled(func() { must(db.Exec("UPDATE t SET a = 'y'")) }); n != 0 {
		t.Error("compiled again after the transaction")
	}

	// A kept statement that writes must not get around a read-only transaction.
	tx = must(db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}))
	if _, err := tx.Exec("INSERT INTO t (a) VALUES (?1)", "x"); !errors.Is(err, sqlite3.READONLY) {
		t.Errorf("a kept statement wrote in a read-only transaction: %v", err)
	}
	must(0, tx.Commit())
	must(db.Exec("INSERT INTO t (a) VALUES (?1)", "x"))

	for i := range 300 {
		must(db.Exec(fmt.Sprintf("UPDATE t SET a = '%d'", i)))
	}
	if n := opened.Load(); n != 100 {
		t.Errorf("%d statements are open", n)
	}
}

// TestSchemaChanges changes the schema behind the back of kept statements.
func TestSchemaChanges(t *testing.T) {
	db, other, _ := pools(t, "CREATE TABLE t (a TEXT, b TEXT); INSERT INTO t VALUES ('a', 'b')")
	db.SetMaxOpenConns(1)
	texts := []string{"SELECT * FROM t", "SELECT t.* FROM t"}
	query := func(text string) (v [2]string, err error) {
		q := &rt.Query{Name: "Q", Frags: []rt.Frag{{}}, Body: []rt.Node{{Kind: rt.Text, Text: text}}}
		return rt.One(ctx, rt.New(db, q), func(v *[2]string) []any { return []any{&v[0], &v[1]} })
	}
	all := func(when, want string) {
		for range 2 {
			for _, text := range texts {
				v, err := query(text)
				if want == "" && (err != nil || v != [2]string{"a", "b"}) || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
					t.Errorf("%s: %s: %q, %v", when, text, v, err)
				}
			}
		}
	}
	all("at first", "")
	must(other.Exec("CREATE INDEX i ON t (b, a)"))
	all("with an index", "")
	// The first two columns are not a and b any more. Reading them into the two
	// fields would put a value into the wrong one.
	must(other.Exec("DROP TABLE t; CREATE TABLE t (a TEXT, x TEXT, b TEXT); INSERT INTO t VALUES ('a', 'x', 'b')"))
	all("with a column between", "expected 3 destination arguments")
	must(other.Exec("ALTER TABLE t DROP COLUMN x"))
	all("without it again", "")

	check := func() error {
		return rt.Check(ctx, db, []*rt.Query{{Name: "Q", Frags: []rt.Frag{{}}, Body: []rt.Node{{Kind: rt.Text, Text: texts[0]}}}})
	}
	if err := check(); err != nil {
		t.Error(err)
	}
	must(other.Exec("DROP TABLE t"))
	query(texts[1]) // the connection notices the change
	if check() == nil {
		t.Error("Check trusted a statement from before the change")
	}
	all("without the table", "no such table")
}

// TestReuseChangesNothing runs the same random calls on two databases. One keeps
// statements. The other opens a new connection for every call or transaction,
// so it cannot remember anything.
func TestReuseChangesNothing(t *testing.T) {
	const ddl = `CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT UNIQUE, n INTEGER CHECK (n < 8));`
	kept, keptAdmin, dsn := pools(t, ddl)
	kept.SetMaxOpenConns(2)
	dsn = strings.Replace(dsn, "app.db", "plain.db", 1)
	plain, plainAdmin := must(sql.Open("sqlite3", dsn)), must(sql.Open("sqlite3", dsn))
	defer plain.Close()
	defer plainAdmin.Close()
	plain.SetMaxIdleConns(0)
	must(plainAdmin.Exec(ddl))
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	code := func(err error) string {
		var e *sqlite3.Error
		if errors.As(err, &e) {
			return e.Code().Error()
		}
		return fmt.Sprint(err)
	}
	run := func(e rt.Execer, ctx context.Context, query bool, limit int, text string, args []any) (out []string) {
		if !query {
			res, err := e.ExecContext(ctx, text, args...)
			if err != nil {
				return []string{code(err)}
			}
			return []string{fmt.Sprint(must(res.RowsAffected()))}
		}
		rows, err := e.QueryContext(ctx, text, args...)
		if err != nil {
			return []string{code(err)}
		}
		defer rows.Close()
		for rows.Next() {
			var id, n sql.NullInt64
			var a sql.NullString
			if err := rows.Scan(&id, &a, &n); err != nil {
				return append(out, code(err))
			}
			if out = append(out, fmt.Sprint(id, a, n)); len(out) == limit {
				break
			}
		}
		return append(out, code(errors.Join(rows.Err(), rows.Close())))
	}
	// A statement on "extra" fails while a change of the schema has removed it.
	calls := []struct {
		query bool
		text  string
		args  int
	}{
		{true, "SELECT * FROM t ORDER BY id", 0},
		{true, "SELECT id, a, n FROM t WHERE a LIKE ?1 ORDER BY a, id", 1},
		{true, "SELECT id, a, n FROM t WHERE a = ?1 OR n > ?2 ORDER BY id LIMIT 3", 2},
		{true, "INSERT INTO t (a, n) VALUES (?1, ?2) RETURNING id, a, n", 2},
		{false, "INSERT INTO t (a, n) VALUES (?1, ?2)", 2},
		{false, "INSERT OR ROLLBACK INTO t (a, n) VALUES (?1, ?2)", 2},
		{false, "UPDATE t SET n = n + 1 WHERE a > ?1", 1},
		{false, "DELETE FROM t WHERE a = ?1 OR n = ?2", 2},
		{false, "DELETE FROM t WHERE n = 7", 0},
		{true, "SELECT id, extra, n FROM t ORDER BY id", 0},
		{false, "UPDATE t SET extra = a", 0},
	}
	changes := []string{
		"ALTER TABLE t ADD COLUMN extra TEXT", "ALTER TABLE t DROP COLUMN extra",
		"CREATE INDEX i ON t (n, a)", "DROP INDEX i", "ANALYZE",
		"DROP TABLE t; " + ddl,
	}
	var k, p rt.Execer = kept, plain
	var ktx, ptx *sql.Tx
	defer func() {
		if ktx != nil {
			ktx.Rollback()
			ptx.Rollback()
		}
	}()
	outcomes := map[string]int{}
	count := compiled(func() {
		for range 6000 {
			switch r := rand.IntN(100); {
			case r < 8 && ktx == nil:
				o := []*sql.TxOptions{nil, {ReadOnly: true}, {Isolation: sql.LevelLinearizable}}[rand.IntN(3)]
				ktx, ptx = must(kept.BeginTx(ctx, o)), must(plain.BeginTx(ctx, o))
				k, p = ktx, ptx
			case r < 16 && ktx != nil:
				var a, b error
				if r < 12 {
					a, b = ktx.Commit(), ptx.Commit()
				} else {
					a, b = ktx.Rollback(), ptx.Rollback()
				}
				if code(a) != code(b) {
					t.Fatalf("the transaction ended with %v and %v", a, b)
				}
				ktx, ptx, k, p = nil, nil, kept, plain
			case r < 20 && ktx == nil:
				change := changes[rand.IntN(len(changes))]
				_, a := keptAdmin.Exec(change)
				_, b := plainAdmin.Exec(change)
				if code(a) != code(b) {
					t.Fatalf("%s: %v and %v", change, a, b)
				}
			default:
				c := calls[rand.IntN(len(calls))]
				args := []any{fmt.Sprintf("%c%%", 'a'+rand.IntN(6)), any(rand.IntN(9))}[:c.args]
				with, limit := ctx, rand.IntN(3)
				if ktx == nil && rand.IntN(20) == 0 {
					with = cancelled
				}
				a, b := run(k, with, c.query, limit, c.text, args), run(p, with, c.query, limit, c.text, args)
				if !c.query && a[0] == sqlite3.READONLY.Error() && b[0] == sqlite3.ERROR.Error() {
					break // a write on a missing column: SQLite looks at the transaction first
				}
				if !reflect.DeepEqual(a, b) {
					t.Fatalf("%s %v (transaction: %v)\n%q with kept statements\n%q without", c.text, args, ktx != nil, a, b)
				}
				outcomes[a[len(a)-1]]++
				if ktx == nil { // a kept statement must not hold a lock
					must(keptAdmin.Exec("BEGIN EXCLUSIVE; COMMIT"))
				}
			}
		}
	})
	if count > 1000 {
		t.Errorf("%d texts were compiled, so little was reused", count)
	}
	for _, want := range []error{sqlite3.ERROR, sqlite3.CONSTRAINT, sqlite3.READONLY, sqlite3.ABORT_ROLLBACK, context.Canceled} {
		if outcomes[want.Error()] == 0 {
			t.Errorf("no call ended with %q: %v", want, outcomes)
		}
	}
}

// TestConcurrentReuse evicts statements while others run. "make sqlite" runs it
// with the race detector.
func TestConcurrentReuse(t *testing.T) {
	db, _, _ := pools(t, "CREATE TABLE t (n INTEGER); WITH RECURSIVE g(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM g WHERE i < 199) INSERT INTO t SELECT i FROM g")
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(3)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for range 150 {
				n := rand.IntN(130)
				sum := func(e rt.Execer) {
					rows, err := e.QueryContext(ctx, fmt.Sprintf("SELECT n + ?1 FROM t WHERE n >= %d ORDER BY n", n), 1000)
					if err != nil {
						t.Error(err)
						return
					}
					defer rows.Close()
					want := n
					for ; rows.Next(); want++ {
						var got int
						if err := rows.Scan(&got); err != nil || got != want+1000 {
							t.Errorf("%d instead of %d: %v", got, want+1000, err)
							return
						}
					}
					if rows.Err() != nil || want != 200 {
						t.Errorf("ended at %d: %v", want, rows.Err())
					}
				}
				if n%2 == 0 {
					sum(db)
					continue
				}
				tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
				if err != nil {
					t.Error(err)
					return
				}
				var both sync.WaitGroup // two results of one text at the same time
				both.Go(func() { sum(tx) })
				both.Go(func() { sum(tx) })
				both.Wait()
				if err := tx.Commit(); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if n := opened.Load(); n > 300 {
		t.Errorf("%d statements are open", n)
	}
}

// BenchmarkReuse compares calls with and without kept statements.
func BenchmarkReuse(b *testing.B) {
	kept, plain, _ := pools(b, `CREATE TABLE docs (id INTEGER PRIMARY KEY, org INTEGER NOT NULL, owner INTEGER NOT NULL, title TEXT NOT NULL);
CREATE TABLE shares (doc INTEGER, user INTEGER, PRIMARY KEY (doc, user));
WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM g WHERE i < 20) INSERT INTO docs SELECT i, 1, i % 2, 'doc ' || i FROM g`)
	for _, c := range []struct {
		name, text string
		args       []any
	}{
		{"get", "SELECT * FROM docs WHERE org = ?1 AND id = ?2", []any{1, 5}},
		{"search", `SELECT d.* FROM docs d WHERE d.org = ?1 AND d.title LIKE ?2
AND (d.owner = ?3 OR EXISTS (SELECT 1 FROM shares s WHERE s.doc = d.id AND s.user = ?3)) ORDER BY d.title, d.id LIMIT ?4`, []any{1, "%doc%", 1, 20}},
		{"update", "UPDATE docs SET title = ?1 WHERE org = ?2 AND id = ?3", []any{"doc 5", 1, 5}},
	} {
		for _, in := range []string{"pool", "tx"} {
			for name, db := range map[string]*sql.DB{"kept": kept, "plain": plain} {
				b.Run(c.name+"/"+in+"/"+name, func(b *testing.B) {
					var e rt.Execer = db
					if in == "tx" {
						tx := must(db.Begin())
						defer tx.Rollback()
						e = tx
					}
					for b.Loop() {
						if c.name == "update" {
							must(e.ExecContext(ctx, c.text, c.args...))
							continue
						}
						rows := must(e.QueryContext(ctx, c.text, c.args...))
						for rows.Next() {
							var id, org, owner int
							var title string
							must(0, rows.Scan(&id, &org, &owner, &title))
						}
						must(0, rows.Close())
					}
				})
			}
		}
	}
}

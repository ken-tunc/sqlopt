package sqlite

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/property"
)

var ctx = context.Background()

func open(t *testing.T, ddl string) *session {
	t.Helper()
	s, err := Dialect{}.Open(ctx, ddl)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s.(*session)
}

func database(s *session) property.DB {
	return property.DB{Dialect: Dialect{}, Session: s, Run: func(sql string, args []any) (out [][]string, err error) {
		st, _, err := s.conn.Prepare(sql)
		if err != nil {
			return nil, err
		}
		defer st.Close()
		for i, a := range args {
			if err := st.BindInt(i+1, a.(int)); err != nil {
				return nil, err
			}
		}
		for st.Step() {
			line := make([]string, st.ColumnCount())
			for i := range line {
				if line[i] = st.ColumnText(i); st.ColumnType(i) == sqlite3.NULL {
					line[i] = "NULL"
				}
			}
			out = append(out, line)
		}
		return out, st.Err()
	}}
}

func read(s *session, src string, require map[string]string) (*check.Result, error) {
	return database(s).Read(src, require)
}

func opener(t *testing.T) func(ddl string) property.DB {
	return func(ddl string) property.DB { return database(open(t, ddl)) }
}

func TestConditions(t *testing.T)  { property.Conditions(t, opener(t)) }
func TestStatements(t *testing.T)  { property.Statements(t, opener(t)) }
func TestPermissions(t *testing.T) { property.Permissions(t, opener(t)) }
func TestWhole(t *testing.T)       { property.Whole(t, opener(t)) }
func TestNulls(t *testing.T)       { property.Nulls(t, opener(t)) }
func TestSmall(t *testing.T)       { property.Small(t, opener) }
func TestWrites(t *testing.T)      { property.Writes(t, opener) }
func TestFilters(t *testing.T)     { property.Filters(t, opener(t)) }
func TestUnconnected(t *testing.T) { property.Unconnected(t, opener(t)) }
func TestConnections(t *testing.T) { property.Connections(t, opener(t)) }
func TestChildren(t *testing.T)    { property.Children(t, opener(t), false) }
func TestChildWrites(t *testing.T) { property.ChildWrites(t, opener(t)) }

func TestCatalog(t *testing.T) {
	s := open(t, `
PRAGMA foreign_keys = ON;
CREATE TABLE Orgs (Id INTEGER PRIMARY KEY);
CREATE TABLE users (org int REFERENCES orgs, nr INT NOT NULL, mail varchar(20), PRIMARY KEY (nr, org));
CREATE TABLE posts (id text PRIMARY KEY, org BIGINT NOT NULL, nr int, By_Org int REFERENCES orgs (id), f float, d Double Precision, b blob, ok boolean, at datetime, n numeric(10, 2), x,
  size int GENERATED ALWAYS AS (nr + 1), CHECK (nr > 0), FOREIGN KEY (nr, org) REFERENCES users);
CREATE TABLE strict_one (id text PRIMARY KEY, v any) STRICT;
CREATE TABLE compact (id text PRIMARY KEY) WITHOUT ROWID;
CREATE TABLE down (id INTEGER PRIMARY KEY DESC);
CREATE TABLE small (id INT PRIMARY KEY);
CREATE TABLE swapped (org int, nr int, note text DEFAULT ' union ', FOREIGN KEY (Org, Nr) REFERENCES Users (Org, Nr));
CREATE TABLE odd (id int REFERENCES recent);
CREATE TABLE lost (id INTEGER PRIMARY KEY REFERENCES nowhere);
CREATE VIEW recent AS SELECT id, org AS Tenant, nr + 1 AS next FROM posts;
CREATE VIEW names AS SELECT u.mail, r.id FROM users u JOIN recent r ON r.tenant = u.org;
CREATE VIEW everyone AS SELECT id FROM posts UNION SELECT mail FROM users;
CREATE VIEW again AS SELECT id FROM everyone;
CREATE TRIGGER t AFTER INSERT ON posts BEGIN UPDATE users SET mail = ''; END;
CREATE TRIGGER small AFTER INSERT ON small BEGIN SELECT 1; END;
CREATE TABLE "Über" (id INTEGER PRIMARY KEY);
CREATE VIEW "Ähnlich" AS SELECT id FROM "Über";
`)
	for name, want := range map[string]bool{"count": true, "total": true, "row_number": true, "lower": false} {
		if s.cat.Aggregates[name] != want {
			t.Errorf("%s: not %v", name, want)
		}
	}
	var b strings.Builder
	for _, table := range s.cat.Tables {
		fmt.Fprintf(&b, "%s key %v reads %v refs %v\n", table.Name, table.PrimaryKey, table.Reads, table.ForeignKeys)
		for _, c := range table.Columns {
			if c.Table != table.Name {
				t.Errorf("%s.%s says it is in %s", table.Name, c.Name, c.Table)
			}
			fmt.Fprintf(&b, "  %s %q = %q notnull:%t\n", c.Name, c.Type.DB, c.Type.Go, c.NotNull)
		}
	}
	if got := b.String(); got != `again key [] reads [everyone posts users] refs []
  id "" = "" notnull:false
compact key [id] reads [] refs []
  id "text" = "string" notnull:true
down key [id] reads [] refs []
  id "integer" = "int64" notnull:false
everyone key [] reads [posts users] refs []
  id "" = "" notnull:false
lost key [id] reads [] refs [{[id] nowhere []}]
  id "integer" = "int64" notnull:true
names key [] reads [posts recent users] refs []
  mail "varchar(20)" = "string" notnull:false
  id "text" = "string" notnull:false
odd key [] reads [] refs [{[id] recent []}]
  id "int" = "int64" notnull:false
orgs key [id] reads [] refs []
  id "integer" = "int64" notnull:true
posts key [id] reads [] refs [{[nr org] users [nr org]} {[by_org] orgs [id]}]
  id "text" = "string" notnull:false
  org "bigint" = "int64" notnull:true
  nr "int" = "int64" notnull:false
  by_org "int" = "int64" notnull:false
  f "float" = "float64" notnull:false
  d "double precision" = "float64" notnull:false
  b "blob" = "[]byte" notnull:false
  ok "boolean" = "bool" notnull:false
  at "datetime" = "" notnull:false
  n "numeric(10, 2)" = "" notnull:false
  x "" = "" notnull:false
  size "int" = "int64" notnull:false
recent key [] reads [posts] refs []
  id "text" = "string" notnull:false
  tenant "bigint" = "int64" notnull:false
  next "" = "" notnull:false
small key [id] reads [] refs []
  id "int" = "int64" notnull:false
strict_one key [id] reads [] refs []
  id "text" = "string" notnull:true
  v "any" = "" notnull:false
swapped key [] reads [] refs [{[org nr] users [org nr]}]
  org "int" = "int64" notnull:false
  nr "int" = "int64" notnull:false
  note "text" = "string" notnull:false
users key [nr org] reads [] refs [{[org] orgs [id]}]
  org "int" = "int64" notnull:false
  nr "int" = "int64" notnull:true
  mail "varchar(20)" = "string" notnull:false
ähnlich key [] reads [über] refs []
  id "integer" = "int64" notnull:false
über key [id] reads [] refs []
  id "integer" = "int64" notnull:true
` {
		t.Errorf("got\n%s", got)
	}
}

const small = `
CREATE TABLE a (id INTEGER PRIMARY KEY, x int, y text NOT NULL);
CREATE TABLE b (id int NOT NULL, X bigint REFERENCES a);
CREATE VIEW v AS SELECT id, y FROM a;
CREATE VIEW u AS SELECT id FROM a UNION SELECT x FROM b;
CREATE VIEW w AS SELECT id FROM v;
CREATE TRIGGER t AFTER DELETE ON b BEGIN UPDATE a SET x = 1; END;
`

func TestDescribe(t *testing.T) {
	s := open(t, small)
	for sql, want := range map[string]string{
		`SELECT a.Id, a.y AS Z, a.x + 1 AS n, b.x FROM a JOIN b ON b.id = a.id WHERE a.id = ?1 AND b.x = ?2`: "2: id<a. integer true, Z<a.y text true, n<.  false, x<b. bigint false",
		"SELECT rowid, oid AS o FROM a":         "0: id<a. integer true, o<a.id integer true",
		"SELECT id, y FROM v":                   "0: id<a. integer false, y<a. text false",
		"SELECT id FROM u":                      "0: id<.  false",
		"SELECT z.id FROM (SELECT id FROM u) z": "0: id<.  false",
		"UPDATE b SET x = ?1 RETURNING id":      "1: id<b. int true",
		"DELETE FROM a WHERE id = ?1":           "1: ",
		"SELECT 1 AS one ; ":                    "0: one<.  false",
		"SELECT value AS v FROM json_each(?1)":  "1: v<.  false",
	} {
		d, err := s.Describe(ctx, sql)
		if err != nil {
			t.Errorf("%s: %v", sql, err)
			continue
		}
		var cols []string
		for _, c := range d.Columns {
			cols = append(cols, fmt.Sprintf("%s<%s.%s %s %t", c.Name, c.Table, c.From, c.Type.DB, c.NotNull))
		}
		if got := fmt.Sprintf("%d: %s", len(d.Params), strings.Join(cols, ", ")); got != want {
			t.Errorf("%s\ngot  %s\nwant %s", sql, got, want)
		}
	}
	for sql, want := range map[string]string{
		"SELECT z FROM a":         "no such column: z",
		"SELECT \"z\" FROM a":     "no such column: \"z\"", // not a string
		"SELECT id FROM a WHERE":  "incomplete input",
		"SELECT 1; DELETE FROM a": "one statement expected",
		"INSERT INTO b (id) VALUES (?1) ON CONFLICT (id) DO NOTHING": "does not match any PRIMARY KEY or UNIQUE constraint",
	} {
		if _, err := s.Describe(ctx, sql); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

func TestCanonical(t *testing.T) {
	s := open(t, small)
	canonical := func(sql string) string {
		out, err := s.Canonical(ctx, sql, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	base := canonical("SELECT id FROM a WHERE x = ?1 AND id = 1 OR y = 'b'")
	if canonical("SELECT id FROM a WHERE ((x = ?1) AND (id = 1)) OR (y = 'b')") != base {
		t.Error("parentheses that change nothing must not matter")
	}
	for _, other := range []string{
		"SELECT id FROM a WHERE x = ?1 AND (id = 1 OR y = 'b')", "SELECT id FROM a WHERE x = ?1 AND id = 2 OR y = 'b'",
		"SELECT id FROM a WHERE x = ?1 AND id = 1 OR y = 'c'", "SELECT id FROM a WHERE x = ?2 AND id = 1 OR y = 'b'",
		"SELECT id FROM a WHERE x = ?1 AND id = 1 OR y = 'b' COLLATE NOCASE", "SELECT id FROM a",
	} {
		if canonical(other) == base {
			t.Errorf("not told apart: %s", other)
		}
	}
	if canonical("SELECT id FROM a ORDER BY y, x") == canonical("SELECT id FROM a ORDER BY y, x DESC") {
		t.Error("directions are not told apart")
	}
	// SQLite makes up names with random numbers for this one.
	many := "SELECT t1.id FROM a LEFT JOIN (a t1 LEFT JOIN a t2 ON t2.x = t1.x"
	for i := 3; i <= 6; i++ {
		many += fmt.Sprintf(" JOIN a t%d ON t%[1]d.x = t1.x", i)
	}
	if many += ") ON a.id = t6.id"; canonical(many) != canonical(many) {
		t.Error("the same statement is not equal to itself")
	}
	// What comes after the comment with these names still counts.
	if canonical(many+" WHERE a.y = 'b'") == canonical(many+" WHERE a.y = 'c'") {
		t.Error("conditions after a comment on the plan are not told apart")
	}
	if _, err := s.Canonical(ctx, "SELECT nothing FROM a", nil); err == nil {
		t.Error("an invalid statement was accepted")
	}
}

func TestTables(t *testing.T) {
	s := open(t, small)
	for sql, want := range map[string]string{
		"SELECT 1 AS one":                       "[]",
		"SELECT 1 FROM b, a, A c":               "[a b]",
		"SELECT 1 FROM v":                       "[v]",
		"SELECT count(*) FROM v":                "[v]",
		"SELECT v.id FROM v":                    "[v]",
		"SELECT id FROM w":                      "[w]", // not the view behind it
		"SELECT count(*) FROM w":                "[w]",
		"SELECT v.id FROM w, v":                 "[v w]",
		"SELECT v.id FROM v JOIN a ON a.id=1":   "[a v]",
		"DELETE FROM a WHERE id = ?1":           "[a]",
		"UPDATE b SET x = 1":                    "[b]",
		"DELETE FROM b":                         "[b]", // not what the trigger uses
		"SELECT (SELECT max(x) FROM b)":         "[b]",
		"INSERT INTO b (id) VALUES (1)":         "[b]", // not the foreign key
		"INSERT INTO a (y) SELECT y FROM v":     "[a v]",
		"SELECT 1 WHERE 1 IN (SELECT x FROM b)": "[b]",
		// SQLite reports the name of a CTE like that of a view.
		"WITH c AS MATERIALIZED (SELECT id FROM a) SELECT id FROM c": "[a]",
		"WITH c AS (SELECT count(*) AS n FROM a) SELECT n FROM c":    "[a]",
		"WITH c AS (SELECT count(*) AS n FROM v) SELECT n FROM c":    "[v]",
		"WITH c AS MATERIALIZED (SELECT id FROM w) SELECT id FROM c": "[w]",
		"WITH v AS MATERIALIZED (SELECT id FROM a) SELECT id FROM v": "[a v]", // called like a view
	} {
		got, err := s.Tables(ctx, sql, nil)
		if err != nil || fmt.Sprint(got) != want {
			t.Errorf("%s: %v %v", sql, got, err)
		}
	}
	if _, err := s.Tables(ctx, "SELECT nothing", nil); err == nil {
		t.Error("an invalid statement was accepted")
	}
}

func TestNoTables(t *testing.T) {
	for _, ddl := range []string{"", "-- nothing yet"} {
		if s := open(t, ddl); len(s.cat.Tables) != 0 {
			t.Errorf("%q: %v", ddl, s.cat.Tables)
		}
	}
}

func TestOpen(t *testing.T) {
	for ddl, want := range map[string]string{
		"CREATE TABLE": "incomplete input",
		`CREATE TABLE "ä" (id int); CREATE TABLE "Ä" (id int)`: "two tables are called ä",
		"CREATE VIEW v AS SELECT id FROM t":                    "view v: ",
		`CREATE TABLE t (id int CHECK (id > "x"))`:             "x",
	} {
		if s, err := (Dialect{}).Open(ctx, ddl); err == nil || s != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", ddl, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := (Dialect{}).Open(cancelled, small); err == nil {
		t.Error("a cancelled run went on")
	}
}

// TestQueries checks what only a real database can tell.
func TestQueries(t *testing.T) {
	s := open(t, `CREATE TABLE docs (id INTEGER PRIMARY KEY, org int NOT NULL, note text, at datetime, x);
CREATE VIEW recent AS SELECT * FROM docs;
CREATE VIEW mixed AS SELECT id FROM docs UNION SELECT id FROM users;
CREATE TABLE users (id int NOT NULL, docs int, name text NOT NULL);`)
	for _, c := range []struct{ sql, want string }{ // want is an error, or values -> columns
		{"SELECT id FROM docs WHERE org = :org", "int64 -> id int64!"},
		{`SELECT ID FROM "Docs" WHERE [Org] = :org`, "int64 -> id int64!"},
		{"SELECT `id` FROM docs WHERE org = :org", "int64 -> id int64!"},
		{"SELECT `id` FROM docs WHERE org = ?1", "write values as :name"},
		{"SELECT id FROM recent WHERE org = :org", "recent shows rows of docs"},
		{"SELECT count(*) AS n FROM recent", "recent shows rows of docs"},
		{"SELECT CAST(1 AS INTEGER) AS one FROM mixed", "mixed shows rows of docs"},
		{"SELECT nothing FROM docs WHERE org = :org", "the database rejects the query as written"},
		{"SELECT id FROM docs WHERE org = :org\n-- @opt A\nAND id = :id\n-- @opt B\nAND note LIKE :note", "int64 int64 string -> id int64!"},
		{"SELECT u.id FROM users u WHERE u.id BETWEEN :a AND :b LIMIT :n OFFSET :m", "int64 int64 int64 int64 -> id int64!"},
		// Types that SQLite does not tell.
		{"SELECT u.id FROM users u WHERE length(u.name) > :n", "cannot tell the type of :n"},
		{"SELECT u.id FROM users u WHERE length(u.name) > CAST(:n AS INTEGER)", "int64 -> id int64!"},
		{"SELECT u.id FROM users u WHERE :a IS NULL OR u.name = :a", "string -> id int64!"},
		{"SELECT u.id FROM users u WHERE u.id = :a OR u.name = :a", ":a is used as int and as text; use two values"},
		{"SELECT u.id FROM users u WHERE u.id = CAST(:a AS NUMERIC)", ":a has type NUMERIC, which is not supported"},
		{"SELECT id FROM docs WHERE org = :org AND at > :at", ":at has type datetime, which is not supported"},
		{"SELECT id FROM docs WHERE org = :org AND x > :x", "cannot tell the type of :x"},
		{"SELECT u.id + 1 AS n FROM users u", "cannot tell the type of column n"},
		{"SELECT CAST(u.id + 1 AS INTEGER) AS n, count(*) AS c, EXISTS (SELECT 1) AS e, CAST(count(*) AS REAL) AS r FROM users u GROUP BY u.id", "-> n int64 c int64! e bool! r float64!"},
		{"SELECT count(*) FROM users u", "column count(*) has no name"},
		{"SELECT x FROM docs WHERE org = :org", "cannot tell the type of column x"},
		{"SELECT at FROM docs WHERE org = :org", "column at has type datetime"},
		{"SELECT CAST(at AS VARCHAR(20)) AS at FROM docs WHERE org = :org", "int64 -> at string"},
		{"SELECT u.id FROM users u UNION SELECT u.name FROM users u", "cannot tell the type of column id"},
		{"SELECT CAST(u.id AS TEXT) AS id FROM users u UNION SELECT CAST(u.name AS TEXT) FROM users u", "-> id string"},
		{"SELECT CAST(u.id AS TEXT) AS id FROM users u UNION SELECT CAST(u.id AS INTEGER) FROM users u", "cannot tell the type of column id"},
		{"SELECT z.id FROM (SELECT id FROM users UNION SELECT name FROM users) z", "cannot tell the type of column id"},
		// NULL without rows.
		{"SELECT u.id, CAST(max(u.docs) AS INTEGER) AS m FROM users u", "-> id int64 m int64"},
		{"SELECT (SELECT u.name FROM users u LIMIT 1) AS name", "-> name string"},
		{"SELECT z.column1 AS name FROM (VALUES ((SELECT u.name FROM users u))) z", "-> name string"},
		{"SELECT z.column1 AS name FROM (VALUES ('x'), ((SELECT u.name FROM users u))) z", "cannot tell the type of column name"},
		{"SELECT CAST(z.column1 AS TEXT) AS name FROM (VALUES ('x'), ((SELECT u.name FROM users u))) z", "-> name string"},
		{"SELECT CAST(count(*) AS BOOLEAN) AS some FROM users u", "cannot tell the type of column some"},
		{"SELECT CAST(count(*) > 0 AS BOOLEAN) AS some FROM users u", "-> some bool"},
		{"SELECT u.id, count(*) over FROM users u", "-> id int64 over int64!"},
		{"SELECT u.id, CAST((SELECT max(u.docs) over LIMIT 1) AS INTEGER) AS m FROM users u", "-> id int64 m int64"},
		{"SELECT (SELECT u.id FROM users u) AS id, count(*) filter", "-> id int64 filter int64!"},
		{"SELECT u.id, (SELECT v.docs FROM users v LIMIT 1) AS name, d.id AS doc FROM users u LEFT JOIN docs d ON d.id = u.docs AND d.org = :org", "int64 -> id int64 name int64 doc int64"},
		{"SELECT (SELECT u.id FROM users v WHERE v.id = u.docs) AS id FROM users u", "-> id int64"},
		{"SELECT (SELECT u.id WHERE u.docs > 1) AS id FROM users u", "-> id int64"},
		{"SELECT u.id, CAST(decimal_sum(u.docs) AS TEXT) AS s FROM users u", "-> id int64 s string"},
		{"SELECT u.id FROM users u WHERE u.name IN (SELECT v.name FROM users v LIMIT 1, :n)", "cannot tell the type of :n"},
		{"SELECT u.id FROM users u WHERE u.id IN (SELECT z.column1 FROM (VALUES (1), (2)) z)", "-> id int64!"},
		// Writes.
		{"INSERT INTO users (id, name) VALUES (:id, :name) RETURNING (SELECT users.id FROM docs d WHERE d.org = :org) AS id", "int64 string int64 -> id int64"},
		{"INSERT INTO users (id, name, docs) VALUES (:id, :name, :docs) RETURNING *", "int64 string int64? -> id int64! docs int64 name string!"},
		{"INSERT INTO users (id, name, docs) SELECT u.id, u.name, u.docs FROM users u RETURNING CAST(id + 1 AS INTEGER) AS next", "-> next int64"},
		{"INSERT INTO users (id, name) SELECT z.column1, 'x' FROM (VALUES (1), (2)) z RETURNING id", "-> id int64!"},
		{"UPDATE users SET docs = :docs WHERE id = :id RETURNING EXISTS (SELECT 1) AS e, name", "int64? int64 -> e bool! name string!"},
		{"INSERT INTO docs (id, org) VALUES (:id, :org) ON CONFLICT (id) DO UPDATE SET note = :note WHERE docs.org = :mine RETURNING id", "int64 int64 string? int64 -> id int64!"},
		{"INSERT INTO docs (id, org) VALUES (:id, :org) ON CONFLICT (id) DO UPDATE SET note = :note WHERE docs.org = excluded.org RETURNING id", "int64 int64 string? -> id int64!"},
	} {
		res, err := read(s, c.sql, map[string]string{"docs": "org"})
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			for _, v := range res.Values {
				got += v.Type.Go + map[bool]string{true: "? ", false: " "}[v.Null]
			}
			got += "->"
			for _, col := range res.Columns {
				got += " " + col.Name + " " + col.Type.Go + map[bool]string{true: "!", false: ""}[col.NotNull]
			}
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, got, c.want)
		}
	}
}

// TestPartialIndex checks that WHERE after ON CONFLICT (...) is not taken for a condition.
func TestPartialIndex(t *testing.T) {
	s := open(t, "CREATE TABLE tags (id INTEGER PRIMARY KEY, name text, live int); CREATE UNIQUE INDEX i ON tags (name) WHERE live = 1;")
	if _, err := read(s, "INSERT INTO tags (id, name, live) VALUES (:id, :name, :live) ON CONFLICT (name) WHERE live = 1 DO UPDATE SET id = :id WHERE tags.live = 1 AND excluded.live = 1 RETURNING id", nil); err != nil {
		t.Error(err)
	}
}

// TestHiddenCTE checks that a CTE inside a view or trigger is not taken for one of the query.
func TestHiddenCTE(t *testing.T) {
	s := open(t, `CREATE TABLE docs (id INTEGER PRIMARY KEY, org int); CREATE TABLE users (id INTEGER PRIMARY KEY); CREATE TABLE log (id int);
CREATE VIEW recent AS WITH c AS (SELECT id, org FROM docs) SELECT id, org FROM c;
CREATE TRIGGER clean AFTER INSERT ON users BEGIN DELETE FROM log WHERE id IN (WITH c AS (SELECT id FROM docs) SELECT id FROM c); END;`)
	for _, sql := range []string{
		"SELECT recent.id FROM recent WHERE recent.org = :org",
		"INSERT INTO users (id) VALUES (:id) RETURNING id",
	} {
		if _, err := read(s, sql, map[string]string{"docs": "org", "recent": "org"}); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

// TestHiddenNames checks that the names of triggers and of CTEs in views can be words of the query.
func TestHiddenNames(t *testing.T) {
	s := open(t, `CREATE TABLE docs (id INTEGER PRIMARY KEY, org int, parent int); CREATE TABLE users (id INTEGER PRIMARY KEY, touched int);
CREATE VIEW recent AS WITH c AS (SELECT id, org FROM docs) SELECT id, org FROM c;
CREATE VIEW plain AS SELECT id, org FROM docs;
CREATE TRIGGER touched AFTER INSERT ON users BEGIN UPDATE docs SET parent = 1 WHERE id = new.id; END;
CREATE TRIGGER users AFTER INSERT ON users BEGIN UPDATE docs SET parent = 2 WHERE id = new.id; END;`)
	for _, sql := range []string{
		"INSERT INTO users (id, touched) VALUES (:id, 1) RETURNING id",
		"INSERT INTO users (id, touched) WITH q (x) AS (SELECT 1) SELECT x, x FROM q RETURNING id",
		"SELECT c.id FROM recent c WHERE c.org = :org",
		"SELECT plain.id, CAST(sum(plain.id) OVER plain AS int) AS n FROM plain WHERE plain.org = :org WINDOW plain AS (ORDER BY plain.id)",
	} {
		if _, err := read(s, sql, map[string]string{"docs": "org", "recent": "org", "plain": "org"}); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
	for sql, want := range map[string]bool{
		"with c as (select 1) select 1":                             true,
		"WITH a AS (SELECT 1), C(x, y)AS MATERIALIZED(SELECT":       true,
		"WITH \"c\"AS NOT MATERIALIZED (SELECT 1)":                  true,
		"WITH [c] (x) AS (SELECT 1)":                                true,
		"WITH `c` AS (SELECT 1)":                                    true,
		"WITH c (\"x)\", [y(], `z)`, ')') AS (VALUES (1, 2, 3, 4))": true,
		"WITH c AS ( WITH d AS (SELECT 1) SELECT 1)":                true,
		"SELECT 1 FROM t WINDOW c AS (ORDER BY a)":                  false,
		"INSERT INTO c (a) WITH d (x) AS (SELECT 1)":                false,
		"WITH cc AS (SELECT 1) SELECT c, 1 AS c FROM t AS c":        false,
	} {
		if got := definesCTE(sql, "c"); got != want {
			t.Errorf("%s: got %v", sql, got)
		}
	}
	if !definesCTE(`WITH "a""b" AS (SELECT 1)`, `a"b`) {
		t.Error("a quote in a name")
	}
}

// TestReplaces checks tables whose writes can delete other rows.
func TestReplaces(t *testing.T) {
	for _, c := range []struct {
		constraint string
		want       bool
	}{
		{"UNIQUE", false},
		{"UNIQUE ON CONFLICT IGNORE", false},
		{"UNIQUE ON CONFLICT REPLACE", true},
		{"UNIQUE on conflict /* * */ -- x\n replace", true},
	} {
		s := open(t, "CREATE TABLE docs (id INTEGER PRIMARY KEY, org int, slug text "+c.constraint+");")
		_, err := read(s, "INSERT INTO docs (id, org, slug) VALUES (:id, :org, :slug) RETURNING id", map[string]string{"docs": "org"})
		if got := err != nil && strings.Contains(err.Error(), "docs has ON CONFLICT REPLACE"); got != c.want || !got && err != nil {
			t.Errorf("%s: %v", c.constraint, err)
		}
		if _, err := read(s, "INSERT INTO docs (id, org, slug) VALUES (:id, :org, :slug) RETURNING id", nil); err != nil {
			t.Errorf("%s, not listed: %v", c.constraint, err)
		}
	}
}

// TestReaders checks that finding the readers of a view works with any schema,
// and leaves the views as they were.
func TestReaders(t *testing.T) {
	const views = `CREATE TABLE docs (id INTEGER PRIMARY KEY);
CREATE VIEW json_each AS SELECT id AS key FROM docs;
CREATE VIEW total AS SELECT count(*) AS n FROM json_each;`
	for _, ddl := range []string{
		views,
		"PRAGMA journal_mode = OFF;" + views,
		views + "PRAGMA query_only = ON;",
		views + "CREATE TEMP TABLE json_each (key int);",
	} {
		s := open(t, ddl)
		if got := fmt.Sprint(s.cat.Table("total").Reads); got != "[docs json_each]" {
			t.Errorf("%s\ntotal reads %s", ddl, got)
		}
		if _, err := s.Describe(ctx, "SELECT n FROM total"); err != nil {
			t.Errorf("%s\n%v", ddl, err)
		}
	}
}

// TestViews checks that a listed table cannot be read through a view that is
// not listed, and that views on views can be used.
func TestViews(t *testing.T) {
	s := open(t, `CREATE TABLE docs (id INTEGER PRIMARY KEY, org int NOT NULL);
CREATE VIEW recent AS SELECT id, org FROM docs;
CREATE VIEW newest AS SELECT id, org FROM recent;
CREATE VIEW named AS WITH w AS (SELECT id, org FROM docs) SELECT id, org FROM w;
CREATE VIEW "Übrig" AS SELECT count(*) AS n FROM named;
CREATE VIEW total AS SELECT n FROM "Übrig";`)
	for view, want := range map[string]string{"recent": "[docs]", "newest": "[docs recent]", "named": "[docs]", "übrig": "[docs named]", "total": "[docs named übrig]"} {
		if got := fmt.Sprint(s.cat.Table(view).Reads); got != want {
			t.Errorf("%s reads %s, want %s", view, got, want)
		}
	}
	// SQLite reports only docs, but the listed view is read all the same.
	if _, err := read(s, "SELECT CAST(t.n AS INTEGER) AS n FROM total t", map[string]string{"named": "org"}); err == nil || !strings.Contains(err.Error(), "total shows rows of named") {
		t.Errorf("a listed view behind another view was overlooked: %v", err)
	}
	for _, c := range []struct{ sql, want string }{
		{"SELECT n.id FROM newest n WHERE n.org = :org", ""},
		{"SELECT count(*) AS n FROM newest n JOIN recent ON TRUE WHERE n.org = :org", "recent shows rows of docs"},
		{"SELECT count(*) AS n FROM docs d JOIN named ON TRUE WHERE d.org = :org", "named shows rows of docs"},
	} {
		_, err := read(s, c.sql, map[string]string{"docs": "org", "newest": "org"})
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.sql, err)
		}
	}
}

// TestJSONTypes checks which columns can have a Go type for their documents.
func TestJSONTypes(t *testing.T) {
	s := open(t, "CREATE TABLE a (b TEXT, c text, d VARCHAR(9), e BLOB, f INTEGER)")
	got := ""
	for _, c := range s.Catalog().Tables[0].Columns {
		if c.Type.JSON {
			got += c.Name
		}
	}
	if got != "bc" {
		t.Error(got)
	}
}

// TestTransactions includes an error after which SQLite has ended the transaction
// by itself.
func TestTransactions(t *testing.T) {
	kept, _, _ := pools(t, "")
	property.Transactions(t, kept, Dialect{}.Placeholder(), "INSERT OR ROLLBACK INTO numbers (n) VALUES (:n)")
}

// TestNumbered finds the columns in which SQLite stores a new number for NULL. A
// child without a parent would get the number of any row there.
func TestNumbered(t *testing.T) {
	s := open(t, `CREATE TABLE a (id INTEGER PRIMARY KEY NOT NULL); CREATE TABLE b (id INT PRIMARY KEY NOT NULL); CREATE TABLE c (id INTEGER PRIMARY KEY) WITHOUT ROWID;
CREATE TABLE d (x INTEGER, y INTEGER, PRIMARY KEY (x, y)); CREATE TABLE e (x INTEGER NOT NULL); CREATE TABLE f (x TEXT, Id INTEGER, PRIMARY KEY (id)); CREATE VIEW v AS SELECT id FROM a;`)
	for table, want := range map[string]string{"a": "id", "b": "", "c": "", "d": "", "e": "", "f": "id", "v": ""} {
		got := s.cat.Table(table)
		if got.Numbered != want || got.View != (table == "v") {
			t.Errorf("%s: %q, view %t", table, got.Numbered, got.View)
		}
		if table == "v" {
			continue
		}
		column := got.Columns[len(got.Columns)-1].Name
		err := s.conn.Exec("INSERT INTO " + table + " (" + column + ") VALUES (NULL)")
		if n, _ := s.rows("SELECT count(" + column + ") FROM " + table); (n[0][0] == "1") != (want != "") {
			t.Errorf("%s: %s numbers, %v", table, n[0][0], err)
		}
	}
}

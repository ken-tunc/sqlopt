package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

var ctx = context.Background()

func dsn(t *testing.T) string {
	v := os.Getenv("SQLOPT_DSN")
	if v == "" {
		t.Skip("SQLOPT_DSN is not set")
	}
	return v
}

func (s *session) text(t *testing.T, sql string) string {
	t.Helper()
	var out string
	if err := s.conn.QueryRow(ctx, sql).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCatalog(t *testing.T) {
	s := open(t, `
CREATE EXTENSION citext;
CREATE SCHEMA other;
CREATE TYPE mood AS ENUM ('sad', 'ok');
CREATE TYPE other.level AS ENUM ('low');
CREATE DOMAIN email AS citext NOT NULL;
CREATE DOMAIN work AS email;
CREATE TYPE pair AS (a int, b int);
CREATE TYPE floats AS RANGE (subtype = float8);
CREATE DOMAIN stay AS daterange;
CREATE TABLE orgs (id bigint PRIMARY KEY);
CREATE TABLE other.users (org bigint REFERENCES orgs, nr int, mail work, primary key (nr, org), gone int);
ALTER TABLE other.users DROP COLUMN gone;
CREATE TABLE posts (up bigint, id uuid, org bigint NOT NULL, nr int, m mood, l other.level[], tags text[], at time, p pair, ps pair[], ds date[], bs bytea[], es email[], v int2vector, ch "char", r tstzrange, rs int4range[], mr nummultirange, mrs nummultirange[], own floats, d stay,
  PRIMARY KEY (id), FOREIGN KEY (nr, org) REFERENCES other.users (nr, org));
CREATE VIEW recent AS SELECT id, org FROM posts;
CREATE VIEW names AS SELECT u.mail, r.id FROM other.users u JOIN recent r ON r.org = u.org;
CREATE MATERIALIZED VIEW stored AS SELECT 1 AS one;
CREATE TABLE parts (id int NOT NULL) PARTITION BY LIST (id);
CREATE AGGREGATE other."Total" (int) (SFUNC = int4pl, STYPE = int);
CREATE AGGREGATE other."Äsum" (int) (SFUNC = int4pl, STYPE = int);
`)
	for name, want := range map[string]bool{"count": true, "row_number": true, "json_arrayagg": true, "total": true, "äsum": true, "lower": false} {
		if s.cat.Aggregates[name] != want {
			t.Errorf("%s: not %v", name, want)
		}
	}
	var b strings.Builder
	for _, e := range s.cat.Enums {
		fmt.Fprintf(&b, "enum %s %v\n", e.Name, e.Values)
	}
	for _, table := range s.cat.Tables {
		fmt.Fprintf(&b, "%s key %v reads %v refs %v\n", table.Name, table.PrimaryKey, table.Reads, table.ForeignKeys)
		for _, c := range table.Columns {
			if c.Table != table.Name {
				t.Errorf("%s.%s says it is in %s", table.Name, c.Name, c.Table)
			}
			fmt.Fprintf(&b, "  %s %s = %q %q array:%t notnull:%t\n", c.Name, c.Type.DB, c.Type.Go, c.Type.Enum, c.Type.Array, c.NotNull)
		}
	}
	if got := b.String(); got != `enum level [low]
enum mood [sad ok]
names key [] reads [posts recent users] refs []
  mail work = "string" "" array:false notnull:false
  id uuid = "uuid.UUID" "" array:false notnull:false
orgs key [id] reads [] refs []
  id bigint = "int64" "" array:false notnull:true
parts key [] reads [] refs []
  id integer = "int32" "" array:false notnull:true
posts key [id] reads [] refs [{[nr org] users [nr org]}]
  up bigint = "int64" "" array:false notnull:false
  id uuid = "uuid.UUID" "" array:false notnull:true
  org bigint = "int64" "" array:false notnull:true
  nr integer = "int32" "" array:false notnull:false
  m mood = "string" "mood" array:false notnull:false
  l other.level[] = "string" "level" array:true notnull:false
  tags text[] = "string" "" array:true notnull:false
  at time without time zone = "" "" array:false notnull:false
  p pair = "" "" array:false notnull:false
  ps pair[] = "" "" array:false notnull:false
  ds date[] = "" "" array:false notnull:false
  bs bytea[] = "" "" array:false notnull:false
  es email[] = "string" "" array:true notnull:false
  v int2vector = "" "" array:false notnull:false
  ch "char" = "" "" array:false notnull:false
  r tstzrange = "pgrange.Range[time.Time]" "" array:false notnull:false
  rs int4range[] = "pgrange.Range[int32]" "" array:true notnull:false
  mr nummultirange = "pgrange.Range[string]" "" array:false notnull:false
  mrs nummultirange[] = "" "" array:false notnull:false
  own floats = "" "" array:false notnull:false
  d stay = "pgrange.Range[time.Time]" "" array:false notnull:false
recent key [] reads [posts] refs []
  id uuid = "uuid.UUID" "" array:false notnull:false
  org bigint = "int64" "" array:false notnull:false
stored key [] reads [] refs []
  one integer = "int32" "" array:false notnull:false
users key [nr org] reads [] refs [{[org] orgs [id]}]
  org bigint = "int64" "" array:false notnull:true
  nr integer = "int32" "" array:false notnull:true
  mail work = "string" "" array:false notnull:false
` {
		t.Errorf("got\n%s", got)
	}
}

const small = `
CREATE TABLE a (id int PRIMARY KEY, x int, y text NOT NULL);
CREATE TABLE b (id int NOT NULL, x bigint);
CREATE VIEW v AS SELECT id FROM a;
CREATE FUNCTION hidden() RETURNS bigint LANGUAGE sql AS 'SELECT count(*) FROM a';
`

func TestDescribe(t *testing.T) {
	s := open(t, small)
	d, err := s.Describe(ctx, "SELECT a.id, a.y AS z, a.x + 1 AS n, b.x FROM a JOIN b USING (id) WHERE a.id = $1 AND b.x = $2")
	if err != nil {
		t.Fatal(err)
	}
	number, big, text := schema.Type{DB: "integer", Go: "int32"}, schema.Type{DB: "bigint", Go: "int64"}, schema.Type{DB: "text", Go: "string"}
	want := []schema.Column{{Table: "a", Name: "id", Type: number, NotNull: true}, {Table: "a", Name: "z", From: "y", Type: text, NotNull: true}, {Name: "n", Type: number}, {Table: "b", Name: "x", Type: big}}
	if fmt.Sprint(d.Columns) != fmt.Sprint(want) || fmt.Sprint(d.Params) != fmt.Sprint([]schema.Type{number, big}) {
		t.Errorf("%+v", d)
	}
	for sql, want := range map[string]string{
		"SELECT z FROM a":        `column "z" does not exist`,
		"SELECT id FROM a WHERE": "syntax error",
		// Found by the planner only.
		"INSERT INTO b (id) VALUES ($1) ON CONFLICT (id) DO NOTHING": "no unique or exclusion constraint",
		"SELECT a.id FROM a LEFT JOIN b ON TRUE FOR UPDATE":          "nullable side of an outer join",
	} {
		if _, err := s.Describe(ctx, sql); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sql, err)
		}
	}
	if _, err := s.Describe(ctx, "DELETE FROM a WHERE id = $1"); err != nil {
		t.Errorf("after an error: %v", err)
	}
	if n := s.text(t, "SELECT count(*)::text FROM pg_prepared_statements WHERE name LIKE 'sqlopt%'"); n != "0" {
		t.Errorf("%s statements left", n)
	}
}

// TestDomains plans statements whose values are domains that forbid NULL.
func TestDomains(t *testing.T) {
	s := open(t, `CREATE DOMAIN email AS text NOT NULL; CREATE DOMAIN work AS email CHECK (VALUE IS NOT NULL);
CREATE DOMAIN ints AS int[]; CREATE DOMAIN small AS int; CREATE TABLE a (id int, mail email, job work, lists ints[], n small);
CREATE FUNCTION pick(anyelement, anyelement) RETURNS anyelement LANGUAGE sql AS 'SELECT coalesce($1, $2)';`)
	d, err := s.Describe(ctx, "INSERT INTO a (id, mail, job) VALUES ($1, $2, $3)")
	if err != nil {
		t.Fatal(err)
	}
	if want := []schema.Type{{DB: "integer", Go: "int32"}, {DB: "email", Go: "string"}, {DB: "work", Go: "string"}}; !slices.Equal(d.Params, want) {
		t.Error(d.Params)
	}
	if _, err := s.Describe(ctx, "INSERT INTO a (mail) VALUES ($1) ON CONFLICT (id) DO NOTHING"); err == nil || !strings.Contains(err.Error(), "no unique or exclusion constraint") {
		t.Error(err)
	}
	// Both arguments must have the same type, and int is not small.
	if d, err := s.Describe(ctx, "SELECT id FROM a WHERE n = pick(n, $1)"); err != nil || d.Params[0].DB != "small" {
		t.Errorf("%+v %v", d, err)
	}
	if c := s.cat.Column("a", "lists"); c.Type.Go != "" {
		t.Errorf("an array of arrays is not supported, got %+v", c)
	}
}

// TestSearchPath reads a schema the way pg_dump writes it.
func TestSearchPath(t *testing.T) {
	for _, set := range []string{"SELECT pg_catalog.set_config('search_path', '', false)", "SET search_path = ''"} {
		s := open(t, set+"; CREATE TABLE public.a (id int);")
		if _, err := s.Describe(ctx, "SELECT id FROM a"); err != nil {
			t.Errorf("%s: %v", set, err)
		}
	}
	open(t, "\\restrict a1B2\n\nCREATE TABLE a (id int);\n\n\\unrestrict a1B2\r\n")
	s := open(t, "CREATE SCHEMA app; SET search_path = app; CREATE TABLE a (id int);")
	if _, err := s.Describe(ctx, "SELECT id FROM a"); err != nil {
		t.Errorf("a search path that was chosen is lost: %v", err)
	}
}

// TestNoTables opens schemas without tables. PostgreSQL still lists the keys of
// its own tables.
func TestNoTables(t *testing.T) {
	for _, ddl := range []string{"", "-- nothing yet", "CREATE TYPE mood AS ENUM ('sad', 'ok');", "CREATE TABLE t ();"} {
		s := open(t, ddl)
		if len(s.cat.Tables) != 0 {
			t.Errorf("%q: %v", ddl, s.cat.Tables)
		}
		if _, err := s.Describe(ctx, "SELECT 1 AS one"); err != nil {
			t.Errorf("%q: %v", ddl, err)
		}
	}
}

// TestPartitions checks that partitions are not a way around require.
func TestPartitions(t *testing.T) {
	s := open(t, `CREATE TABLE ev (org int NOT NULL, id int) PARTITION BY LIST (org);
CREATE TABLE ev_1 PARTITION OF ev FOR VALUES IN (1);
CREATE TABLE base (id int); CREATE TABLE child (org int NOT NULL) INHERITS (base);
CREATE TABLE sibling (x int) INHERITS (base); CREATE VIEW siblings AS SELECT id FROM sibling; CREATE VIEW bases AS SELECT id FROM base;
CREATE TABLE tag (k int); CREATE TABLE mixed () INHERITS (base, tag);`)
	for _, c := range []struct{ sql, table, want string }{
		{"SELECT id FROM ev_1", "ev", "ev_1 shows rows of ev,"},
		{"SELECT id FROM base", "child", "base shows rows of child,"},
		{"SELECT id FROM bases", "child", "bases shows rows of child,"},
		{"SELECT id FROM base", "tag", "base shows rows of tag,"}, // those of mixed
		{"SELECT id FROM sibling", "child", ""},
		{"SELECT id FROM siblings", "child", ""},
		{"SELECT id FROM ev WHERE org = :org", "ev", ""},
	} {
		_, err := read(s, c.sql, map[string]string{c.table: "org"})
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.sql, err)
		}
	}
	if got := s.cat.Table("ev").Reads; fmt.Sprint(got) != "[ev_1]" {
		t.Error(got)
	}
}

// TestPartitionedKey refers to a table with partitions, which PostgreSQL lists too.
func TestPartitionedKey(t *testing.T) {
	s := open(t, `CREATE TABLE ev (id int PRIMARY KEY) PARTITION BY RANGE (id);
CREATE TABLE ev_1 PARTITION OF ev FOR VALUES FROM (0) TO (10) PARTITION BY RANGE (id);
CREATE TABLE ev_1a PARTITION OF ev_1 FOR VALUES FROM (0) TO (5);
CREATE TABLE r (ev int REFERENCES ev, k int, part int REFERENCES ev_1) PARTITION BY LIST (k);
CREATE TABLE r_1 PARTITION OF r FOR VALUES IN (1);`)
	for _, table := range []string{"r", "r_1"} {
		if got := fmt.Sprint(s.cat.Table(table).ForeignKeys); got != "[{[ev] ev [id]} {[part] ev_1 [id]}]" {
			t.Errorf("%s: %s", table, got)
		}
	}
}

// TestSecurity looks at what the schema says about row-level security, and at ways
// around it.
func TestSecurity(t *testing.T) {
	s := open(t, `CREATE SCHEMA "App"; CREATE TABLE plain (id int); CREATE VIEW v AS SELECT id FROM plain; CREATE MATERIALIZED VIEW m AS SELECT id FROM plain;
CREATE TABLE "App"."Tasks" (id int); ALTER TABLE "App"."Tasks" ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON "App"."Tasks" USING (id = 1);
CREATE TABLE no_policy (id int); ALTER TABLE no_policy ENABLE ROW LEVEL SECURITY;
CREATE TABLE off (id int); CREATE POLICY p ON off USING (id = 1);
CREATE TABLE all_read (id int); ALTER TABLE all_read ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON all_read USING (true);
CREATE TABLE all_write (id int); ALTER TABLE all_write ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON all_write USING (id = 1) WITH CHECK (true);
CREATE TABLE one_role (id int); ALTER TABLE one_role ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON one_role TO pg_monitor USING (true);
CREATE TABLE limited (id int); ALTER TABLE limited ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON limited USING (true); CREATE POLICY q ON limited AS RESTRICTIVE USING (id = 1);
CREATE TABLE only_limits (id int); ALTER TABLE only_limits ENABLE ROW LEVEL SECURITY; CREATE POLICY q ON only_limits AS RESTRICTIVE USING (id = 1);
CREATE TABLE half (id int); ALTER TABLE half ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON half USING (true); CREATE POLICY q ON half AS RESTRICTIVE FOR SELECT USING (id = 1);
CREATE TABLE new_only (id int); ALTER TABLE new_only ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON new_only USING (true); CREATE POLICY q ON new_only AS RESTRICTIVE WITH CHECK (id = 1);
CREATE TABLE ev (id int) PARTITION BY LIST (id); CREATE TABLE ev_1 PARTITION OF ev FOR VALUES IN (1);
ALTER TABLE ev ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON ev USING (id = 1);
CREATE VIEW tasks_owner AS SELECT id FROM "App"."Tasks"; CREATE VIEW tasks_invoker WITH (security_invoker) AS SELECT id FROM "App"."Tasks";
CREATE VIEW tasks_not WITH (security_invoker = off) AS SELECT id FROM "App"."Tasks"; CREATE VIEW tasks_nested WITH (security_invoker = true) AS SELECT id FROM tasks_owner;
CREATE VIEW ev_invoker WITH (security_invoker) AS SELECT id FROM ev_1; CREATE VIEW ev_above WITH (security_invoker) AS SELECT id FROM ev;
CREATE TABLE heir (org int) INHERITS (plain);`)
	guarded := map[string]bool{}
	for name, want := range map[string]string{
		"plain": "plain", "v": "v view", "m": "m view", "Tasks": `"App"."Tasks" guarded`, "no_policy": "no_policy open", "off": "off", "all_read": "all_read open", "all_write": "all_write open",
		"one_role": "one_role guarded", "limited": "limited guarded", "only_limits": "only_limits open", "half": "half open", "new_only": "new_only open",
		"ev": "ev guarded", "ev_1": "ev_1 below partition", "heir": "heir below", "tasks_owner": "tasks_owner view", "tasks_invoker": "tasks_invoker view invoker", "tasks_not": "tasks_not view",
	} {
		x := s.cat.Table(name)
		got := x.Path
		for _, f := range []struct {
			on   bool
			name string
		}{{x.View, " view"}, {x.Invoker, " invoker"}, {x.Below, " below"}, {x.Partition, " partition"}, {x.Guarded, " guarded"}, {x.Open, " open"}} {
			if f.on {
				got += f.name
			}
		}
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
		guarded[name] = x.Guarded
	}
	for sql, want := range map[string]string{
		`SELECT id FROM "Tasks"`:       "",
		"SELECT id FROM ev":            "",
		"SELECT id FROM tasks_invoker": "",
		"SELECT id FROM tasks_owner":   "tasks_owner shows rows of Tasks without its row-level security",
		"SELECT id FROM tasks_not":     "tasks_not shows rows of Tasks",
		"SELECT id FROM tasks_nested":  "tasks_nested shows rows of Tasks",
		"SELECT id FROM ev_1":          "ev_1 shows rows of ev",
		"SELECT id FROM ev_above":      "",
		"SELECT id FROM ev_invoker":    "ev_invoker shows rows of ev",
	} {
		if strings.Contains(sql, "asks") {
			if _, err := s.conn.Exec(ctx, `SET search_path = public, "App"`); err != nil {
				t.Fatal(err)
			}
		}
		qs, err := query.Parse("q.sql", "-- name: Q :many\n"+sql, query.Options{Lex: Dialect{}.Lex(), Guarded: guarded})
		if err != nil {
			t.Fatal(err)
		}
		_, err = check.Query(ctx, s, "q.sql", qs[0], check.Options{Placeholder: "$", Classes: schema.Classes{Guarded: guarded}})
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %v, want %q", sql, err, want)
		}
	}
}

func TestCanonical(t *testing.T) {
	s := open(t, small)
	number := []schema.Type{{DB: "integer"}}
	canonical := func(sql string) string {
		out, err := s.Canonical(ctx, sql, number)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	base := canonical("SELECT id FROM a WHERE x = $1 AND id = 1 OR y = 'b'")
	if canonical("SELECT id FROM a WHERE ((x = $1) AND (id = 1)) OR (y = 'b')") != base {
		t.Error("parentheses that change nothing must not matter")
	}
	for _, other := range []string{"SELECT id FROM a WHERE x = $1 AND (id = 1 OR y = 'b')", "SELECT id FROM a WHERE x = $1 AND id = 2 OR y = 'b'", "SELECT id FROM a"} {
		if canonical(other) == base {
			t.Errorf("not told apart: %s", other)
		}
	}
	if _, err := s.Canonical(ctx, "SELECT nothing FROM a", nil); err == nil {
		t.Error("an invalid statement was accepted")
	}
	if n := s.text(t, "SELECT count(*)::text FROM pg_proc WHERE proname = 'sqlopt_probe'"); n != "0" {
		t.Errorf("%s functions left", n)
	}
}

func TestTables(t *testing.T) {
	s := open(t, small)
	for sql, want := range map[string]string{
		"SELECT 1":                            "[]",
		"SELECT 1 FROM b, a, a c":             "[a b]",
		"SELECT 1 FROM v":                     "[v]",
		"DELETE FROM a WHERE id = $1":         "[a]",
		"SELECT (SELECT max(x) FROM b)":       "[b]",
		"INSERT INTO a (id) SELECT id FROM v": "[a v]",
	} {
		got, err := s.Tables(ctx, sql, []schema.Type{{DB: "integer"}})
		if err != nil || fmt.Sprint(got) != want {
			t.Errorf("%s: %v %v", sql, got, err)
		}
	}
	if _, err := s.Tables(ctx, "SELECT nothing", nil); err == nil {
		t.Error("an invalid statement was accepted")
	}
}

func TestOpen(t *testing.T) {
	for _, c := range []struct{ dsn, ddl, want string }{
		{"", "", "SQLOPT_DSN is not set"},
		{"postgres://%", "", "cannot parse"},
		{"postgres://localhost:1/x", "", "connect"},
		{dsn(t), "CREATE TABLE", "syntax error"},
		{dsn(t), "CREATE TABLE t (id int); CREATE SCHEMA s; CREATE TABLE s.t (x int)", "two schemas have a table t"},
	} {
		if s, err := (Dialect{DSN: c.dsn}).Open(ctx, c.ddl); err == nil || s != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v", c.dsn, c.ddl, err)
		}
	}
	// Nothing stays behind, not even after a cancelled run.
	cancelled, cancel := context.WithCancel(ctx)
	s, err := Dialect{DSN: dsn(t)}.Open(cancelled, small)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	name := s.(*session).name
	if err := s.Close(); err != nil {
		t.Error(err)
	}
	conn, err := pgx.Connect(ctx, dsn(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var left bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&left); err != nil || left {
		t.Errorf("%s is still there: %v", name, err)
	}
	if err := s.Close(); err == nil {
		t.Error("closing twice must be an error")
	}
}

// TestReuseStatements checks that the driver prepares a text only once itself.
func TestReuseStatements(t *testing.T) {
	name, _, _ := Dialect{}.Driver()
	db, err := sql.Open(name, dsn(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	uses := 0
	for range 3 { // the statement counts how often it ran before
		if err := db.QueryRow("SELECT coalesce(sum(generic_plans + custom_plans), 0) FROM pg_prepared_statements WHERE statement LIKE '%coalesce(sum(%'").Scan(&uses); err != nil {
			t.Fatal(err)
		}
	}
	if keeps := uses > 1; (Dialect{}).ReuseStatements() == keeps {
		t.Errorf("the driver keeps statements: %v (%d uses)", keeps, uses)
	}
}

// TestQueries checks what only a real database can tell.
func TestQueries(t *testing.T) {
	s := open(t, "CREATE TABLE docs (id int PRIMARY KEY, org int NOT NULL, note text);\nCREATE VIEW recent AS SELECT * FROM docs;\nCREATE TABLE users (id int NOT NULL, docs int);")
	for _, c := range []struct{ sql, want string }{
		{"SELECT id FROM docs WHERE org = :org", ""},
		{"SELECT id FROM recent WHERE org = :org", "recent shows rows of docs"},
		{"SELECT nothing FROM docs WHERE org = :org", "the database rejects the query as written"},
		{"SELECT id FROM docs WHERE org = :org\n-- @opt A\nAND id = :id\n-- @opt B\nAND note = :note", ""},
		{"SELECT u.id FROM users u\n-- @opt A\nJOIN docs d ON d.id = u.docs AND d.org = :org\nORDER BY\n-- @opt B\nu.docs,\nu.id", ""},
		// The fragment changes what the rest means.
		{"SELECT id FROM docs WHERE org = :org\n-- @opt A\nAND id = :id\n-- @opt B\nAND note = :id::text", ":id is integer in the whole query but text with B; add a cast"},
		{"SELECT max(u.id) AS m FROM users u ORDER BY\n-- @opt A\nu.id", "rejects the query as written"},
		{"SELECT DISTINCT u.id FROM users u ORDER BY\n-- @sort A\nu.id,\n-- @sort B\nu.docs", "rejects the query as written"},
		{"SELECT u.id FROM users u WHERE $$ OR $$ <> ''\n-- @opt A\nAND u.id = 1", ""},
		// A permission below a count, also in PostgreSQL's other notation for count(d).
		{"SELECT u.id FROM users u WHERE u.id IN (SELECT count(*) FROM users d WHERE (\n-- @opt A\nd.id = 1\n-- @opt B\nOR d.id = 2))", "count(...) is computed from rows"},
		{"SELECT u.id FROM users u WHERE u.id IN (SELECT d.count FROM users d WHERE (\n-- @opt A\nd.id = 1\n-- @opt B\nOR d.id = 2))", "count(...) is computed from rows"},
		{"SELECT u.id FROM users u WHERE u.id IN (SELECT d.docs FROM users d WHERE (\n-- @opt A\nd.id = 1\n-- @opt B\nOR d.id = 2))", ""},
		// OVERLAPS and similar operators bind in ways that sqlopt does not know.
		{"SELECT u.id FROM users u WHERE E'\\' OR ' <> ''\n-- @opt A\nAND /* /* OR */ OR */ u.id = 1", ""},
		{"SELECT u.id FROM users u WHERE u.id = 1 IS NOT NULL\n-- @opt A\nAND NOT u.id = 2 IS NULL", ""},
	} {
		_, err := read(s, c.sql, map[string]string{"docs": "org"})
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s\n%v", c.sql, err)
		}
	}
}

// TestJSONTypes checks which columns can have a Go type for their documents.
func TestJSONTypes(t *testing.T) {
	s := open(t, "CREATE DOMAIN document AS jsonb; CREATE TABLE a (b json, c jsonb, d document, e bytea, f text, g jsonb[])")
	got := ""
	for _, c := range s.Catalog().Tables[0].Columns {
		if c.Type.JSON {
			got += c.Name
		}
	}
	if got != "bcd" {
		t.Error(got)
	}
}

// TestRangeTypes checks the types of the bounds, and that a point is not taken for a range.
func TestRangeTypes(t *testing.T) {
	s := open(t, "CREATE DOMAIN stay AS daterange; CREATE TABLE a (id int4range PRIMARY KEY, b int8range, c numrange, d tsrange, e tstzrange, f daterange, g stay, h int4multirange, i int, j stay[], k int4multirange[], l datemultirange)")
	got := ""
	for _, c := range s.Catalog().Tables[0].Columns {
		got += fmt.Sprintf("%s %s %s %t %t\n", c.Name, c.Type.Go, c.Type.Range, c.Type.Array, c.Type.Multi)
	}
	if got != `id pgrange.Range[int32] int4 false false
b pgrange.Range[int64] int8 false false
c pgrange.Range[string] numeric false false
d pgrange.Range[time.Time] timestamp false false
e pgrange.Range[time.Time] timestamptz false false
f pgrange.Range[time.Time] date false false
g pgrange.Range[time.Time] date false false
h pgrange.Range[int32] int4 false true
i int32  false false
j pgrange.Range[time.Time] date true false
k   false false
l pgrange.Range[time.Time] date false true
` {
		t.Error(got)
	}
	if ids, err := schema.FindIDs(s.Catalog(), nil); err != nil || len(ids) != 0 {
		t.Error("a range is no ID", ids, err)
	}
	for sql, want := range map[string]string{
		"SELECT i FROM a WHERE e @> $1":              "timestamptz",
		"SELECT i FROM a WHERE e @> $1::timestamptz": "",
		"SELECT i FROM a WHERE i <@ $1::int4range":   "int4",
	} {
		if d, err := s.Describe(ctx, sql); err != nil || d.Params[0].Range != want {
			t.Errorf("%s: %+v %v", sql, d, err)
		}
	}
	for sql, want := range map[string]string{
		"SELECT k FROM a":                 "column k has type int4multirange[], which is not supported",
		"SELECT i FROM a WHERE k = :k":    ":k has type int4multirange[], which is not supported",
		"SELECT array_agg(h) AS h FROM a": "column h has type int4multirange[], which is not supported",
	} {
		if _, err := read(s, sql, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

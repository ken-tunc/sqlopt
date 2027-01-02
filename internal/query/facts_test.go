package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func must(t *testing.T, sql string) *Query {
	t.Helper()
	qs, err := Parse("q.sql", "-- name: Q :many\n"+sql, pg)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return qs[0]
}

func TestUses(t *testing.T) {
	columns := map[string]string{"a": "id x n", "b": "id a_id y", "c": "id"}
	has := func(table, column string) bool {
		return slices.Contains(strings.Fields(columns[table]), column)
	}
	for _, c := range []struct{ sql, want string }{
		// Compared with a column.
		{"SELECT 1 FROM a WHERE id = :p", "a.id"},
		{"SELECT 1 FROM a WHERE :p = id", "a.id"},
		{"SELECT 1 FROM a z WHERE z.id = :p", "a.id"},
		{"SELECT 1 FROM a z WHERE :p = z.id", "a.id"},
		{"SELECT 1 FROM a z WHERE :p = z.id AND x", "a.id"},
		{"SELECT 1 FROM a z WHERE (:p = z.id)", "a.id"},
		{"SELECT 1 FROM a z WHERE z.id <> :p AND z.x != :q AND z.n < :r AND z.id > :s AND z.x <= :t AND z.n >= :u", "a.id a.x a.n a.id a.x a.n"},
		{"SELECT 1 FROM a WHERE id = :p::int", "a.id"},
		{"SELECT 1 FROM a WHERE id = :p::numeric(1)::s.int AND x = :q", "a.id a.x"},
		{"SELECT 1 FROM a WHERE :p::int = id", "a.id"},
		{"SELECT 1 FROM a WHERE :p::numeric(1) = id AND :q::int[1] = x", "a.id a.x"},
		{"SELECT 1 FROM a WHERE EXISTS (SELECT 1 FROM b) AND id = :p", "a.id"},
		{"SELECT 1 FROM b WHERE EXISTS (SELECT 1 FROM a) AND id = :p", "b.id"},
		{"SELECT 1 FROM a WHERE :p <> 1 AND id < :q", "- a.id"},
		{"SELECT 1 FROM a WHERE id IN (CASE WHEN :p THEN 1 END)", "-"},
		{"SELECT 1 FROM a WHERE id IS DISTINCT FROM :p", "a.id"},
		{"SELECT 1 FROM a WHERE id IS NOT DISTINCT FROM :p", "a.id"},
		{"SELECT 1 FROM a WHERE NOT id = :p", "a.id"},
		{"SELECT 1 FROM a JOIN b ON b.a_id = :p", "b.a_id"},
		{"SELECT 1 FROM a, b WHERE y = :p", "b.y"},
		{"SELECT 1 FROM a, b WHERE id = :p", "a.id"},
		{"SELECT 1 FROM s.a WHERE a.id = :p", "a.id"},
		{"SELECT 1 FROM a WHERE EXISTS (SELECT 1 FROM b WHERE a.id = :p AND x = :q AND y = :r)", "a.id a.x b.y"},
		{"SELECT 1 FROM b WHERE EXISTS (SELECT 1 FROM a WHERE id = :p)", "a.id"},
		{"SELECT 1 FROM a UNION SELECT 1 FROM b WHERE id = :p", "b.id"},
		{"SELECT 1 FROM a WHERE id = :p UNION SELECT 1 FROM b", "a.id"},
		{"SELECT 1 FROM a WHERE x = :p AND n = :p", "a.x,a.n"},
		{"UPDATE a SET x = 1 WHERE id = :p", "a.id"},
		{"DELETE FROM a WHERE id = :p", "a.id"},
		// Limits of BETWEEN.
		{"SELECT 1 FROM a WHERE id BETWEEN :p AND :q", "a.id a.id"},
		{"SELECT 1 FROM a z WHERE z.id NOT BETWEEN :p::int AND :q::int AND z.x = :r", "a.id a.id a.x"},
		{"SELECT 1 FROM a WHERE id BETWEEN 1 AND :p AND x BETWEEN :q AND 2", "a.id a.x"},
		{"SELECT 1 FROM a WHERE id + 1 BETWEEN :p AND :q", "- -"},
		{"SELECT 1 FROM a WHERE id BETWEEN :p + 1 AND :q", "- -"},
		{"SELECT 1 FROM a WHERE id BETWEEN 1 AND 2 AND :p", "-"},
		{"SELECT 1 FROM a WHERE x AND :p", "-"},
		// Lists.
		{"SELECT 1 FROM a WHERE id = ANY(:p)", "a.id[]"},
		{"SELECT 1 FROM a WHERE id = SOME(:p)", "a.id[]"},
		{"SELECT 1 FROM a WHERE id <> ALL(:p::int[])", "a.id[]"},
		{"SELECT 1 FROM a WHERE id IN (:p)", "a.id"},
		{"SELECT 1 FROM a WHERE a.id IN (:p, f(1), (2), :q::int)", "a.id a.id"},
		{"SELECT 1 FROM a WHERE id NOT IN (:p, :q)", "a.id a.id"},
		{"SELECT 1 FROM a WHERE x AND (id) IN (:p)", "-"},
		// Not the column itself.
		{"SELECT 1 FROM a WHERE id + 1 = :p", "-"},
		{"SELECT 1 FROM a WHERE 1 + id = :p", "-"},
		{"SELECT 1 FROM a WHERE 1 + a.id = :p", "-"},
		{"SELECT 1 FROM a WHERE :p = id + 1", "-"},
		{"SELECT 1 FROM a WHERE :p = a.id::text", "-"},
		{"SELECT 1 FROM a WHERE :p = id[1]", "-"},
		{"SELECT 1 FROM a WHERE :p = id(1)", "-"},
		{"SELECT 1 FROM a WHERE id = :p + 1", "-"},
		{"SELECT 1 FROM a WHERE id = :p::int + 1", "-"},
		{"SELECT 1 FROM a WHERE id = 1 + :p", "-"},
		{"SELECT 1 FROM a WHERE 1 + :p = id", "-"},
		{"SELECT 1 FROM a WHERE id = -:p", "-"},
		{"SELECT 1 FROM a WHERE id = :p[1]", "-"},
		{"SELECT 1 FROM a WHERE id + :p", "-"},
		{"SELECT 1 FROM a WHERE 1 + id IN (:p)", "-"},
		{"SELECT 1 FROM a WHERE id IN (:p + 1)", "-"},
		{"SELECT 1 FROM a WHERE id = f(:p)", "-"},
		{"SELECT 1 FROM a WHERE id = ANY(f(:p))", "-"},
		{"SELECT 1 FROM a WHERE id = ANY(:p || :q)", "- -"},
		{"SELECT 1 FROM a WHERE ANY(:p)", "-"},
		{"SELECT 1 FROM a WHERE 1 + id = ANY(:p)", "-"},
		{"SELECT 1 FROM a WHERE (id, :p) = 1", "-"},
		{"SELECT 1 FROM a WHERE id IN ((:p))", "-"},
		{"SELECT 1 FROM a WHERE id IN (SELECT y FROM b LIMIT 1, :p)", "-"},
		{"SELECT 1 FROM a WHERE id LIKE :p", "-"},
		{"SELECT 1 FROM a WHERE id LIKE (:p)", "-"},
		{"SELECT 1 FROM a WHERE id = 1 LIMIT :p", "-"},
		{"SELECT 1 FROM a WHERE 1 = :p AND 'id' = :q AND :r = 1 AND :s = :t", "- - - - -"},
		{"SELECT :p", "-"},
		{"SELECT extract(year FROM :p)", "-"},
		{"SELECT f(DISTINCT FROM :p)", "-"},
		{"SELECT f(NOT DISTINCT FROM :p) FROM a", "-"},
		{"SELECT 1 FROM a WHERE zz = :p AND b.id = :q AND s.a.id = :r", "- - -"},
		{"SELECT 1 FROM (SELECT 1) q WHERE id = :p", "-"},
		// Another column with the same name.
		{"SELECT 1 FROM a WHERE (a.r).id = :p AND r[1].id = :q", "- -"},
		{"SELECT 1 FROM a WHERE EXISTS (SELECT 1 FROM (SELECT y AS id FROM b) q WHERE id = :p AND a.id = :q)", "- a.id"},
		{"SELECT 1 FROM a WHERE EXISTS (SELECT 1 FROM f(1) q WHERE q.id = :p AND id = :q)", "- -"},
		{"SELECT 1 FROM a JOIN (SELECT 1) q ON TRUE WHERE x = :p", "a.x"},
		{"SELECT 1 FROM a AS z(x, id) WHERE z.id = :p AND id = :q", "- -"},
		{"WITH a AS (SELECT y AS id FROM b WHERE y = :p) SELECT 1 FROM a WHERE id = :q", "b.y -"},
		{"WITH a AS (SELECT * FROM a WHERE id = :p) SELECT 1 FROM a WHERE id = :q", "a.id -"},
		{"WITH RECURSIVE a AS (SELECT 1 AS id UNION SELECT id FROM a WHERE id = :p), b AS (SELECT 1 FROM b WHERE y = :q) SELECT 1", "- -"},
		{"WITH w AS (SELECT 1) SELECT 1 FROM w, a WHERE a.id = :p", "a.id"},
		{"SELECT 1 FROM a WHERE id = :p AND EXISTS (WITH a AS (SELECT 1) SELECT 1 FROM a)", "a.id"},
		// Stored in a column.
		{"INSERT INTO a (id, x) VALUES (:p, :q)", "a.id! a.x!"},
		{"INSERT INTO a (id, x) VALUES (:p, :q), (:r::int, 1), (f(:s), 1 + :t), (:u + 1, -:v)", "a.id! a.x! a.id! - - - -"},
		{"INSERT INTO s.a AS z (id) OVERRIDING SYSTEM VALUE VALUES (:p) RETURNING id", "a.id!"},
		{"INSERT INTO a (id) VALUES (1, :p)", "-"},
		{"INSERT INTO a (x['k'], id) VALUES (:p, :q)", "-! a.id!"},
		{"INSERT INTO a VALUES (:p)", "-"},
		{"INSERT INTO a (id) VALUES :p, (:q)", "- -"},
		{"INSERT INTO a (id) SELECT :p", "-"},
		{"INSERT INTO a (id) VALUES (:p) ON CONFLICT (id) DO UPDATE SET x = :q WHERE a.id = :r", "a.id! a.x! a.id"},
		{"INSERT INTO s.a AS z (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE z.id = :p AND excluded.x = :q AND b.id = :r", "a.id a.x -"},
		{"INSERT INTO a (id) SELECT a.y FROM b a WHERE a.id = :p ON CONFLICT (id) DO UPDATE SET x = 1 WHERE a.id = :q AND a.zz = :r", "b.id a.id -"},
		{"UPDATE b SET y = :p, a_id = :q::int, id = 1 + :r, (y, id) = (:s, 1) WHERE id = :t", "b.y! b.a_id! - - b.id"},
		{"UPDATE a z SET x = :p, n = coalesce(:q, n) FROM b WHERE z.id = :r", "a.x! - a.id"},
		{"WITH w AS (INSERT INTO a (x) VALUES (:p) RETURNING id) SELECT 1 FROM w", "a.x!"},
	} {
		var got []string
		for _, uses := range must(t, strings.TrimSpace(c.sql)).Uses(has) {
			var list []string
			for _, u := range uses {
				if u.Line != 2 {
					t.Errorf("%s: line %d", c.sql, u.Line)
				}
				s := u.Table + "." + u.Column
				if u.Column == "" {
					s = "-"
				}
				if u.List {
					s += "[]"
				}
				if u.Stored {
					s += "!"
				}
				list = append(list, s)
			}
			got = append(got, strings.Join(list, ","))
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, g, c.want)
		}
	}
}

func TestTables(t *testing.T) {
	q := must(t, "WITH w AS (INSERT INTO s.a (x) VALUES (1) RETURNING id) SELECT 1 FROM w JOIN b z ON z.id IN (SELECT id FROM c)")
	got := q.Tables()
	delete(got, "")
	if g := fmt.Sprint(got); g != "map[a:true b:true c:true w:true]" {
		t.Error(g)
	}
}

func TestInserts(t *testing.T) {
	for sql, want := range map[string]string{
		"INSERT INTO a (x, y) VALUES (1, 2)":         "[x y] true",
		"INSERT INTO a VALUES (1, 2)":                "[] true",
		"INSERT INTO b (x) SELECT y FROM a":          "[] false",
		"UPDATE a SET x = 1 WHERE y = :y":            "[] false",
		"UPDATE OR REPLACE a SET x = 1 WHERE y = :y": "[] false",
		"WITH w AS (INSERT INTO a (x) VALUES (1) RETURNING x) INSERT INTO b (z) SELECT x FROM w": "[x] true",
		"WITH w AS (INSERT INTO a (x) VALUES (1) RETURNING x) INSERT INTO a (z) SELECT x FROM w": "[z x] true",
	} {
		columns, ok := must(t, sql).Inserts("a")
		if got := fmt.Sprint(columns, ok); got != want {
			t.Errorf("%s: %s, want %s", sql, got, want)
		}
	}
}

// TestRowNumbers checks that SQLite finds the row number of the innermost table,
// and other databases a column of that name further out.
func TestRowNumbers(t *testing.T) {
	has := func(table, column string) bool { return table == "a" && column != "y" }
	const inner = "SELECT 1 FROM a WHERE EXISTS (SELECT 1 FROM b WHERE "
	for _, c := range []struct{ sql, pg, lite string }{
		{inner + "rowid = :v)", "a.rowid", "."},
		{inner + "_rowid_ = :v)", "a._rowid_", "."},
		{inner + "oid = :v)", "a.oid", "."},
		{inner + "x = :v)", "a.x", "a.x"},
		{inner + "a.rowid = :v)", "a.rowid", "a.rowid"},
		{"SELECT 1 FROM a WHERE rowid = :v", "a.rowid", "a.rowid"},
		{"SELECT 1 FROM a WHERE EXISTS (SELECT 1 WHERE rowid = :v)", "a.rowid", "a.rowid"},
	} {
		for _, bare := range []bool{false, true} {
			want := c.pg
			if bare {
				want = c.lite
			}
			qs, err := Parse("q.sql", "-- name: Q :many\n"+c.sql, Options{Lex: LexOptions{BareColumns: bare}})
			if err != nil {
				t.Fatal(err)
			}
			if u := qs[0].Uses(has)[0][0]; u.Table+"."+u.Column != want {
				t.Errorf("%s (%v): %s.%s, want %s", c.sql, bare, u.Table, u.Column, want)
			}
		}
	}
}

func TestChanges(t *testing.T) {
	for sql, want := range map[string]bool{
		"UPDATE a SET x = 1 WHERE y = :y":           true,
		"UPDATE a SET (z, x) = (1, 2) WHERE y = :y": true,
		"UPDATE a SET z = x WHERE x = :y":           false,
		"UPDATE b SET x = 1 WHERE y = :y":           false,
		"INSERT INTO a (x) VALUES (1)":              false,
		"SELECT x FROM a":                           false,
	} {
		if got := must(t, sql).Changes("a", "w", "x"); got != want {
			t.Errorf("%s: %v", sql, got)
		}
	}
}

func TestNulls(t *testing.T) {
	for _, c := range []struct{ sql, want string }{ // which of a, b can become NULL
		{"SELECT 1 FROM a", ""},
		{"SELECT 1 FROM a JOIN b ON b.x = a.x", ""},
		{"SELECT 1 FROM a LEFT JOIN b ON b.x = a.x", "b"},
		{"SELECT 1 FROM a RIGHT JOIN b ON b.x = a.x", "a"},
		{"SELECT 1 FROM a FULL JOIN b ON b.x = a.x", "a b"},
		{"SELECT 1 FROM a LEFT JOIN (SELECT 1 FROM b) z ON TRUE", "a b"},
		{"SELECT 1 FROM a LEFT JOIN f(1) z ON TRUE", "a b"},
		{"WITH w AS (SELECT 1 FROM b) SELECT 1 FROM a LEFT JOIN w ON TRUE", "a b"},
		{"WITH w AS (SELECT 1 FROM b) SELECT 1 FROM a LEFT JOIN b ON TRUE", "b"},
		{"SELECT 1 FROM (SELECT 1 FROM c LEFT JOIN a ON TRUE) z, b", "a"},
		{"SELECT 1 FROM a UNION SELECT 1 FROM b", "a b"},
		{"SELECT 1 FROM a WHERE EXISTS (SELECT 1 FROM b UNION SELECT 1 FROM b)", ""},
		{"SELECT 1 FROM a GROUP BY ROLLUP (x)", "a b"},
		{"SELECT 1 FROM a GROUP BY CUBE (x)", "a b"},
		{"SELECT 1 FROM a GROUP BY GROUPING SETS ((x), ())", "a b"},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING x", ""},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING old.x", "a b"},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING new.x", "a b"},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING old, new", ""},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING \"old\".x", "a b"},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING a.new.x", ""},
		{"UPDATE a SET x = 1 WHERE x = :p RETURNING WITH (OLD AS o) o.x", "a b"},
	} {
		q := must(t, c.sql)
		var got []string
		for _, table := range []string{"a", "b"} {
			if q.MayBeNull(table, anyColumn) {
				got = append(got, table)
			}
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.sql, g, c.want)
		}
	}
}

func TestValueTypes(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{"SELECT CAST(:a AS varchar(20)), CAST(:b AS double precision), CAST(:c + 1 AS int), f(:d AS int), CAST (:e AS s.int)", "varchar ( 20 ),double precision,,,s . int"},
		{"SELECT 1 FROM t WHERE a LIKE :a AND a NOT LIKE :b AND a GLOB :c AND a MATCH :d AND a REGEXP :e", "text,text,text,text,text"},
		{"SELECT 1 FROM t WHERE a LIKE :a || 'x' AND a LIKE -:b AND a = :c", ",,"},
		{"SELECT cast, :a AS n", ""},
		{"SELECT 1 FROM t LIMIT :a OFFSET :b", "integer,integer"},
		{"SELECT 1 FROM t LIMIT :a + 1", ""},
	} {
		var got []string
		for _, uses := range must(t, c.sql).Uses(func(_, _ string) bool { return false }) {
			got = append(got, uses[0].Type)
		}
		if g := strings.Join(got, ","); g != c.want {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, g, c.want)
		}
	}
}

func TestResultTypes(t *testing.T) {
	for _, c := range []struct {
		sql, want string
		combined  bool
	}{
		{"SELECT CAST(a AS int), CAST(a AS char(3)) AS b, CAST(a AS int) c, CAST(a AS int) + 1, a FROM t", "int,char ( 3 ),int,,", false},
		{"SELECT CAST(CAST(a AS int) AS text), cast, \"cast\"(a AS int) FROM t", "text,,", false},
		{"SELECT count(*), count(a) + 1, count(*) FILTER (WHERE a) AS n, exists (SELECT 1), EXISTS (SELECT 1) = a, max(a), coalesce(a, 0), count FROM t", "integer,,integer,boolean,,,,", false},
		{"SELECT 1, cast", ",", false},
		{"SELECT CAST(a AS int), CAST(b AS int) FROM t UNION SELECT CAST(a AS int), b FROM t", "int,", true},
		{"SELECT a FROM t UNION SELECT CAST(a AS int) FROM t", "", true},
		{"SELECT CAST(a AS INTEGER) FROM t UNION SELECT count(*) FROM t", "integer", true},
		{"SELECT CAST(a AS int) FROM t UNION ALL VALUES ('x')", "", true},
		{"INSERT INTO t (a) SELECT 1 UNION VALUES (2) RETURNING CAST(a AS text)", "text", true},
		{"SELECT CAST(a AS int), 1 FROM t UNION SELECT CAST(a AS int) FROM t", ",", true},
		{"SELECT CAST(z.a AS int) FROM (SELECT a FROM t EXCEPT SELECT a FROM u) z", "int", true},
		{"SELECT CAST(a AS int) FROM t WHERE a IN (SELECT 1 INTERSECT SELECT 2)", "int", false},
		{"INSERT INTO t (a) SELECT CAST(b AS int) FROM u RETURNING CAST(a AS text)", "text", false},
		{"INSERT INTO t (a, b) SELECT a, b FROM u RETURNING CAST(a AS text)", "text", false},
		{"INSERT INTO t (a, b) SELECT a, b FROM u UNION SELECT 1, 2 RETURNING CAST(a AS text)", "text", true},
		{"INSERT INTO t (a) SELECT 1 FROM t JOIN u ON t.a = u.a UNION SELECT b FROM match RETURNING CAST(a AS text)", "text", true},
		{"INSERT INTO t (a) SELECT CAST(b AS int) FROM u RETURNING *, a", ",,", false},
		{"SELECT CAST(a AS int), 1 FROM t UNION SELECT CAST(a AS int) FROM t", "", true},
		{"SELECT DISTINCT CAST(a AS int) FROM t", "int", false},
		{"SELECT z.a FROM (VALUES (1), (2)) z", "", true},
		{"SELECT z.a FROM (VALUES (1, 2)) z", "", false},
		{"WITH z AS (VALUES (1), (2)) SELECT z.a FROM z", "", true},
		{"SELECT z.a FROM (WITH y AS (SELECT 1) VALUES (1), (2)) z", "", true},
		{"SELECT z.a FROM (WITH x AS (SELECT 1), y AS (SELECT 2) SELECT a FROM y) z", "", false},
		{"SELECT a, b FROM t WHERE a IN (VALUES (1), (2))", ",", false},
		{"INSERT INTO t (a) VALUES (1), (2) RETURNING a", "", false},
		{"WITH z AS (SELECT 1) INSERT INTO t (a) VALUES (1), (2) RETURNING a", "", false},
		{"SELECT CAST(a AS boolean), CAST(a + 1 AS bool), CAST(count(*) AS BOOLEAN), CAST((a = 1) + 1 AS bool) FROM t", ",,,", false},
		{"SELECT CAST(a = 1 AS boolean), CAST(NOT a AS BOOL), CAST(:a AS bool), CAST(EXISTS (SELECT 1) AS bool), CAST(TRUE AS bool) FROM t", "boolean,BOOL,bool,bool,bool", false},
		{"SELECT CAST(CASE WHEN a = 1 THEN 2 END AS bool), CAST(CASE a WHEN 1 THEN 2 END = 2 AS bool), CAST(:a + 1 AS bool) FROM t", ",,", false},
		{"SELECT a, offset AS x, count(*) FROM t", ",,integer", false},
		{"SELECT CAST((end + CASE WHEN a AND b THEN 2 END) AS bool) FROM t", "", false},
		{"SELECT CAST(1 + NOT a BETWEEN b BETWEEN 0 AND 1 AND 2 AS bool) FROM t", "", false},
		{"INSERT INTO t (a) SELECT z.a FROM (VALUES (1), (2)) z RETURNING a", "", false},
		{"INSERT INTO t (a) WITH y AS (SELECT 1) VALUES (1), (2) RETURNING a", "", false},
		{"WITH z AS (VALUES (1), (2)) UPDATE t SET a = 1 FROM z WHERE t.a = :a RETURNING a", "", false},
		{"INSERT INTO t (a) VALUES (1) RETURNING (SELECT z.a FROM (VALUES (1), (2)) z)", "", true},
		{"SELECT a FROM t WHERE a IN (SELECT z.a FROM (VALUES (1), (2)) z)", "", false},
		{"SELECT a FROM t WHERE EXISTS (SELECT 1 FROM (SELECT 1 UNION SELECT 2) z)", "", false},
		{"SELECT CAST(a AS int), t.* FROM t", ",,", false},
	} {
		q := must(t, c.sql)
		if got := strings.Join(q.ResultTypes(strings.Count(c.want, ",")+1), ","); got != c.want || q.Combined() != c.combined {
			t.Errorf("%s\ngot  %s %t\nwant %s", c.sql, got, q.Combined(), c.want)
		}
	}
}

// anyColumn is a schema whose tables a, b and c have every column.
func anyColumn(table, _ string) bool { return table == "a" || table == "b" || table == "c" }

// TestBareColumns checks what SQLite allows: columns next to an aggregate, and
// subqueries whose column keeps its origin.
func TestBareColumns(t *testing.T) {
	lite := Options{Lex: LexOptions{BareColumns: true}}
	for _, c := range []struct{ sql, want string }{ // which of a, b can become NULL
		{"SELECT 1 FROM a", ""},
		{"SELECT x, max(y) FROM a", "a"},
		{"SELECT x, \"max\"(y) FROM a", "a"},
		{"SELECT x, max FROM a", ""},
		{"SELECT x, upper(y) FROM a", ""},
		{"SELECT x, max(y) FROM a GROUP BY x", ""},
		{"SELECT x FROM a ORDER BY count(*)", "a"},
		{"SELECT x FROM a HAVING count(*) > 0", "a"},
		{"SELECT x, sum(y) OVER () FROM a", ""},
		{"SELECT x, sum(y) FILTER (WHERE x) OVER () FROM a", ""},
		{"SELECT x, sum(y) FILTER (WHERE x) FROM a", "a"},
		{"SELECT x, sum(y) OVER w FROM a WINDOW w AS (ORDER BY x)", ""},
		{"SELECT x, sum(y) over FROM a", "a"},
		{"SELECT sum(y) over, x FROM a", "a"},
		{"SELECT a.x, (SELECT max(a.y) over WHERE TRUE) FROM a", "a"},
		{"SELECT a.x, (SELECT max(a.y) over GROUP BY 1) FROM a", "a"},
		{"SELECT a.x, (SELECT max(a.y) over HAVING TRUE) FROM a", "a"},
		{"SELECT a.x, (SELECT max(a.y) over ORDER BY 1) FROM a", "a"},
		{"SELECT a.x, (SELECT max(a.y) over LIMIT 1) FROM a", "a"},
		{"SELECT a.x, (SELECT max(a.y) OVER \"limit\") FROM a WINDOW \"limit\" AS (ORDER BY y)", ""},
		{"SELECT (SELECT x FROM a), count(*) filter", "a"},
		{"SELECT 1, count(*) filter", ""},
		{"SELECT z.column1 FROM (VALUES ((SELECT x FROM a))) z", "a"},
		{"WITH w AS (SELECT 1) VALUES ((SELECT x FROM a))", "a"},
		{"SELECT z.column1 FROM (VALUES (1), ((SELECT x FROM a))) z", "a"},
		{"SELECT x FROM a JOIN (VALUES (1)) z ON TRUE", ""},
		{"INSERT INTO b (x) VALUES ((SELECT x FROM a)) RETURNING x", ""},
		{"WITH w AS (SELECT y FROM b) SELECT x FROM a", ""},
		{"SELECT x, max(y) FROM f(1)", "a b"},
		{"WITH w AS (SELECT 1 FROM b) SELECT x, max(y) FROM w", "a b"},
		{"WITH w AS (SELECT max(y) FROM b) SELECT x FROM a", "b"},
		{"SELECT x FROM a JOIN (SELECT max(y) FROM b) z ON TRUE", "b"},
		{"SELECT x FROM a WHERE x = (SELECT max(y) FROM b)", "b"},
		{"SELECT x, (SELECT count(*) FROM b) FROM a", "b"},
		{"SELECT x, 1 + (SELECT max(b.y) FROM b) FROM a", "b"},
		{"SELECT x, 1 + (SELECT max(y) FROM b) FROM a", "a b"},
		{"SELECT x, 1 + (SELECT max(f(b.y)) FROM b) FROM a", "b"},
		{"SELECT x, 1 + (SELECT max(z.y) FROM b) FROM a z", "a b"},
		{"SELECT x, 1 + (SELECT max(1) FROM b) FROM a", "b"},
		{"SELECT x FROM a UNION SELECT max(y) FROM b", "a b"},
		{"SELECT 1 FROM c WHERE x IN (SELECT y FROM a UNION SELECT max(y) FROM b)", "b"},
		{"SELECT 1 FROM c WHERE x IN (SELECT max(y) FROM a UNION SELECT y FROM b GROUP BY y)", "a"},
		{"SELECT (SELECT x FROM a)", "a"},
		{"SELECT DISTINCT (SELECT x FROM a), 1 FROM b", "a"},
		// A column of the query around the subquery.
		{"SELECT (SELECT b.x FROM a) FROM b", "a b"},
		{"SELECT (SELECT b.x WHERE FALSE) FROM b", "b"},
		{"SELECT (SELECT x WHERE FALSE) FROM b", "b"},
		{"SELECT (SELECT DISTINCT ((b.x)) AS z FROM a) FROM b", "a b"},
		{"SELECT (SELECT ALL b.x z FROM a) FROM b", "a b"},
		{"SELECT (SELECT b.x) FROM b", ""},
		{"SELECT (SELECT b.x + 1 FROM a) FROM b", "a"},
		{"SELECT (SELECT 1 FROM a WHERE b.x) FROM b", "a"},
		{"SELECT (SELECT 1 FROM a ORDER BY b.x LIMIT 1) FROM b", "a"},
		{"SELECT (SELECT z.x FROM a) FROM (SELECT x FROM b) z", "a b"},
		{"INSERT INTO b (x) VALUES (1) RETURNING (SELECT b.x FROM a)", "a b"},
		{"SELECT 1, ((SELECT x FROM a)) AS z FROM b", "a"},
		{"SELECT ALL (SELECT x FROM a)", "a"},
		{"SELECT", ""},
		{"SELECT 1 + (SELECT x FROM a) FROM b", ""},
		{"SELECT 1 FROM b WHERE (SELECT x FROM a)", ""},
		{"SELECT (1), x FROM a", ""},
		{"UPDATE b SET x = 1 WHERE x = :p RETURNING (SELECT x FROM a)", "a"},
		{"SELECT 1 FROM b JOIN (SELECT (SELECT x FROM a)) z ON TRUE", "a"},
	} {
		qs, err := Parse("q.sql", "-- name: Q :many\n"+c.sql, lite)
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		var got []string
		for _, table := range []string{"a", "b"} {
			if qs[0].MayBeNull(table, anyColumn) {
				got = append(got, table)
			}
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.sql, g, c.want)
		}
	}
	if must(t, "SELECT x, max(y), (SELECT x FROM a) FROM a").MayBeNull("a", anyColumn) {
		t.Error("other databases do not allow this")
	}
}

func TestNeverNull(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{"SELECT count(*), a, exists (SELECT 1), count, count(b) + 1, sum(a) FROM t", "x.x..."},
		{"SELECT count(*) AS n, count(*) n, count(*) + 1 AS n, count(*) n n FROM t", "xx.."},
		{"SELECT coalesce(a, 0), coalesce(a, 'x'), coalesce(a, b), coalesce(a, 1 + 0), coalesce(0) FROM t", "xx..."},
		{"SELECT count(*) FILTER (WHERE a), count(*) OVER (ORDER BY a) AS n, count(*) OVER w, count(*) FILTER (WHERE a) OVER () FROM t", "xx.x"},
		{"SELECT CAST(count(*) AS int) AS n, CAST(a AS int), CAST(coalesce(a, 0) AS int), CAST(count(*) + 1 AS int), CAST(CAST(count(*) AS a) AS b) FROM t", "x.x.x"},
		{"SELECT DISTINCT count(*), a FROM t", "x."},
		{"SELECT ALL count(*), a FROM t", "x."},
		{"SELECT DISTINCT ON (a, b) count(*), a FROM t", "x."},
		{"WITH w AS (SELECT a) SELECT a, count(*) FROM t", ".x"},
		{"SELECT count(*) FROM t UNION SELECT a FROM t", "."},
		{"SELECT a FROM t UNION SELECT count(*) FROM t", "."},
		{"SELECT count(*) FROM t UNION ALL VALUES (NULL)", "."},
		{"SELECT count(*) FROM t UNION ALL (SELECT max(a) FROM t)", "."},
		{"SELECT count(*) = (SELECT 1), a FROM t", ".."},
		{"INSERT INTO t (a) SELECT count(*) FROM t RETURNING a", "."},
		{"INSERT INTO t (a) SELECT count(*) FROM match RETURNING a", "."},
		{"INSERT INTO t (a) SELECT count(*) FROM u match RETURNING a", "."},
		{"INSERT INTO t (a) SELECT count(*) FROM u * RETURNING a", "."},
		{"INSERT INTO t (a) SELECT count(*) FROM u JOIN v ON u.a = v.a CROSS JOIN match RETURNING a", "."},
		{"INSERT INTO t (a) SELECT count(*) FROM u JOIN v ON u.a = v.a, match RETURNING a", "."},
		{"INSERT INTO t (a) SELECT count(*) FROM u JOIN v ON u.a = v.a, w * RETURNING a", "."},
		{"INSERT INTO t (a) SELECT 1 FROM t JOIN u ON t.a = u.a UNION SELECT count(*) FROM match RETURNING a", "."},
		{"INSERT INTO t (a) VALUES (1) RETURNING EXISTS (SELECT 1), a", "x."},
		{"(SELECT count(*) FROM t)", "."},
		{"SELECT \"count\"(*), max(a), count (*) FROM t", "x.x"},
	} {
		got := ""
		for _, x := range must(t, c.sql).NeverNull(len(c.want)) {
			got += map[bool]string{true: "x", false: "."}[x]
		}
		if got != c.want {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, got, c.want)
		}
	}
	if got := must(t, "SELECT count(*), t.* FROM t").NeverNull(3); slices.Contains(got, true) {
		t.Error("a * hides the positions")
	}
}

// TestTruth checks what is a bool in Go after CAST(... AS BOOLEAN) in SQLite,
// which leaves other numbers as they are.
func TestTruth(t *testing.T) {
	for sql, want := range map[string]bool{
		":a": true, "TRUE": true, "false": true, "NOT a": true, "NOT a + 1": true, "EXISTS (SELECT 1)": true,
		"a = 1": true, "a == 1": true, "a=-1": true, "a <> b + 1": true, "(a = 1)": true, "((:a))": true,
		"a IS NULL": true, "a IS NOT NULL": true, "a IS b": true, "a IS NOT b + 1": true, "a BETWEEN 1 AND 2": true, "a NOT BETWEEN 1 AND 2": true,
		"a IN (1)": true, "a NOT IN (1, 2)": true, "a LIKE b": true, "a NOT LIKE b": true,
		"a GLOB b": true, "a NOT GLOB b": true, "a ISNULL": true, "a NOTNULL": true, "a NOT NULL": true, "a + 1 NOT NULL": true,
		"a = 1 AND b IN (1) OR NOT c": true, "a AND b": true, "a OR b + 1": true, "CAST(a = 1 AS bool)": true, "a = like": true,
		"a": false, "1": false, "a + 1": false, "count(*)": false, "-TRUE": false, "1 + TRUE": false, ":a + 1": false,
		"(a = 1) + 1": false, "(a)": false, "(SELECT a = 1)": false, "(a AND b) + 1": false,
		"1 + NOT a = b": false, "1 + EXISTS (SELECT 1)": false, "CAST(a AS bool)": false, "a = b IN (1) + 1": false,
		"a = b ISNULL + 1": false, "a = b NOTNULL + 1": false, "a = b NOT NULL + 1": false,
		"like": false, "like(a, b) + 1": false, "1 + like(a, b)": false, "glob": false, "1 + glob(a, b)": false, "1 + NOT glob(a, b)": false, "1 + NOT a": false, "match": false, "1 + match": false,
		"CASE WHEN a = 1 THEN 2 END": false, "CASE a WHEN 1 THEN 2 END = 2": false,
	} {
		got := must(t, "SELECT CAST("+sql+" AS BOOLEAN(1)) FROM t").ResultTypes(1)[0] != ""
		if got != want {
			t.Errorf("%s: %t", sql, got)
		}
	}
}

// TestFixed tells the direction of a sort key from a column with such a name.
func TestFixed(t *testing.T) {
	for _, c := range []struct {
		key   string
		fixed bool
	}{
		{"d.x", false}, {"f(d.x)", false}, {"d.x DESC", true}, {"d.x ASC NULLS LAST", true}, {"(d.x) DESC", true},
		{"d.desc", false}, {"d.asc NULLS FIRST", false}, {"d.desc DESC", true}, {"desc", false}, {"desc ASC", true},
	} {
		for _, before := range []string{"", "d.id, "} {
			q := must(t, "SELECT 1 FROM d ORDER BY "+before+"\n-- @sort K\n"+c.key)
			if q.Frags[1].Fixed != c.fixed {
				t.Errorf("%s%s: fixed is %v", before, c.key, !c.fixed)
			}
		}
	}
}

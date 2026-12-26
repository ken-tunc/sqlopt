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
		{"SELECT 1 FROM a WHERE id LIKE :p", "-"},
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
		{"INSERT INTO a VALUES (:p)", "-"},
		{"INSERT INTO a (id) VALUES :p, (:q)", "- -"},
		{"INSERT INTO a (id) SELECT :p", "-"},
		{"INSERT INTO a (id) VALUES (:p) ON CONFLICT (id) DO UPDATE SET x = :q WHERE a.id = :r", "a.id! a.x! -"},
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
			if q.MayBeNull(table) {
				got = append(got, table)
			}
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.sql, g, c.want)
		}
	}
}

func TestNeverNull(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{"SELECT count(*), a, exists (SELECT 1), count, count(b) + 1, sum(a) FROM t", "x.x..."},
		{"SELECT count(*) AS n, count(*) n, count(*) + 1 AS n, count(*) n n FROM t", "xx.."},
		{"SELECT coalesce(a, 0), coalesce(a, 'x'), coalesce(a, b), coalesce(a, 1 + 0), coalesce(0) FROM t", "xx..."},
		{"SELECT count(*) FILTER (WHERE a), count(*) OVER (ORDER BY a) AS n, count(*) OVER w, count(*) FILTER (WHERE a) OVER () FROM t", "xx.x"},
		{"SELECT DISTINCT count(*), a FROM t", "x."},
		{"SELECT ALL count(*), a FROM t", "x."},
		{"SELECT DISTINCT ON (a, b) count(*), a FROM t", "x."},
		{"WITH w AS (SELECT a) SELECT a, count(*) FROM t", ".x"},
		{"SELECT count(*) FROM t UNION SELECT a FROM t", "."},
		{"SELECT a FROM t UNION SELECT count(*) FROM t", "."},
		{"SELECT count(*) = (SELECT 1), a FROM t", ".."},
		{"INSERT INTO t (a) SELECT count(*) FROM t RETURNING a", "."},
		{"INSERT INTO t (a) VALUES (1) RETURNING count(*)", "."},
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

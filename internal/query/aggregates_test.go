package query

import (
	"regexp"
	"strings"
	"testing"
)

var testAggregates = set("count", "max", "row_number")

// group stands for a permission: G in the tests below.
const group = "(\n-- @opt A\nx.a = 1\n-- @opt B\nOR x.b = 2)"

// TestAggregates has pairs: what lets a missing marker add rows, and the nearest
// query that does not.
func TestAggregates(t *testing.T) {
	const cte = "WITH v AS (SELECT * FROM u x WHERE G) "
	cases := []struct{ sql, want string }{
		// A count of what the markers leave decides about rows.
		{"SELECT 1 FROM t WHERE EXISTS (SELECT 1 FROM u x WHERE G HAVING count(*) = 0)", "count(...)"},
		{"SELECT 1 FROM t WHERE EXISTS (SELECT 1 FROM u x WHERE G GROUP BY x.c)", ""},
		{"SELECT 1 FROM t WHERE t.n IN (SELECT count(*) FROM u x WHERE G)", "count(...)"},
		{"SELECT 1 FROM t WHERE t.n IN (SELECT x.n FROM u x WHERE G ORDER BY x.n LIMIT 1)", ""},
		{"SELECT 1 FROM t WHERE t.n IN (SELECT x.n FROM u x WHERE G ORDER BY COUNT(*) LIMIT 1)", "count(...)"},
		{"SELECT 1 FROM t WHERE t.n IN (SELECT x.n FROM u x WHERE G GROUP BY x.n HAVING x.n > 1)", ""},
		{"SELECT 1 FROM t WHERE t.n IN (SELECT x.n FROM u x GROUP BY x.n HAVING count(*) > 1 AND G)", "count(...)"},
		{"SELECT 1 FROM t JOIN (SELECT count(*) AS n FROM u x WHERE G) z ON z.n = 0", "count(...)"},
		{"SELECT 1 FROM t JOIN (SELECT x.n FROM u x WHERE G) z ON z.n = 0", ""},
		{"SELECT 1 FROM t JOIN (SELECT x.n FROM u x JOIN (SELECT count(*) AS c FROM w) y ON y.c = x.n WHERE G) z ON z.n = 0", ""},
		{"SELECT 1 FROM t, (SELECT row_number() OVER w AS n FROM u x WHERE G WINDOW w AS (ORDER BY x.n)) z WHERE z.n = 1", "row_number(...)"},
		{"SELECT 1 FROM t, (SELECT x.n FROM u x WHERE G WINDOW w AS (ORDER BY count(*))) z", "count(...)"},
		{"DELETE FROM t USING (SELECT count(*) AS n FROM u x WHERE G) z WHERE t.id = :id AND z.n = 0", "count(...)"},
		{"SELECT 1 FROM t WHERE EXISTS (SELECT 1 FROM (SELECT x.n FROM u x WHERE G) y HAVING count(*) = 0)", "count(...)"},
		{"SELECT 1 FROM (SELECT 1 AS n UNION SELECT count(*) FROM u x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM ((SELECT count(*) FROM u x WHERE G) UNION (SELECT 1)) z", "count(...)"},
		{"SELECT 1 FROM (SELECT count(*) AS n FROM t UNION SELECT x.n FROM u x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT x.n FROM u x WHERE G UNION SELECT count(*) FROM t) z", ""},
		{"SELECT 1 FROM (SELECT x.n FROM u x WHERE G UNION SELECT count(x.n) FROM w x) z", ""},
		{"SELECT 1 FROM (SELECT x.n FROM u x WHERE G AND x.n = (SELECT max(n) FROM w)) z", ""},
		// What becomes rows, or is only looked for.
		{"DELETE FROM t USING (SELECT x.n FROM u x WHERE G) z WHERE t.id = :id AND z.n = 0", ""},
		{"SELECT 1 FROM t JOIN w ON EXISTS (SELECT 1 FROM u x WHERE G)", ""},
		{"SELECT 1 FROM t JOIN w ON w.id = t.id AND EXISTS (SELECT 1 FROM u x WHERE G) JOIN w z ON true", ""},
		{"SELECT 1 FROM generate_series(1, (SELECT 1)) s JOIN (SELECT x.n FROM u x WHERE G) z ON true", ""},
		{"SELECT x.n FROM u x WHERE x.n > 1 INTERSECT (SELECT x.n FROM u x WHERE G)", ""},
		// The query itself may count, but not decide.
		{"SELECT count(*), max(x.n) OVER () FROM u x WHERE G ORDER BY count(*)", ""},
		{"SELECT x.c, count(*) FROM u x WHERE G GROUP BY x.c HAVING count(*) < 3", "count(...)"},
		{"SELECT x.c, count(*) FROM u x WHERE G GROUP BY x.c HAVING x.c < 3", ""},
		{"SELECT x.c FROM u x GROUP BY x.c HAVING count(*) < 3 AND G", ""},
		{"SELECT count(*) FROM u x WHERE G UNION SELECT 1", ""},
		{"SELECT 1 UNION SELECT count(*) FROM u x WHERE G", ""},
		{"(SELECT count(*) FROM u x WHERE G) UNION (SELECT 1)", ""},
		{"SELECT 1 UNION (SELECT count(*) FROM u x WHERE G)", ""},
		{"SELECT count(*) FROM u x WHERE G INTERSECT SELECT 0", "count(...)"},
		{"SELECT 0 INTERSECT SELECT count(*) FROM u x WHERE G", "count(...)"},
		{"SELECT count(*) FROM u x WHERE G EXCEPT SELECT 5", "count(...)"},
		{"SELECT x.n FROM u x WHERE G INTERSECT SELECT 0", ""},
		{"SELECT count(*) FROM u x WHERE G AND x.n IN (SELECT 1 INTERSECT SELECT 2)", ""},
		{"SELECT max(x.n) OVER w FROM u x WINDOW w AS (ORDER BY (SELECT count(*) FROM u x WHERE G))", ""},
		{"(SELECT count(*) FROM u x WHERE G) INTERSECT (SELECT 0)", "count(...)"},
		{"INSERT INTO t (n) SELECT count(*) FROM u x WHERE G", ""},
		{"INSERT INTO t (n) VALUES ((SELECT count(*) FROM u x WHERE G))", ""},
		{"UPDATE t SET n = (SELECT count(*) FROM u x WHERE G) WHERE t.id = :id", ""},
		{"DELETE FROM t WHERE t.id = :id RETURNING (SELECT count(*) FROM u x WHERE G)", ""},
		// The same for a value in a select list.
		{"SELECT (SELECT count(*) FROM u x WHERE G) AS n FROM t ORDER BY (SELECT count(*) FROM u x WHERE G)", ""},
		{"SELECT (SELECT count(*) FROM u x WHERE G) AS n FROM t GROUP BY t.a HAVING count(*) > 1", ""},
		{"SELECT (SELECT count(*) FROM u x WHERE G HAVING count(*) = 0) AS n FROM t", "count(...)"},
		{"SELECT (SELECT z.n FROM (SELECT count(*) AS n FROM u x WHERE G) z WHERE z.n = 0) AS n FROM t", "count(...)"},
		{"SELECT 1 FROM (SELECT (SELECT x.n FROM u x WHERE G) AS s FROM t) z WHERE z.s IS NULL", "gives a value here"},
		{"SELECT 1 FROM (VALUES ((SELECT x.n FROM u x WHERE G))) z WHERE z.n IS NULL", "gives a value here"},
		{"SELECT 1 FROM (SELECT 1 UNION VALUES ((SELECT x.n FROM u x WHERE G))) z", "gives a value here"},
		{"VALUES ((SELECT count(*) FROM u x WHERE G))", ""},
		{"SELECT 1 FROM t GROUP BY (SELECT x.n FROM u x WHERE G)", "gives a value here"},
		{"SELECT (SELECT max(y.n)) FROM (SELECT x.n FROM u x WHERE G) y", ""},
		{"SELECT 1 FROM (SELECT (SELECT max(x.n)) AS n FROM u x WHERE G) z", "max(...)"},
		{"SELECT 1 FROM (SELECT x.n, (SELECT max(y.n) FROM w y) AS m FROM u x WHERE G) z", ""},
		// Common table expressions, where they are used.
		{cte + "SELECT count(*) FROM v", ""},
		{cte + "SELECT v.n, (SELECT count(*) FROM v) AS total FROM v", ""},
		{cte + ", c AS (SELECT count(*) AS n FROM v) SELECT 1 FROM t JOIN c ON c.n = 0", "count(...)"},
		{cte + ", c AS (SELECT v.n FROM v) SELECT 1 FROM t JOIN c ON c.n = 0", ""},
		{cte + ", c AS (SELECT (SELECT v.n FROM v) AS n FROM t) SELECT 1 FROM c WHERE c.n IS NULL", "gives a value here"},
		{cte + "SELECT 1 FROM t GROUP BY t.a HAVING count(*) > 1", ""},
		{cte + "SELECT 1 FROM t JOIN w ON true JOIN f((SELECT v.n FROM v)) s ON true", "gives a value here"},
		{cte + "SELECT 1 FROM f((SELECT v.n FROM v)) s JOIN w ON true", "gives a value here"},
		{cte + "SELECT 1 FROM t LIMIT (SELECT v.n FROM v)", "gives a value here"},
		{cte + "SELECT 1 FROM t, generate_series(1, (SELECT v.n FROM v)) s", "gives a value here"},
		{"SELECT 1 FROM t, (WITH v AS (SELECT count(*) AS n FROM u x WHERE G) SELECT v.n FROM v) z", "count(...)"},
		{"SELECT 1 FROM t JOIN (" + cte + "VALUES ((SELECT v.n FROM v))) z ON z.n IS NULL", "gives a value here"},
		{"SELECT 1 FROM (WITH w AS (SELECT 1) VALUES ((SELECT x.n FROM u x WHERE G))) z WHERE z.n IS NULL", "gives a value here"},
		{"SELECT 1 FROM t WHERE EXISTS (SELECT 1 FROM (WITH w AS (SELECT 1) (SELECT x.n FROM u x WHERE G)) y HAVING count(*) = 0)", "count(...)"},
		{"SELECT 1 FROM t WHERE EXISTS (SELECT 1 FROM (WITH w AS (SELECT 1) (SELECT x.n FROM u x WHERE G)) y)", ""},
		{cte + "VALUES ((SELECT count(*) FROM v))", ""},
		{cte + "(SELECT count(*) FROM v)", ""},
		{"WITH v AS MATERIALIZED (SELECT x.n FROM u x WHERE G) SELECT 1 FROM t GROUP BY t.a HAVING count(*) > 1", ""},
		// An aggregate in a subquery that belongs to the SELECT around it.
		{"SELECT 1 FROM (SELECT (SELECT x.count) AS n FROM u x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT (SELECT (x).count) AS n FROM u x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT (SELECT y.count FROM w y) AS n FROM u x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT (SELECT count(*) FILTER (WHERE x.n > 0)) AS n FROM u x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT (SELECT count(*) FILTER (WHERE y.n > 0) FROM w y) AS n FROM u x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT (SELECT max(1) WITHIN GROUP (ORDER BY x.n)) AS n FROM u x WHERE G) z", "max(...)"},
		{"SELECT 1 FROM (SELECT (SELECT max(1) WITHIN GROUP (ORDER BY y.n) FILTER (WHERE x.n > 0) FROM w y) AS n FROM u x WHERE G) z", "max(...)"},
		{"SELECT 1 FROM (SELECT (SELECT max(1) WITHIN GROUP (ORDER BY y.n) FROM w y) AS n FROM u x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT (SELECT count(public.x.n)) AS n FROM x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT (SELECT count(public.y.n) FROM w y) AS n FROM u x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT (SELECT count(y.x) FROM w y) AS n FROM u x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT (SELECT max(by)) AS n FROM u x WHERE G) z", "max(...)"},
		{"SELECT 1 FROM (SELECT max(x.a, 0) AS n FROM u x WHERE G) z", "max(...)"},
		// PostgreSQL reads x.count as count(x), if there is no such column.
		{"SELECT 1 FROM a x WHERE x.n IN (SELECT x.count FROM u x WHERE G)", "count(...)"},
		{"SELECT 1 FROM u x WHERE x.n IN (SELECT x.count FROM a x WHERE G)", ""},
		{"SELECT 1 FROM a y WHERE y.n IN (SELECT y.count FROM u x WHERE G)", ""},
		{"SELECT 1 FROM (SELECT x.count AS n FROM a x (n, b) WHERE G) z", "count(...)"},
		{"WITH a AS (SELECT 1) SELECT 1 FROM (SELECT x.count AS n FROM a x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT (x).count AS n FROM a x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT x.count AS n FROM u x WHERE G) z", "count(...)"},
		{"SELECT 1 FROM (SELECT x.count AS n FROM a x WHERE G) z", ""},
		{"SELECT 1 FROM (SELECT count AS n, count.id, s.count.id FROM u x WHERE G) z", ""},
		// Markers elsewhere do not matter: they are filters, and G3 keeps them out of conditions.
		{"SELECT 1 FROM t JOIN (SELECT count(*) AS n FROM u x WHERE\n-- @opt A\nx.a = 1) z ON z.n = 0", ""},
	}
	has := func(table, column string) bool { return table == "a" && column == "count" }
	for _, c := range cases {
		q, err := parse(regexp.MustCompile(`\bG\b`).ReplaceAllString(c.sql, group))
		if err != nil {
			t.Errorf("%s\n%v", c.sql, err)
			continue
		}
		switch err := q.Aggregates(testAggregates, has); {
		case c.want == "" && err != nil:
			t.Errorf("%s\n%v", c.sql, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s\ngot %v, want %s", c.sql, err, c.want)
		}
	}
}

// TestAggregatesOfSQLite has names of aggregates that are something else there.
func TestAggregatesOfSQLite(t *testing.T) {
	lite := Options{Lex: LexOptions{BareColumns: true}}
	none := func(table, column string) bool { return false }
	for item, ok := range map[string]bool{
		"max(x.a, 0)": true, "min(x.a, x.b)": true, "max(x.a)": false, "min(x.a)": false, "count(x.a)": false,
		"count(x.a, 0)": false,
		"x.count":       true, // a column, whatever x is
	} {
		src := "-- name: Q :many\nSELECT 1 FROM (SELECT " + item + " AS n FROM (SELECT * FROM u) x WHERE " + group + ") z"
		qs, err := Parse("q.sql", src, lite)
		if err != nil {
			t.Fatal(err)
		}
		if err := qs[0].Aggregates(set("count", "max", "min"), none); (err == nil) != ok {
			t.Errorf("%s: got %v", item, err)
		}
	}
}

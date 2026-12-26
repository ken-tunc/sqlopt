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
		// A value of the result that something else reads again.
		{"SELECT (SELECT x.n FROM u x WHERE G) AS k FROM t GROUP BY 1", "GROUP BY cannot be next to"},
		{"SELECT (SELECT count(*) FROM u x WHERE G) AS k, count(*) FROM t HAVING count(*) > 1", ""},
		{"SELECT (SELECT (SELECT x.n FROM u x WHERE G)) AS k FROM t GROUP BY 1", "GROUP BY cannot be next to"},
		{"SELECT set, values, (SELECT x.n FROM u x WHERE G) AS k FROM t GROUP BY set, values, k", "GROUP BY cannot be next to"},
		{"SELECT (SELECT x.n FROM u x WHERE G) AS k FROM t UNION SELECT t.a FROM t GROUP BY 1", ""},
		{"SELECT t.a, (SELECT x.n FROM u x WHERE G) AS k FROM t, f(k)", ""}, // a column in PostgreSQL
		// Columns that are called like a clause.
		{"SELECT 1 FROM t JOIN (SELECT set, count(*) AS n FROM u x WHERE G GROUP BY set) z ON z.n = 1", "count(...)"},
		{"SELECT 1 FROM t JOIN (SELECT x.do, set, count(*) AS n FROM u x WHERE G GROUP BY x.do, set) z ON z.n = 1", "count(...)"},
		{"INSERT INTO t (id, set) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET set = 1, n = 2 WHERE t.set > excluded.set", "reads a value"},
		{"SELECT count(*) AS k FROM u x WHERE G GROUP BY k", ""},                             // not a query that a database accepts
		{"SELECT (SELECT x.n FROM u x WHERE G) AS k FROM (SELECT 1 AS k) t WHERE k = 1", ""}, // a column in PostgreSQL
		{"SELECT x.a, count(*) FROM u x WHERE G GROUP BY ALL", ""},
		{"SELECT x.*, count(*) FROM u x WHERE G GROUP BY 1", ""},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE excluded.id = t.id", ""},
		{"INSERT INTO t (SELECT count(*), n FROM u x WHERE G) ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t VALUES ((SELECT x.n FROM u x WHERE G), date('now')) ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.id > excluded.date", "reads a value"},
		{"WITH i AS (INSERT INTO w (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET n = 1 WHERE w.n > excluded.n RETURNING id) INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G", ""},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = excluded.n WHERE t.id = excluded.id", ""},
		{"INSERT INTO t (n, id) SELECT count(*), 1 FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = excluded.n WHERE t.id = excluded.id", ""},
		{"INSERT INTO t (id, n) SELECT x.a, count(*) OVER () FROM u x GROUP BY x.a HAVING G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) SELECT x.a, count(*) FILTER (WHERE x.b > 1) OVER w FROM u x GROUP BY x.a HAVING G WINDOW w AS () ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) SELECT x.a, count(*) FROM u x GROUP BY x.a HAVING G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", ""},
		{"INSERT INTO t (id, n) SELECT x.a, x.count FROM u x GROUP BY x.a HAVING G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", ""},
		{"INSERT INTO t SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, a, n) SELECT w.*, (SELECT x.n FROM u x WHERE G) FROM w WHERE true ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, a, n) SELECT w.*, (SELECT x.n FROM u x WHERE G) FROM w WHERE true ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.id = excluded.id", "reads a value"},
		{"INSERT INTO t (id, n) VALUES (1, 2), (1, (SELECT x.n FROM u x WHERE G)) ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) VALUES (1, (SELECT x.n FROM u x WHERE G)) ON CONFLICT (id) DO UPDATE SET n = excluded.n WHERE t.id = excluded.id", ""},
		{"INSERT INTO t (id, n) VALUES (1, (SELECT count(*) FROM u x WHERE G)) ON CONFLICT (id) DO UPDATE SET n = excluded.n WHERE t.id = excluded.id", ""},
		{"INSERT INTO t (id, n) (SELECT 1, count(*) FROM u x WHERE G) ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) (SELECT x.a, x.n FROM u x WHERE G) ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", ""},
		{"INSERT INTO t (id, n) SELECT 1, 2 UNION SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G UNION SELECT 1, 2 ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		{"INSERT INTO t (id, n) SELECT 1, (SELECT 2) UNION SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1 WHERE t.n > excluded.n", "reads a value"},
		// A value that decides which row an INSERT or UPDATE conflicts with.
		{"INSERT INTO t (id, n) SELECT count(*), 1 FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1", ""},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id, n) DO NOTHING", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (lower(id) COLLATE b) WHERE id > 0 DO NOTHING", ""},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (lower(n)) DO NOTHING", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) WHERE n > 1 DO NOTHING", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (other) DO NOTHING", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) WHERE id > 1 DO NOTHING ON CONFLICT (n) DO NOTHING", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT DO NOTHING", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G ON CONFLICT ON CONSTRAINT k DO UPDATE SET n = 1", "conflicts with"},
		{"INSERT INTO t SELECT 1, count(*) FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1", "conflicts with"},
		{"INSERT INTO t (id, n) VALUES ((SELECT count(*) FROM u x WHERE G), 1) ON CONFLICT (id) DO UPDATE SET n = 1", "conflicts with"},
		{"INSERT INTO t (id, n) (SELECT count(*), 1 FROM u x WHERE G) ON CONFLICT (id) DO UPDATE SET n = 1", "conflicts with"},
		{"INSERT INTO t (id, n) SELECT x.a, x.n FROM u x WHERE G ON CONFLICT (id) DO UPDATE SET n = 1", ""},
		{"SELECT count(*) FROM u x JOIN t ON conflict (t.id) WHERE G", ""}, // a function
		{"INSERT OR IGNORE INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G", "conflicts with"},
		{"INSERT OR REPLACE INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G", "conflicts with"},
		{"INSERT OR REPLACE INTO t (id, n) SELECT x.a, x.n FROM u x WHERE G", ""},
		{"INSERT OR ABORT INTO t (id, n) SELECT 1, count(*) FROM u x WHERE G", ""},
		{"INSERT INTO ignore (id, n) SELECT 1, count(*) FROM u x WHERE G", ""},
		{"UPDATE OR IGNORE t SET n = (SELECT count(*) FROM u x WHERE G) WHERE t.id = :id", "conflicts with"},
		{"UPDATE OR FAIL t SET n = (SELECT count(*) FROM u x WHERE G) WHERE t.id = :id", ""},
		{"UPDATE OR IGNORE t SET n = 1 WHERE t.id = :id RETURNING (SELECT count(*) FROM u x WHERE G)", ""},
		// Markers elsewhere do not matter: they are filters, and G3 keeps them out of conditions.
		{"SELECT 1 FROM t JOIN (SELECT count(*) AS n FROM u x WHERE\n-- @opt A\nx.a = 1) z ON z.n = 0", ""},
		{"WITH v AS (SELECT x.n FROM u x WHERE\n-- @opt A\nx.a = 1) SELECT (SELECT v.n FROM v) AS n FROM v JOIN (SELECT v.n FROM v) z ON true GROUP BY (SELECT v.n FROM v) LIMIT 1", ""},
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

// TestNamesOfSQLite has conditions that read the select list by its names.
func TestNamesOfSQLite(t *testing.T) {
	lite := Options{Lex: LexOptions{BareColumns: true}}
	has := func(table, column string) bool { return table == "t" && column == "n" }
	const value = "SELECT t.id, (SELECT x.n FROM u x WHERE G) AS k FROM t "
	for sql, ok := range map[string]bool{
		value + "WHERE k = 0":                                                            false,
		value + "WHERE t.k = 0 AND k(1) = 1 AND t.id = 'k'":                              true,
		value + "WHERE EXISTS (SELECT 1 FROM w WHERE k = 0)":                             false,
		value + "WHERE 1 = (SELECT ALL k)":                                               false,
		value + "WHERE EXISTS (SELECT 1 FROM w, k)":                                      true,
		value + "WHERE EXISTS (SELECT 1 FROM k)":                                         true,
		value + "WHERE EXISTS (SELECT 1 FROM w AS k WHERE k.a = 0)":                      true,
		value + "JOIN w ON k = 0":                                                        false,
		value + ", f(k)":                                                                 false,
		value + "JOIN f(coalesce(k, 1)) j ON j.a = 0":                                    false,
		value + ", f(t.k) k":                                                             true,
		"SELECT (SELECT x.n FROM u x WHERE G) AS 'k' FROM t WHERE k = 0":                 false,
		"SELECT (SELECT x.n FROM u x WHERE G) 'K''s' FROM t WHERE \"k's\" = 0":           false,
		"SELECT (SELECT x.n FROM u x WHERE G) AS 'k' FROM t WHERE t.a = 'k'":             true,
		"SELECT values, (SELECT x.n FROM u x WHERE G) AS k FROM t WHERE k = 0":           false,
		"SELECT (SELECT x.n FROM u x WHERE G) + 1 FROM t WHERE 1 = t.a":                  true,
		value + "ORDER BY k":                                                             true,
		"SELECT (SELECT x.n FROM u x WHERE G) AS n FROM t WHERE n = 0":                   true, // the column t.n
		"SELECT x.c, count(*) AS k FROM u x WHERE G GROUP BY x.c HAVING k < 3":           false,
		"SELECT x.c, count(*) AS k FROM u x WHERE G GROUP BY x.c HAVING x.c < 3":         true,
		"SELECT x.c, count(*), count(*) AS k FROM u x WHERE G GROUP BY x.c HAVING k < 3": false, // not the first count
		"SELECT count(z.k) AS k FROM (SELECT * FROM u x WHERE G) z WHERE k = 1":          true,  // the column z.k
	} {
		qs, err := Parse("q.sql", "-- name: Q :many\n"+regexp.MustCompile(`\bG\b`).ReplaceAllString(sql, group), lite)
		if err != nil {
			t.Fatal(err)
		}
		if err := qs[0].Aggregates(set("count"), has); (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "reads a value") {
			t.Errorf("%s: got %v", sql, err)
		}
	}
}

// TestLongNames has names that PostgreSQL cuts after 63 bytes.
func TestLongNames(t *testing.T) {
	x := strings.Repeat("x", 61)
	names := map[string]bool{x + "yz": true, x + "y": true}
	for name, ok := range map[string]bool{x + "yz": false, x + "yzz": false, x + "yä": false, x + "zzz": true} {
		q, err := parse("SELECT 1 FROM (SELECT " + name + "(x.n) AS n FROM u x WHERE " + group + ") z")
		if err != nil {
			t.Fatal(err)
		}
		if err := q.Aggregates(names, func(table, column string) bool { return false }); (err == nil) != ok {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

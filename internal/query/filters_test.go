package query

import (
	"fmt"
	"strings"
	"testing"
)

// filters returns the lists of names as "A B, C": one of A and B, and C.
func filters(q *Query) string {
	var lists []string
	for _, l := range q.Filters() {
		var names []string
		for _, id := range l {
			names = append(names, q.Frags[id].Name)
		}
		lists = append(lists, strings.Join(names, " "))
	}
	return strings.Join(lists, ", ")
}

func TestFilters(t *testing.T) {
	const a = "\n-- @opt A\n"
	const b = "\n-- @opt B\n"
	const e = "\n-- @opt C\n"
	for _, c := range []struct{ name, sql, want string }{
		{"no marker", "SELECT 1 FROM t", ""},
		{"no marker, tenant only", docs, ""},
		{"one", docs + a + "AND d.x = :x", "A"},
		{"alone after WHERE", "SELECT 1 FROM t WHERE" + a + "t.x = :x", "A"},
		{"two", docs + a + "AND d.x = :x" + b + "AND d.y = :y", "A B"},
		{"without a value", docs + a + "AND d.done", "A"},
		{"next to TRUE", "SELECT 1 FROM t WHERE TRUE" + a + "AND t.x = :x", "A"},
		{"next to a condition without a value", docs + " AND d.deleted_at IS NULL" + a + "AND d.x = :x", "A"},
		{"next to one with a value", docs + " AND d.y = :y" + a + "AND d.x = :x", ""},
		{"tenant of a table that is not listed", "SELECT 1 FROM t WHERE t.org_id = :org" + a + "AND t.x = :x", ""},
		{"tenant, the other way round", "SELECT 1 FROM docs d WHERE :org = d.org_id" + a + "AND d.x = :x", "A"},
		{"tenant again elsewhere", docs + " AND EXISTS (SELECT 1 FROM t WHERE t.org_id = :org)" + a + "AND d.x = :x", "A"},
		{"OR with a value", docs + " AND (d.y = :y OR d.z)" + a + "AND d.x = :x", ""},
		{"OR without a value", docs + " AND (d.y OR d.z)" + a + "AND d.x = :x", "A"},
		{"permission", docs + " AND (" + b + "d.owner = :me" + e + "OR d.open)" + a + "AND d.x = :x", "A"},
		{"permission only", docs + " AND (" + b + "d.owner = :me" + e + "OR d.open)", ""},
		{"permission, partly fixed", docs + " AND (d.owner = :me" + e + "OR d.open)" + a + "AND d.x = :x", "A"},
		{"permission with a marker", docs + a + "AND (" + b + "d.owner = :me" + e + "OR d.open)", "A"},
		{"AND in parentheses", docs + " AND (d.y" + a + "AND d.x = :x)", "A"},
		{"value in parentheses", docs + " AND (d.y AND d.z = :z)" + a + "AND d.x = :x", ""},
		{"value below NOT", docs + " AND NOT (d.z = :z)" + a + "AND d.x = :x", ""},
		{"value in a scalar subquery", docs + " AND (SELECT u.k = :z FROM u)" + a + "AND d.x = :x", ""},
		{"EXISTS", docs + " AND EXISTS (SELECT 1 FROM u WHERE u.d = d.id" + a + "AND u.x = :x)", "A"},
		{"EXISTS with a value", docs + " AND EXISTS (SELECT 1 FROM u WHERE u.d = :d" + a + "AND u.x = :x)", ""},
		{"EXISTS with a value in a LEFT JOIN", docs + " AND EXISTS (SELECT 1 FROM u LEFT JOIN v ON v.d = :d)" + a + "AND d.x = :x", "A"},
		{"NOT EXISTS with a value", docs + " AND NOT EXISTS (SELECT 1 FROM u WHERE u.d = :d)" + a + "AND d.x = :x", ""},
		{"IN", docs + " AND d.id IN (SELECT u.d FROM u WHERE u.y" + a + "AND u.x = :x)", "A"},
		{"value left of IN", docs + " AND :y IN (SELECT u.d FROM u)" + a + "AND d.x = :x", ""},
		{"value in a list", docs + " AND d.y IN (1, :y)" + a + "AND d.x = :x", ""},
		{"value in the select list after IN", docs + " AND d.id IN (SELECT unnest(:ids))" + a + "AND d.x = :x", ""},
		{"value with a marker in the select list after IN", docs + " AND d.id IN (SELECT (SELECT u.d FROM u WHERE" + b + "u.x = :y) FROM v)" + a + "AND d.x = :x", "A"},
		{"VALUES after IN", docs + " AND d.id IN (VALUES (:p), (:q))" + a + "AND d.x = :x", ""},
		{"UNION after IN, values on both sides", docs + " AND d.id IN (SELECT :p UNION VALUES (:q))" + a + "AND d.x = :x", ""},
		{"UNION after IN, a value on one side", docs + " AND d.id IN (SELECT :p UNION SELECT u.d FROM u)" + a + "AND d.x = :x", "A"},
		{"EXCEPT after IN", docs + " AND d.id IN (SELECT u.d FROM u EXCEPT SELECT :p)" + a + "AND d.x = :x", "A"},
		{"left of an EXCEPT after IN", docs + " AND d.id IN (SELECT :p EXCEPT SELECT u.d FROM u)" + a + "AND d.x = :x", ""},
		{"more parentheses after IN", docs + " AND d.id IN ((SELECT u.d FROM u LEFT JOIN v ON v.k = :k))" + a + "AND d.x = :x", "A"},
		{"column named values", docs + " AND d.id IN (SELECT :p FROM u ORDER BY values)" + a + "AND d.x = :x", ""},
		{"ANY with a value in a LEFT JOIN", docs + " AND d.id = ANY (SELECT u.d FROM u LEFT JOIN v ON v.d = :d)" + a + "AND d.x = :x", ""},
		{"value in the select list after EXISTS", docs + " AND EXISTS (SELECT :p)" + a + "AND d.x = :x", "A"},
		{"value in a longer IN", docs + " AND NOT d.y IN (SELECT u.d FROM u WHERE u.y = :y)" + a + "AND d.x = :x", ""},
		{"call that looks like EXISTS", docs + " AND f(d.y)" + a + "AND d.x = :x", "A"},
		{"EXISTS compared", docs + " AND EXISTS (SELECT 1 FROM u) = (d.y)" + a + "AND d.x = :x", "A"},
		{"list without a value", docs + " AND d.y IN (1, 2)" + a + "AND d.x = :x", "A"},
		{"scalar subquery without a value", docs + " AND (SELECT u.k FROM u)" + a + "AND d.x = :x", "A"},
		{"AND and OR", docs + " AND (d.y OR d.z AND d.w = :w)" + a + "AND d.x = :x", ""},
		{"HAVING", "SELECT 1 FROM t GROUP BY t.x HAVING" + a + "count(*) > :n", "A"},
		{"HAVING with a value", "SELECT 1 FROM t WHERE" + a + "t.x = :x GROUP BY t.x HAVING count(*) > :n", ""},
		{"LIMIT, ORDER BY and the select list", "SELECT :s FROM t WHERE" + a + "t.x = :x ORDER BY" + b + "t.y = :y LIMIT :n", "A"},
		{"@sort", "SELECT 1 FROM t WHERE" + a + "t.x = :x ORDER BY\n-- @sort S\nt.y", "A"},
		{"only ORDER BY", "SELECT 1 FROM t ORDER BY" + a + "t.y", ""},
		// JOIN
		{"JOIN with a value", "SELECT 1 FROM t" + a + "JOIN u ON u.t = t.id AND u.x = :x", "A"},
		{"JOIN without a value", "SELECT 1 FROM t" + a + "JOIN u ON u.t = t.id", ""},
		{"JOIN without a value, and what needs it", "SELECT 1 FROM t" + a + "JOIN u ON u.t = t.id WHERE" + b + "u.x = :x" + e + "AND t.x = :x", "B C"},
		{"JOIN with the tenant only", docs[:len("SELECT 1 FROM docs d")] + a + "JOIN docs u ON u.org_id = :org WHERE d.org_id = :org" + b + "AND d.x", "B"},
		{"JOIN with a value, and what needs it", "SELECT 1 FROM t" + a + "JOIN u ON u.t = t.id AND u.x = :x WHERE" + b + "u.y = :y" + e + "AND t.x = :x", "A C"},
		{"JOIN with a marker in ON", "SELECT 1 FROM t" + a + "JOIN u ON u.t = t.id" + b + "AND u.x = :x", "B"},
		{"JOIN of a subquery with a value", "SELECT 1 FROM t" + a + "JOIN (SELECT v.id FROM v WHERE v.x = :x) u ON u.id = t.id", "A"},
		{"JOIN that is always there", "SELECT 1 FROM t JOIN u ON u.t = t.id" + a + "AND u.x = :x", "A"},
		{"JOIN that is always there, with a value", "SELECT 1 FROM t JOIN u ON u.t = t.id AND u.y = :y WHERE" + a + "u.x = :x", ""},
		{"LEFT JOIN", "SELECT 1 FROM t" + a + "LEFT JOIN u ON u.t = t.id AND u.x = :x WHERE" + b + "t.x = :x", "B"},
		{"LEFT JOIN that is always there", "SELECT 1 FROM t LEFT JOIN u ON u.t = t.id AND u.x = :x" + a + "AND u.y WHERE" + b + "t.x = :x", "B"},
		{"left of a LEFT JOIN", "SELECT 1 FROM (SELECT 1 FROM u WHERE u.x = :x) t LEFT JOIN v ON true WHERE" + a + "t.x", ""},
		{"RIGHT JOIN", "SELECT 1 FROM t RIGHT JOIN u ON u.x = :x WHERE" + a + "u.y", "A"},
		{"right of a RIGHT JOIN", "SELECT 1 FROM t RIGHT JOIN (SELECT 1 FROM v WHERE v.x = :x) u ON true WHERE" + a + "u.y", ""},
		{"left of a RIGHT JOIN", "SELECT 1 FROM t JOIN s ON s.x = :x RIGHT JOIN u ON true WHERE" + a + "u.y", "A"},
		{"ON after a RIGHT JOIN in parentheses", "SELECT 1 FROM t JOIN (a RIGHT JOIN b ON a.k = b.k) ON b.x = :x WHERE" + a + "t.y", ""},
		{"the same with a marker", "SELECT 1 FROM t" + a + "JOIN (a RIGHT JOIN b ON a.k = b.k) ON b.x = :x", "A"},
		{"the same, first in parentheses", "SELECT 1 FROM t JOIN ((SELECT 1 FROM u WHERE u.x = :x) a RIGHT JOIN b ON a.k = b.k) ON b.k = t.k WHERE" + a + "t.y", "A"},
		{"the same below a LEFT JOIN", "SELECT 1 FROM t LEFT JOIN (a JOIN (b RIGHT JOIN c ON b.k = c.k) ON c.x = :x) ON true WHERE" + a + "t.y", "A"},
		{"the same left of a RIGHT JOIN", "SELECT 1 FROM t JOIN (a RIGHT JOIN b ON a.k = b.k) ON b.x = :x RIGHT JOIN c ON true WHERE" + a + "c.y", "A"},
		{"LEFT JOIN in parentheses", "SELECT 1 FROM t LEFT JOIN (a RIGHT JOIN b ON a.k = b.k) ON b.x = :x WHERE" + a + "t.y", "A"},
		{"FULL JOIN", "SELECT 1 FROM t FULL JOIN (SELECT 1 FROM v WHERE v.x = :x) u ON u.x = t.x WHERE" + a + "u.y", "A"},
		{"function with a value", "SELECT 1 FROM t JOIN unnest(:ids) i ON i = t.id WHERE" + a + "t.x", ""},
		{"function without a value", "SELECT 1 FROM t JOIN unnest(t.ids) i ON true WHERE" + a + "t.x", "A"},
		{"function with a value and a marker", "SELECT 1 FROM t" + a + "JOIN unnest(:ids) WITH ORDINALITY i ON i.a = t.id", "A"},
		// subqueries and CTEs
		{"subquery", "SELECT 1 FROM (SELECT 1 FROM t WHERE" + a + "t.x = :x) s", "A"},
		{"subquery and the query around it", "SELECT 1 FROM (SELECT 1 FROM t WHERE" + a + "t.x = :x) s WHERE" + b + "s.y = :y", "A B"},
		{"value outside of a subquery", "SELECT 1 FROM (SELECT 1 FROM t WHERE" + a + "t.x = :x) s WHERE s.y = :y", ""},
		{"value in the select list of a subquery", "SELECT 1 FROM (SELECT :v AS v FROM t) s WHERE" + a + "s.y = :y", "A"},
		{"subquery in the select list", "SELECT (SELECT 1 FROM u WHERE" + a + "u.x = :x) FROM t WHERE" + b + "t.x = :x", "B"},
		{"CTE", "WITH w AS (SELECT 1 FROM t WHERE" + a + "t.x = :x) SELECT 1 FROM w", "A"},
		{"CTE with a value", "WITH w (a) AS NOT MATERIALIZED (SELECT 1 FROM t WHERE t.x = :x) SELECT 1 FROM w WHERE" + a + "w.a", ""},
		{"CTE with a value and a subquery", "WITH w AS (SELECT 1 FROM t WHERE t.x = :x AND EXISTS (SELECT 1 FROM u)) SELECT 1 FROM w WHERE" + a + "w.a", ""},
		{"CTE that nobody reads", "WITH w AS (SELECT 1 FROM t WHERE t.x = :x) SELECT 1 FROM t WHERE" + a + "t.a", "A"},
		{"CTE read twice", "WITH w AS (SELECT 1 FROM t WHERE" + a + "t.x = :x) SELECT 1 FROM w JOIN w z ON true", "A"},
		{"CTE with the name of its table", "WITH t AS (SELECT 1 FROM t WHERE t.x = :x) SELECT 1 FROM t WHERE" + a + "t.a", ""},
		{"table with the name of a later CTE", "WITH w AS (SELECT 1 FROM z WHERE" + a + "z.x), z AS (SELECT 1 FROM t WHERE t.x = :x) SELECT 1 FROM w", "A"},
		{"table of a schema with the name of a CTE", "WITH t AS (SELECT 1 FROM s.t WHERE t.x = :x) SELECT 1 FROM s.t WHERE" + a + "t.a", "A"},
		{"ONLY and a schema with the name of a CTE", "WITH t AS (SELECT 1 FROM s.t WHERE t.x = :x) SELECT 1 FROM ONLY (s.t) WHERE" + a + "t.a", "A"},
		{"ONLY without a schema", "WITH t AS (SELECT 1 FROM u WHERE u.x = :x) SELECT 1 FROM ONLY (t) WHERE" + a + "t.a", ""},
		{"table before a subquery with a CTE of its name", "SELECT 1 FROM t JOIN (WITH RECURSIVE t AS (SELECT 1 FROM u WHERE u.x = :x) SELECT 1 FROM v) s ON true WHERE" + a + "t.a", "A"},
		{"table with the name of a CTE of a subquery", "SELECT 1 FROM t WHERE EXISTS (WITH t AS (SELECT 1 FROM u WHERE u.x = :x) SELECT 1 FROM u) AND t.b" + a + "AND t.a", "A"},
		{"table after a subquery with a CTE of its name", "SELECT 1 FROM (WITH t AS (SELECT 1 FROM u WHERE u.x = :x) SELECT 1 FROM t) s RIGHT JOIN t ON true WHERE" + a + "t.a", "A"},
		{"two CTEs with one name", "WITH w AS (SELECT 1 FROM t WHERE t.x = :x) SELECT 1 FROM (WITH w AS (SELECT 1 FROM t) SELECT 1 FROM w WHERE" + a + "w.x) s", "A"},
		{"recursive CTE with a value", "WITH RECURSIVE w AS (SELECT 1 FROM t WHERE t.id = :root UNION ALL SELECT 1 FROM t JOIN w ON w.id = t.up) SELECT 1 FROM w WHERE" + a + "w.x", ""},
		{"recursive CTE", "WITH RECURSIVE w AS (SELECT 1 FROM t UNION ALL SELECT 1 FROM t JOIN w ON w.id = t.up) SELECT 1 FROM w WHERE" + a + "w.x", "A"},
		{"in a CTE below a JOIN with a marker", "SELECT 1 FROM t" + a + "JOIN (WITH w AS (SELECT 1 FROM v WHERE v.x = :x) SELECT 1 FROM w) u ON true", "A"},
		// UNION
		{"UNION", "SELECT 1 FROM t WHERE" + a + "t.x = :x UNION SELECT 1 FROM u WHERE" + b + "u.x = :x", "A, B"},
		{"UNION with one name", "SELECT 1 FROM t WHERE" + a + "t.x = :x UNION SELECT 1 FROM u WHERE" + a + "u.x = :x", "A"},
		{"UNION, one side with a value", "SELECT 1 FROM t WHERE t.x = :x UNION SELECT 1 FROM u WHERE" + b + "u.x = :x", "B"},
		{"UNION, one side without a filter", "SELECT 1 FROM t UNION SELECT 1 FROM u WHERE" + b + "u.x = :x", "B"},
		{"UNION in a subquery", "SELECT 1 FROM (SELECT 1 FROM t WHERE" + a + "t.x = :x UNION SELECT 1 FROM u) s WHERE" + b + "s.x = :x", "A B, B"},
		{"UNION in parentheses", "(SELECT 1 FROM t WHERE" + a + "t.x = :x) UNION (SELECT 1 FROM u WHERE" + b + "u.x = :x UNION SELECT 1 FROM v WHERE" + e + "v.x)", "A, B, C"},
		{"EXCEPT", "SELECT 1 FROM t WHERE" + a + "t.x = :x EXCEPT SELECT 1 FROM u", "A"},
		{"EXCEPT in a subquery", "SELECT 1 FROM (SELECT 1 FROM t WHERE t.x = :x EXCEPT SELECT 1 FROM u) s WHERE" + a + "s.x", ""},
		// writes
		{"UPDATE", "UPDATE docs SET x = :v WHERE org_id = :org" + a + "AND y = :y", "A"},
		{"UPDATE with a value", "UPDATE docs SET x = :v WHERE org_id = :org AND id = :id" + a + "AND y = :y", ""},
		{"UPDATE, only SET", "UPDATE docs SET" + a + "x = :v WHERE org_id = :org", ""},
		{"UPDATE with FROM", "UPDATE docs SET x = 1 FROM (SELECT 1 FROM u WHERE u.x = :x) s WHERE docs.org_id = :org" + a + "AND docs.y = :y", ""},
		{"DELETE", "DELETE FROM docs d WHERE d.org_id = :org" + a + "AND d.y = :y", "A"},
		{"DELETE in a WITH", "WITH w AS (DELETE FROM docs d WHERE d.org_id = :org" + a + "AND d.y = :y RETURNING d.id) SELECT 1 FROM t WHERE t.x = :x", "A"},
		{"INSERT", "INSERT INTO t (a) VALUES (:a)", ""},
		{"INSERT with SELECT", "INSERT INTO t (a) SELECT u.a FROM u WHERE" + a + "u.x = :x", "A"},
		{"INSERT with SELECT in parentheses", "INSERT INTO t (a) (SELECT u.a FROM u WHERE" + a + "u.x = :x)", "A"},
		{"INSERT with UNION in a WITH", "WITH w AS (INSERT INTO t (a) SELECT u.a FROM u WHERE u.x = :x UNION SELECT v.a FROM v WHERE" + a + "v.x = :x RETURNING a) SELECT 1", "A"},
		{"several names in the order of the file", docs + "\n-- @opt Z\nAND d.x = :x" + a + "AND d.y = :y", "Z A"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, err := parse(c.sql)
			if err != nil {
				t.Fatal(err)
			}
			if got := filters(q); got != c.want {
				t.Errorf("%s\ngot  %q\nwant %q", c.sql, got, c.want)
			}
		})
	}
}

// joined returns a query that joins UNIONs of two sides, each with a name of its own.
func joined(unions int) string {
	src := "SELECT\n1 FROM t"
	for i := range unions {
		src += fmt.Sprintf(" JOIN (SELECT 1 FROM t WHERE\n-- @opt A%d\nt.x = :x UNION SELECT 1 FROM t WHERE\n-- @opt B%[1]d\nt.x = :x) u%[1]d ON true", i)
	}
	return src
}

func TestManyFilters(t *testing.T) {
	q, err := parse(joined(8))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(q.Filters()); n != 256 {
		t.Errorf("%d lists, want 256", n)
	}
	if _, err := parse(joined(9)); err == nil || !strings.Contains(err.Error(), "q.sql:2: Q: too many ways") {
		t.Errorf("got %v", err)
	}
	many := joined(9)
	if q, err := parse("SELECT 1 FROM t JOIN (" + many + ") s ON true WHERE t.x = :x"); err != nil || filters(q) != "" {
		t.Errorf("%v, %v", q, err)
	}
	src := "WITH RECURSIVE w0 AS (SELECT 1 FROM t WHERE\n-- @opt A\nt.x = :x)"
	for i := range 40 {
		src += fmt.Sprintf(", w%d AS (SELECT 1 FROM w%d a JOIN w%[2]d b ON true)", i+1, i)
	}
	if q, err = parse(src + " SELECT 1 FROM w40"); err != nil || filters(q) != "A" {
		t.Errorf("%v, %v", q, err)
	}
}

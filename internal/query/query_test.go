package query

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

var pg = Options{
	Lex:     LexOptions{DollarQuotes: true, EStrings: true, NestedComments: true},
	Require: map[string]string{"docs": "org_id"},
}

func parse(sql string) (*Query, error) {
	qs, err := Parse("q.sql", "-- name: Q :many\n"+sql, pg)
	if err != nil {
		return nil, err
	}
	return qs[0], nil
}

// sql builds a statement from lines; a line "@opt A" becomes a marker.
func sql(lines ...string) string {
	for i, l := range lines {
		if strings.HasPrefix(l, "@") {
			lines[i] = "-- " + l
		}
	}
	return strings.Join(lines, "\n")
}

const docs = "SELECT 1 FROM docs d WHERE d.org_id = :org"

func TestRejects(t *testing.T) {
	cases := []struct{ name, sql, want string }{
		// G1
		{"G1 typo", sql(docs, "@otp A", "AND d.x = 1"), "unknown marker"},
		{"G1 no name", sql(docs, "@opt", "AND d.x = 1"), "unknown marker"},
		{"G1 lower-case name", sql(docs, "@opt a", "AND d.x = 1"), "unknown marker"},
		{"G1 text after the name", sql(docs, "@opt A b", "AND d.x = 1"), "unknown marker"},
		{"G1 text before the marker", sql(docs, "-- see @opt A", "AND d.x = 1"), "whole comment"},
		{"G1 text before a sort marker", sql(docs, "-- see @sort A", "AND d.x = 1"), "whole comment"},
		{"G1 block comment", docs + "/* @opt A */ AND d.x = 1", "not in /* */"},
		{"G1 block comment, sort", docs + "/* @sort A */ AND d.x = 1", "not in /* */"},
		{"G1 after the condition", sql(docs, "AND d.x = 1 -- @opt A", "AND d.y = 1"), "@opt A must be on its own line"},
		{"G1 at the end", sql(docs, "@opt A"), "marks nothing"},
		{"G1 before the next query", sql(docs, "@opt A", "-- name: R :many", "SELECT 1"), "marks nothing"},
		{"G1 two markers", sql(docs, "@opt A", "@opt B", "AND d.x = 1"), "two markers"},
		{"G1 select list", sql("SELECT", "@opt A", "1 FROM t"), "must be before one condition"},
		{"G1 inside a condition", sql(docs, "AND d.x", "@opt A", "= 1"), "inside an expression"},
		{"G1 sort on a condition", sql(docs, "@sort A", "AND d.x = 1"), "@sort A cannot mark a AND condition"},
		{"G1 sort on nothing sortable", sql("SELECT", "@sort A", "1 FROM t"), "@sort A must be before one item of ORDER BY"},
		{"G1 before the final semicolon", sql(docs, "@opt A", ";"), "one statement"},
		// G2
		{"G2 AND then OR", sql("SELECT 1 FROM t WHERE t.a = 1", "@opt A", "AND t.b = 1 OR t.c = 1"), "mixed"},
		{"G2 OR then AND", sql("SELECT 1 FROM t WHERE t.a = 1", "@opt A", "OR t.b = 1 AND t.c = 1"), "mixed"},
		{"G2 in a group", sql(docs, "AND (d.a = 1", "@opt A", "OR d.b = 1 AND d.c = 1)"), "mixed"},
		// G3
		{"G3 NOT", sql(docs, "AND NOT (", "@opt A", "d.x = 1", "@opt B", "OR d.y = 1)"), "inside NOT"},
		{"G3 NOT EXISTS", sql(docs, "AND NOT EXISTS (SELECT 1 FROM u WHERE", "@opt A", "u.x = 1)"), "inside NOT"},
		{"G3 NOT IN", sql(docs, "AND d.id NOT IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside NOT"},
		{"G3 NOT before IN", sql(docs, "AND NOT d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside NOT"},
		{"G3 NOT before a tuple IN", sql(docs, "AND NOT (d.id, 1) IN (SELECT u.id, 1 FROM u WHERE", "@opt A", "u.x = 1)"), "inside NOT"},
		{"G3 IN compared with false", sql(docs, "AND false = d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 IN after IS", sql(docs, "AND d.a IS DISTINCT FROM d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 IN then IS FALSE", sql(docs, "AND d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) IS FALSE"), "inside an expression"},
		{"G3 marker left of IN", sql(docs, "AND (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) IN (SELECT 1)"), "inside an expression"},
		{"G3 group compared with false", sql(docs, "AND (", "@opt A", "d.x = 1", "@opt B", "OR d.y = 1) = false"), "inside an expression"},
		{"G3 ALL", sql(docs, "AND d.id > ALL (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 CASE", sql(docs, "AND CASE WHEN", "@opt A", "d.x = 1 THEN true END"), "inside an expression"},
		{"G3 count", sql(docs, "AND 0 = (SELECT count(*) FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 ON of a LEFT JOIN", sql("SELECT 1 FROM t LEFT JOIN u ON u.t = t.id AND (", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) WHERE u.t IS NULL"), "A marks an OR condition in an outer join"},
		{"G3 ON of a RIGHT JOIN", sql("SELECT 1 FROM t RIGHT JOIN u ON (", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1)"), "in an outer join"},
		{"G3 ON of a FULL JOIN", sql("SELECT 1 FROM t FULL JOIN u ON (", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1)"), "in an outer join"},
		{"G3 left of a RIGHT JOIN", sql("SELECT 1 FROM (SELECT * FROM t WHERE", "@opt A", "t.x = 1", "@opt B", "OR t.y = 1) s RIGHT JOIN u ON TRUE"), "in an outer join"},
		{"G3 left of a later RIGHT JOIN", sql("SELECT 1 FROM t JOIN u ON (", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) RIGHT JOIN v ON TRUE"), "in an outer join"},
		{"G3 right of a LEFT JOIN", sql("SELECT 1 FROM t LEFT JOIN (SELECT * FROM u WHERE EXISTS (SELECT 1 FROM v WHERE", "@opt A", "v.x = 1", "@opt B", "OR v.y = 1)) s ON TRUE"), "in an outer join"},
		{"G3 CTE in a LEFT JOIN", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) SELECT 1 FROM t LEFT JOIN w ON TRUE"), "w contains markers on OR conditions and cannot be used in an outer join"},
		{"G3 CTE left of a RIGHT JOIN", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) SELECT 1 FROM w RIGHT JOIN t ON TRUE"), "cannot be used in an outer join"},
		{"G3 CTE below a LEFT JOIN", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) SELECT 1 FROM t LEFT JOIN (SELECT 1 FROM w) s ON TRUE"), "cannot be used in an outer join"},
		{"G3 CTE through another in a LEFT JOIN", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1), z AS (SELECT * FROM w) SELECT 1 FROM t LEFT JOIN z ON TRUE"), "z contains markers on OR"},
		{"G3 CTE through one with other markers", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1), z AS (SELECT * FROM w WHERE", "@opt C", "w.x = 1) SELECT 1 FROM t LEFT JOIN z ON TRUE"), "z contains markers on OR"},
		{"G3 two CTEs with one name", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) SELECT 1 FROM (WITH w AS (SELECT 1) SELECT 1 FROM w) s LEFT JOIN w ON TRUE"), "w contains markers on OR"},
		{"G3 two CTEs with one name, marked twice", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1", "@opt B", "OR u.y = 1) SELECT 1 FROM (WITH w AS (SELECT * FROM v WHERE", "@opt C", "v.x = 1) SELECT 1 FROM w) s LEFT JOIN w ON TRUE"), "w contains markers on OR"},
		{"G3 EXCEPT", sql("SELECT 1 FROM t EXCEPT SELECT 1 FROM u WHERE", "@opt A", "u.x = 1"), "EXCEPT"},
		{"G3 INTERSECT after EXCEPT", sql("SELECT 1 FROM t EXCEPT SELECT 1 FROM u INTERSECT SELECT 1 FROM v WHERE", "@opt A", "v.x = 1"), "EXCEPT"},
		{"G3 CTE after ON conflict()", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t JOIN u ON conflict (t.id) WHERE t.id NOT IN (SELECT id FROM w)"), "w contains markers and cannot be used inside a condition"},
		{"G3 CTE in LIMIT", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t LIMIT (SELECT w.id FROM w)"), "w contains markers and cannot be used in LIMIT"},
		{"G3 CTE in OFFSET", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t OFFSET (SELECT w.id FROM w)"), "w contains markers and cannot be used in LIMIT"},
		{"G3 CTE in FETCH", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t FETCH FIRST (SELECT w.id FROM w) ROWS ONLY"), "w contains markers and cannot be used in LIMIT"},
		{"G3 CTE in a relation below LIMIT", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t LIMIT (SELECT z.id FROM (SELECT w.id FROM w) z)"), "w contains markers and cannot be used in LIMIT"},
		{"G3 CTE in an argument of a function", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t, generate_series(1, (SELECT w.id FROM w)) s"), "w contains markers and cannot be used in LIMIT"},
		{"G3 CTE in the same after USING", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) DELETE FROM t USING generate_series(1, (SELECT w.id FROM w)) s WHERE t.id = :id"), "w contains markers and cannot be used in LIMIT"},
		{"G3 CTE in NOT EXISTS", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t WHERE NOT EXISTS (SELECT 1 FROM w)"), "w contains markers and cannot be used inside a condition"},
		{"G3 CTE in ON", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t JOIN v ON NOT EXISTS (SELECT 1 FROM w)"), "inside a condition"},
		{"G3 CTE in HAVING", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t GROUP BY 1 HAVING 0 = (SELECT count(*) FROM w)"), "inside a condition"},
		{"G3 CTE in a UNION in a condition", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t WHERE t.id NOT IN (SELECT 1 UNION SELECT w.id FROM w)"), "inside a condition"},
		{"G3 CTE below a condition", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t WHERE t.id NOT IN (SELECT s.id FROM (SELECT w.id FROM w) s)"), "inside a condition"},
		{"G3 CTE through another CTE", sql("WITH RECURSIVE w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1), z AS (SELECT * FROM w) SELECT 1 FROM t WHERE t.id NOT IN (SELECT z.id FROM z)"), "z contains markers"},
		{"G3 CTE after EXCEPT", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT t.id FROM t EXCEPT SELECT w.id FROM w"), "cannot be used after EXCEPT"},
		{"G3 CTE after EXCEPT in parentheses", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT t.id FROM t EXCEPT (SELECT w.id FROM w)"), "cannot be used after EXCEPT"},
		{"G3 CTE after EXCEPT and INTERSECT", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT t.id FROM t EXCEPT SELECT 1 INTERSECT SELECT w.id FROM w"), "cannot be used after EXCEPT"},
		{"G3 marker left of IN, in an operand", sql(docs, "AND coalesce((SELECT 1 FROM u WHERE", "@opt A", "u.x = 1), 2) IN (SELECT 1)"), "inside an expression"},
		{"G3 IN list", sql(docs, "AND d.id IN (1, (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1))"), "inside an expression"},
		{"G3 scalar subquery as a condition", sql(docs, "AND (SELECT u.ok FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 EXISTS compared", sql(docs, "AND EXISTS (SELECT 1) = (SELECT u.ok FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 function", sql(docs, "AND f(d.a) AND coalesce(d.x,", "@opt A", "d.y)"), "inside an expression"},
		{"G3 IN after LIKE", sql(docs, "AND 'x' LIKE d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 IN after a parenthesis", sql(docs, "AND (d.a) = d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 CTE read in FROM of a condition's CTE", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t GROUP BY 1 HAVING true AND NOT EXISTS (SELECT 1 FROM t JOIN w ON true)"), "inside a condition"},
		{"G3 CTE chain written backwards", sql("WITH RECURSIVE z AS (SELECT * FROM y), y AS (SELECT * FROM w), w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t WHERE t.id NOT IN (SELECT z.id FROM z)"), "z contains markers"},
		{"G3 second arm of a UNION in a condition", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t WHERE t.id NOT IN (SELECT 1 EXCEPT SELECT 2 UNION SELECT w.id FROM w)"), "cannot be used"},
		{"G3 scalar subquery that looks like a list", sql(docs, "AND (SELECT u.ok FROM u WHERE u.a", "@opt A", "AND u.x)"), "inside an expression"},
		{"G3 names the inner marker", sql(docs, "@opt A", "AND NOT (d.a", "@opt B", "AND d.b)"), "@opt B: markers"},
		{"G3 IN after a minus and parentheses", sql(docs, "AND - (d.id) IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 IN after a minus", sql(docs, "AND - d.id IN (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1)"), "inside an expression"},
		{"G3 ON of a join in parentheses", sql("SELECT 1 FROM (t JOIN u ON t.id NOT IN (SELECT v.id FROM v WHERE", "@opt A", "v.x = 1))"), "it is no relation of FROM"},
		{"G3 the same after another join", sql("SELECT 1 FROM w JOIN (t JOIN u ON NOT EXISTS (SELECT 1 FROM v WHERE", "@opt A", "v.x = 1)) ON true"), "it is no relation of FROM"},
		{"G3 the same without an ON", sql("SELECT 1 FROM w CROSS JOIN (t JOIN u ON NOT EXISTS (SELECT 1 FROM v WHERE", "@opt A", "v.x = 1))"), "it is no relation of FROM"},
		{"G3 the same after USING", sql("DELETE FROM w USING (t JOIN u ON NOT EXISTS (SELECT 1 FROM v WHERE", "@opt A", "v.x = 1)) WHERE w.id = :id"), "it is no relation of FROM"},
		{"G3 argument of a function in FROM", sql("SELECT 1 FROM t, generate_series(1, (SELECT v.id FROM v WHERE", "@opt A", "v.x = 1)) s"), "it is no relation of FROM"},
		{"G3 LIMIT", sql("SELECT 1 FROM t LIMIT (SELECT v.id FROM v WHERE", "@opt A", "v.x = 1)"), "inside LIMIT"},
		{"G3 OFFSET", sql("SELECT 1 FROM t OFFSET (SELECT v.id FROM v WHERE", "@opt A", "v.x = 1)"), "inside OFFSET"},
		{"G3 FETCH", sql("SELECT 1 FROM t FETCH FIRST (SELECT v.id FROM v WHERE", "@opt A", "v.x = 1) ROWS ONLY"), "inside FETCH"},
		// G4
		{"G4 AND in OR", sql(docs, "AND (d.o = :v OR (d.s = :v", "@opt A", "AND d.e = 1))"), "AND condition inside an OR"},
		{"G4 AND in optional OR", sql(docs, "AND (d.o = :v", "@opt P", "OR (d.s = :v", "@opt A", "AND d.e = 1))"), "AND condition inside an OR"},
		{"G4 all optional", sql(docs, "AND (d.x = 1 OR (", "@opt A", "d.y = 1", "@opt B", "AND d.z = 1))"), "AND condition inside an OR"},
		{"G4 first in the OR", sql(docs, "AND ((", "@opt A", "d.y = 1", "AND d.z = 1) OR d.x = 1)"), "AND condition inside an OR"},
		{"G4 subquery in OR", sql(docs, "AND (d.x = 1 OR EXISTS (SELECT 1 FROM u WHERE u.id = d.id", "@opt A", "AND u.y = 1))"), "AND condition inside an OR"},
		{"G4 only condition of a subquery in OR", sql(docs, "AND (d.x = 1 OR EXISTS (SELECT 1 FROM u WHERE", "@opt A", "u.y = 1))"), "AND condition inside an OR"},
		{"G4 JOIN in OR", sql(docs, "AND (d.x = 1 OR EXISTS (SELECT 1 FROM u", "@opt A", "JOIN v ON v.id = u.id))"), "JOIN inside an OR"},
		{"G4 JOIN in optional OR", sql(docs, "AND (", "@opt P", "d.x = 1", "@opt Q", "OR EXISTS (SELECT 1 FROM u", "@opt A", "JOIN v ON v.id = u.id))"), "JOIN inside an OR"},
		{"G4 in a mixed level", sql(docs, "AND d.a = 1 OR d.b = 1 AND (d.c = 1", "@opt A", "AND d.e = 1)"), "AND condition inside an OR"},
		{"G4 deeper", sql(docs, "AND (d.x = 1 OR (d.y = 1 AND (d.z = 1 OR (d.w = 1", "@opt A", "AND d.v = 1))))"), "AND condition inside an OR"},
		// G5
		{"G5 OR then AND", sql(docs, "AND (d.x = 1", "@opt A", "OR d.y = 1)", "@opt A", "AND d.z = 1"), "marks an OR condition and something else"},
		{"G5 JOIN then OR", sql("SELECT 1 FROM t", "@opt A", "JOIN u ON u.id = t.id WHERE t.x = 1", "@opt A", "OR u.y = 1"), "marks an OR condition and something else"},
		{"G5 last name", sql("SELECT 1 FROM t WHERE", "@opt B", "t.b = 1", "AND (t.x = 1", "@opt A", "OR t.y = 1) ORDER BY", "@opt A", "t.z"), "A marks an OR condition and something else"},
		// G6
		{"G6 alias always used", sql("SELECT f.x FROM t", "@opt F", "JOIN f ON f.id = t.id"), "always used"},
		{"G6 quoted alias", sql("SELECT \"f\".x FROM t", "@opt F", "JOIN f ON f.id = t.id"), "always used"},
		{"G6 alias not unique", sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id WHERE EXISTS (SELECT 1 FROM f)"), "unique"},
		{"G6 no alias", sql("SELECT 1 FROM t", "@opt F", "JOIN (SELECT 1) ON true"), "needs an alias"},
		{"G6 two independent joins", sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id", "@opt G", "JOIN g ON g.id = t.id WHERE", "@opt X", "f.a = g.a"), "needs both"},
		{"G6 circular", sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id", "@opt G", "JOIN g ON g.id = f.id", "@opt F", "JOIN h ON h.id = g.id"), "depends on itself"},
		{"G6 alias of a join in parentheses", sql("SELECT g.x FROM t", "@opt F", "JOIN (f JOIN g ON true) ON f.id = t.id"), "g comes from the optional JOIN F"},
		{"G6 alias used in LIMIT", sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id LIMIT f"), "f comes from the optional JOIN F (line 3)"},
		// G7
		{"G7 missing", "SELECT 1 FROM docs d", "docs needs the condition d.org_id"},
		{"G7 optional", sql("SELECT 1 FROM docs d WHERE", "@opt A", "d.org_id = :org"), "needs the condition"},
		{"G7 optional, not first", sql("SELECT 1 FROM docs d WHERE d.a = 1", "@opt A", "AND d.org_id = :org"), "needs the condition"},
		{"G7 under OR", "SELECT 1 FROM docs d WHERE d.org_id = :org OR d.x = 1", "needs the condition"},
		{"G7 mixed", "SELECT 1 FROM docs d WHERE d.org_id = :org AND d.x = 1 OR d.y = 1", "needs the condition"},
		{"G7 negated", "SELECT 1 FROM docs d WHERE NOT d.org_id = :org", "needs the condition"},
		{"G7 compared again", "SELECT 1 FROM docs d WHERE d.org_id = :org = false", "needs the condition"},
		{"G7 not equal", "SELECT 1 FROM docs d WHERE d.org_id <> :org", "needs the condition"},
		{"G7 literal", "SELECT 1 FROM docs d WHERE d.org_id = 1", "needs the condition"},
		{"G7 expression", "SELECT 1 FROM docs d WHERE d.org_id = :org + 1", "needs the condition"},
		{"G7 other column", "SELECT 1 FROM docs d WHERE d.id = :org", "needs the condition"},
		{"G7 other table", "SELECT 1 FROM docs d, t WHERE t.org_id = :org", "needs the condition"},
		{"G7 itself", "SELECT 1 FROM docs d WHERE d.org_id = d.org_id", "needs the condition"},
		{"G7 circular", "SELECT 1 FROM docs a JOIN docs b ON a.org_id = b.org_id", "needs the condition"},
		{"G7 ON of another LEFT JOIN", "SELECT 1 FROM docs a LEFT JOIN u ON a.org_id = :org", "needs the condition"},
		{"G7 left side through LEFT JOIN", "SELECT 1 FROM docs a LEFT JOIN docs b ON b.org_id = :org AND a.org_id = b.org_id", "a.org_id"},
		{"G7 ON of RIGHT JOIN", "SELECT 1 FROM u RIGHT JOIN docs a ON a.org_id = :org", "needs the condition"},
		{"G7 ON of FULL JOIN", "SELECT 1 FROM u FULL JOIN docs a ON a.org_id = :org", "needs the condition"},
		{"G7 subquery", docs + " AND EXISTS (SELECT 1 FROM docs e WHERE e.id = d.parent)", "e.org_id"},
		{"G7 second UNION arm", docs + " UNION SELECT 1 FROM docs e", "e.org_id"},
		{"G7 comma", "SELECT 1 FROM docs a, docs b WHERE a.org_id = :org", "b.org_id"},
		{"G7 comma after a join", "SELECT 1 FROM t JOIN u ON true, docs b", "b.org_id"},
		{"G7 joins in parentheses", "SELECT 1 FROM (t JOIN docs b ON true)", "b.org_id"},
		{"G7 schema", "SELECT 1 FROM public.docs b", "b.org_id"},
		{"G7 quoted", "SELECT 1 FROM \"docs\" b", "b.org_id"},
		{"G7 ONLY", "SELECT 1 FROM ONLY docs b", "b.org_id"},
		{"G7 CTE", "WITH w AS (SELECT * FROM docs) SELECT 1 FROM w", "docs.org_id"},
		{"G7 UPDATE", "UPDATE docs SET x = 1 WHERE docs.id = :id", "docs.org_id"},
		{"G7 DELETE", "DELETE FROM docs WHERE docs.id = :id", "docs.org_id"},
		{"G7 DELETE USING", "DELETE FROM t USING docs d WHERE d.id = t.id AND t.id = :id", "d.org_id"},
		{"G7 outer row from NOT EXISTS", "SELECT 1 FROM docs d WHERE NOT EXISTS (SELECT 1 FROM t WHERE d.org_id = :org)", "d.org_id"},
		{"G7 outer row through NOT EXISTS", "SELECT 1 FROM docs d WHERE NOT EXISTS (SELECT 1 FROM docs e WHERE e.org_id = :org AND d.org_id = e.org_id)", "d.org_id"},
		{"G7 outer row through NOT EXISTS, swapped", "SELECT 1 FROM docs d WHERE NOT EXISTS (SELECT 1 FROM docs e WHERE e.org_id = :org AND e.org_id = d.org_id)", "d.org_id"},
		{"G7 outer row from NOT EXISTS, swapped", "SELECT 1 FROM docs d WHERE NOT EXISTS (SELECT 1 FROM t WHERE :org = d.org_id)", "d.org_id"},
		{"G7 unqualified in a subquery", docs + " AND EXISTS (SELECT 1 FROM docs e WHERE org_id = :org)", "e.org_id"},
		{"G7 unqualified with two tables", "SELECT 1 FROM docs, t WHERE org_id = :org", "docs.org_id"},
		{"G7 upsert", "INSERT INTO docs (id, org_id) VALUES (:id, :org) ON CONFLICT (id) DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert, conflict target only", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) WHERE docs.org_id = :org DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert under OR", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org OR true", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert optional", sql("INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE", "@opt A", "docs.org_id = :org"), "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert other column", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.id = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert new row only", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE excluded.org_id = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert literal", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert not equal", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id <> :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 condition in a comment after a number", "SELECT 1 FROM docs d WHERE d.x = 0xe-- AND d.org_id = :org", "d.org_id = :param"},
		{"G7 condition in a continued string", "SELECT 1 FROM docs d WHERE d.x = E'a'\n'b'\n'\\' AND d.org_id = :org AND d.y = ' AND d.z = ''", "d.org_id = :param"},
		{"G7 quoted table in another case", "SELECT 1 FROM \"Docs\" d", "d.org_id = :param"},
		{"G7 upsert on a quoted table in another case", "INSERT INTO \"Docs\" (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on Docs"},
		{"G7 table with escapes in its name", "SELECT 1 FROM U&\"d\\006fcs\"", "not supported"},
		{"G7 table with escapes in its name, lower case", "SELECT 1 FROM u&\"docs\"", "not supported"},
		{"G7 alias set", "SELECT 1 FROM t set JOIN docs d ON true", "d.org_id = :param"},
		{"G7 alias set of a table update", "SELECT 1 FROM update set JOIN docs d ON true", "d.org_id = :param"},
		{"G7 alias set after USING", "DELETE FROM t USING u set, docs d WHERE t.id = :id", "d.org_id = :param"},
		{"G3 quoted CTE in another case", sql("WITH v AS (SELECT u FROM b WHERE b.x = 1", "@opt A", "AND b.y = 2) SELECT 1 FROM t WHERE NOT EXISTS (SELECT 1 FROM \"V\")"), "inside a condition"},
		{"G7 upsert after UNION", "INSERT INTO docs (id) SELECT 1 UNION ALL SELECT 2 ON CONFLICT (id) DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 second upsert", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org ON CONFLICT (k) DO UPDATE SET x = 2", "ON CONFLICT DO UPDATE on docs"},
		{"G7 second upsert, conflict target only", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org ON CONFLICT (k) WHERE docs.org_id = :org DO UPDATE SET x = 2", "ON CONFLICT DO UPDATE on docs"},
		{"G7 first upsert", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 ON CONFLICT (k) DO UPDATE SET x = 2 WHERE docs.org_id = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 insert or replace", "INSERT OR REPLACE INTO docs (id, org_id) VALUES (:id, :org)", "OR REPLACE on docs"},
		{"G7 update or replace", "UPDATE OR REPLACE docs SET x = 1 WHERE org_id = :org", "OR REPLACE on docs"},
		{"G7 update or ignore", "UPDATE OR IGNORE docs SET x = 1 WHERE id = :id", "docs.org_id = :param"},
		{"G7 renamed columns", "SELECT 1 FROM docs AS d(org_id, id) WHERE d.org_id = :org", "cannot be renamed"},
		{"G7 renamed columns after ONLY ()", "SELECT 1 FROM ONLY (docs) AS d(org_id, id) WHERE org_id = :org", "cannot be renamed"},
		{"G7 join in ONLY ()", "SELECT 1 FROM ONLY (t JOIN docs d ON true)", "one table expected"},
		{"G7 renamed columns after *", "SELECT 1 FROM docs * AS d(org_id, id) WHERE org_id = :org", "cannot be renamed"},
		{"G7 replace after WITH", "WITH v AS (SELECT 1) REPLACE INTO docs (id, org_id) VALUES (:id, :org)", "REPLACE is not supported"},
		{"G7 string as a table", "INSERT OR REPLACE INTO 'docs' (id) VALUES (:id)", "without single quotes"},
		{"G7 string as a table after a schema", "SELECT 1 FROM main.'docs'", "without single quotes"},
		{"G7 string as a table before a column", "INSERT INTO docs AS 'd' (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE 'excluded'.org_id = :org", "without single quotes"},
		{"G3 string as the name of a CTE", sql("WITH 'v' AS (SELECT u FROM b WHERE b.x = 1", "@opt A", "AND b.y = 2) SELECT 1 FROM t WHERE NOT EXISTS (SELECT 1 FROM v)"), "without single quotes"},
		{"G7 string as an alias", "SELECT 1 FROM docs AS 'd', t docs WHERE docs.org_id = :org", "without single quotes"},
		{"G7 string as an alias without AS", "SELECT 1 FROM docs 'd', t docs WHERE docs.org_id = :org", "without single quotes"},
		{"G3 CTE in a function named conflict", sql("WITH w AS (SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t JOIN u ON conflict((SELECT count(*) FROM w)) WHERE t.x = 1"), "inside a condition"},
		{"G3 function named conflict", sql("SELECT 1 FROM t JOIN u ON conflict((SELECT count(*) FROM w WHERE", "@opt A", "w.x = 1)) WHERE t.x = 1"), "inside ON CONFLICT"},
		{"G8 in a CTE before a missing one", "WITH v AS (DELETE FROM t),", "UPDATE and DELETE"},
		{"G7 upsert before UNION", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 UNION SELECT 1 WHERE docs.org_id = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 joins after a column named conflict", "SELECT 1 FROM t JOIN u ON conflict JOIN docs d ON true", "d.org_id = :param"},
		{"G7 table after a function named conflict", "SELECT 1 FROM t JOIN u ON conflict(1), docs d", "d.org_id = :param"},
		{"G7 upsert with a target that has a WHERE", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) WHERE id > 1 DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 joins after an alias named window", "SELECT 1 FROM t window JOIN docs d ON true", "d.org_id = :param"},
		{"G7 a join after WHERE", "SELECT 1 FROM t WHERE t.a JOIN docs d ON true", "cannot tell how the table docs"},
		{"G7 with a schema, not read", "SELECT 1 FROM t WHERE t.a JOIN LATERAL public.docs d ON true", "cannot tell how the table docs"},
		{"G7 with a schema named excluded, not read", "SELECT 1 FROM t WHERE t.a JOIN excluded.docs d ON true", "cannot tell how the table docs"},
		{"G7 with a schema in an INSERT, not read", "INSERT INTO t (id) SELECT 1 FROM u WHERE u.a JOIN public.docs d ON true", "cannot tell how the table docs"},
		{"G7 in parentheses, not read", "SELECT 1 FROM t WHERE t.a JOIN (docs d JOIN v ON true) ON true", "cannot tell how the table docs"},
		{"G7 ONLY, not read", "SELECT 1 FROM t WHERE t.a JOIN ONLY docs d ON true", "cannot tell how the table docs"},
		{"G7 column like a listed table", "SELECT 1 FROM t WHERE t.a IS DISTINCT FROM docs", "cannot tell how the table docs"},
		{"G3 a table that was not read", sql("WITH w AS (SELECT * FROM u WHERE", "@opt A", "u.x = 1) SELECT 1 FROM t WHERE t.a JOIN w ON true"), "cannot tell how the table w"},
		{"G7 the same table again, not read", "SELECT 1 FROM docs WHERE docs.org_id = :org AND docs.x JOIN docs ON true", "cannot tell how the table docs"},
		{"G7 SELECT INTO", "SELECT 1 INTO docs FROM t", "cannot tell how the table docs"},
		{"G7 a second UPDATE", "SELECT 1 FROM t FOR UPDATE docs", "cannot tell how the table docs"},
		{"G7 upsert on a constraint", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT ON CONSTRAINT k DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert on any conflict", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT DO UPDATE SET x = 1", "ON CONFLICT DO UPDATE on docs"},
		{"G7 column named as", "SELECT d.as FROM docs d", "d.org_id = :param"},
		{"G7 label as", "SELECT 1 AS as FROM docs d", "d.org_id = :param"},
		{"G7 IN without parentheses", "SELECT 1 FROM t WHERE t.id IN docs", "after IN"},
		{"G7 IN without parentheses in a call", "SELECT position(a in b), (t.id IN docs) FROM t", "after IN"},
		{"G3 CTE after INSERT", sql("INSERT INTO t WITH v AS (SELECT u FROM b WHERE b.x = 1", "@opt A", "AND b.y = 2) SELECT u FROM z WHERE NOT EXISTS (SELECT 1 FROM v)"), "inside a condition"},
		{"G3 CTE after SEARCH", sql("WITH RECURSIVE r AS (SELECT 1) SEARCH DEPTH FIRST BY id SET o, v AS (SELECT u FROM b WHERE b.x = 1", "@opt A", "AND b.y = 2) SELECT 1 FROM t WHERE NOT EXISTS (SELECT 1 FROM v)"), "inside a condition"},
		{"G3 ON of an earlier outer join", sql("SELECT 1 FROM a LEFT JOIN b JOIN c ON c.x = b.x AND (", "@opt A", "c.p = 1", "@opt B", "OR c.q = 2) AND c.z = 1 ON b.u = a.u"), "ON of every JOIN"},
		{"G3 ON of an earlier outer join, USING", "SELECT 1 FROM a LEFT JOIN b JOIN c USING (x) ON b.u = a.u", "ON of every JOIN"},
		{"G3 ON of an earlier outer join, NATURAL", "SELECT 1 FROM a LEFT JOIN b NATURAL JOIN c ON b.u = a.u", "ON of every JOIN"},
		{"G3 ON of an earlier outer join, CROSS", "SELECT 1 FROM a LEFT JOIN b CROSS JOIN c ON b.u = a.u", "ON of every JOIN"},
		{"G3 ON of the first of three joins", "SELECT 1 FROM a LEFT JOIN b JOIN c ON b.x = c.x JOIN e ON e.x = c.x ON b.u = a.u", "ON of every JOIN"},
		{"G7 upsert after one of another table", "WITH w AS (INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 RETURNING id) INSERT INTO t (id) SELECT id FROM w", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert with alias", "INSERT INTO public.docs AS d (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1", "WHERE d.org_id"},
		{"G7 value first, other column", "SELECT 1 FROM docs d WHERE :org = d.id", "d.org_id"},
		{"G7 value first in ON of another LEFT JOIN", "SELECT 1 FROM docs a LEFT JOIN u ON :org = a.org_id", "a.org_id"},
		{"G7 swapped left side through LEFT JOIN", "SELECT 1 FROM docs a LEFT JOIN docs b ON b.org_id = :org AND b.org_id = a.org_id", "a.org_id"},
		{"G7 equals an expression", "SELECT 1 FROM docs d WHERE d.org_id = lower(:org)", "d.org_id"},
		{"G7 an expression equals", "SELECT 1 FROM docs d WHERE lower(:org) = d.org_id", "d.org_id"},
		{"G7 a sum equals", "SELECT 1 FROM docs d WHERE :org + 1 = d.org_id", "d.org_id"},
		{"G7 value on both sides of another", "SELECT 1 FROM docs d WHERE :a = :b", "d.org_id"},
		{"G7 operator instead of a dot", "SELECT 1 FROM docs d WHERE d - org_id = :org", "d.org_id"},
		{"G7 string that is an equals sign", "SELECT 1 FROM docs d WHERE d.org_id \"=\" :org", "d.org_id"},
		{"G7 no conditions at all", "SELECT 1 FROM docs d WHERE", "d.org_id"},
		{"G7 unfinished condition", "SELECT 1 FROM docs d WHERE d.a = 1 AND", "d.org_id"},
		{"G7 UNION in a CTE", "WITH w AS (SELECT 1 UNION SELECT 1 FROM docs e) SELECT 1", "e.org_id"},
		{"G7 INTERSECT", docs + " INTERSECT SELECT 1 FROM docs e", "e.org_id"},
		{"G7 nested parentheses", "SELECT 1 FROM ((SELECT 1 FROM docs e) LIMIT 1) x", "e.org_id"},
		{"G7 scalar subquery", "SELECT 1 + (((SELECT 1 FROM docs e))) + 1", "e.org_id"},
		{"G7 LATERAL", "SELECT 1 FROM LATERAL docs e", "e.org_id"},
		{"G7 after a function", "SELECT 1 FROM f(1) WITH ORDINALITY x, docs e", "e.org_id"},
		{"G7 after a subquery", "SELECT 1 FROM (SELECT 1) x, docs e", "e.org_id"},
		{"G7 after a column list", "SELECT 1 FROM f(1) AS x(a, b), docs e", "e.org_id"},
		{"G7 after a table with AS", "SELECT 1 FROM t AS x, docs AS e", "e.org_id"},
		{"G7 three relations", "SELECT 1 FROM t, u, docs e", "e.org_id"},
		{"G7 comma after ON", "SELECT 1 FROM t JOIN u ON f(t.a, 1), v, docs e", "e.org_id"},
		{"G7 upsert under AND and OR", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org AND true OR true", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert other table", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE t.org_id = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert with an expression", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = -:org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert new row compared with itself", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE excluded.org_id = excluded.org_id", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert other column of the new row", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = excluded.id", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert compared with the value only", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE :org = :id", "ON CONFLICT DO UPDATE on docs"},
		{"G7 unqualified expression", "SELECT 1 FROM docs WHERE org_id + 1 = :org", "docs.org_id"},
		{"G7 unknown alias", "SELECT 1 FROM docs d WHERE x.org_id = :org", "d.org_id"},
		{"G7 SELECT DISTINCT without columns", "SELECT DISTINCT FROM docs d", "d.org_id"},
		{"G7 after IS NULL", "SELECT t.x IS NULL FROM docs d", "d.org_id"},
		{"G7 after NOT", "SELECT NOT true FROM docs d", "d.org_id"},
		{"G7 upsert compared with a call", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE lower(:org) = docs.org_id", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert operator instead of a dot", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs - org_id = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert expression", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id + 1 = :org", "ON CONFLICT DO UPDATE on docs"},
		{"G7 upsert unfinished", "INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE", "ON CONFLICT DO UPDATE on docs"},
		// G8
		{"G8 DELETE", "DELETE FROM t", "UPDATE and DELETE"},
		{"G8 DELETE optional", sql("DELETE FROM t WHERE", "@opt A", "t.a = :a"), "UPDATE and DELETE"},
		{"G8 DELETE OR", "DELETE FROM t WHERE t.a = :a OR t.b = 1", "UPDATE and DELETE"},
		{"G8 DELETE mixed", "DELETE FROM t WHERE t.a = :a AND t.c = 1 OR t.b = 1", "UPDATE and DELETE"},
		{"G8 DELETE value only in an optional part", sql("DELETE FROM t WHERE (t.a = 1", "@opt A", "OR t.b = :b)"), "UPDATE and DELETE"},
		{"G8 UPDATE", "UPDATE t SET a = :a WHERE TRUE", "UPDATE and DELETE"},
		{"G8 in a CTE", "WITH w AS (DELETE FROM t RETURNING *) SELECT 1 FROM w", "UPDATE and DELETE"},
		// names
		{"reserved name", sql(docs, "@opt All", "AND d.x = 1"), "reserved"},
		{"reserved name of a SET item", sql("UPDATE docs d SET x = 1,", "@opt All", "y = 2 WHERE d.org_id = :org"), "reserved"},
		{"G3 below a SET item", sql("UPDATE docs d SET x = (SELECT 1 WHERE NOT (", "@opt A", "d.a = 1 OR d.b = 1)),", "@opt B", "y = 2 WHERE d.org_id = :org"), "inside NOT"},
		{"G3 below an ORDER BY item", sql(docs, "ORDER BY (SELECT 1 WHERE NOT (", "@opt A", "d.a = 1 OR d.b = 1)),", "@sort B", "d.x"), "inside NOT"},
		{"G3 below a sort key", sql(docs, "ORDER BY", "@sort B", "(SELECT 1 WHERE NOT (", "@opt A", "d.a = 1 OR d.b = 1))"), "inside NOT"},
		{"reserved name One", sql(docs, "@opt One", "AND d.x = 1"), "reserved"},
		{"reserved name Everything", sql(docs, "@opt Everything", "AND d.x = 1"), "reserved"},
		{"reserved name Exec", sql(docs, "@opt Exec", "AND d.x = 1"), "reserved"},
		{"reserved name OrderBy", sql(docs, "@opt OrderBy", "AND d.x = 1"), "reserved"},
		{"reserved name Sort", sql(docs, "@opt Sort", "AND d.x = 1"), "reserved"},
		{"sort name twice", sql("SELECT 1 FROM t ORDER BY", "@sort A", "t.a,", "@sort A", "t.b"), "used twice"},
		{"sort name of an opt", sql("SELECT 1 FROM t WHERE", "@opt A", "t.a = 1 ORDER BY", "@sort A", "t.b"), "used twice"},
		{"opt name of a sort", sql("SELECT 1 FROM t ORDER BY", "@sort A", "t.a,", "@opt A", "t.b"), "used twice"},
		{"name inside itself", sql(docs, "@opt A", "AND EXISTS (SELECT 1 FROM u WHERE", "@opt A", "u.x = 1)"), "inside another fragment named A"},
		{"query name twice", "SELECT 1\n-- name: Q :many\nSELECT 2", "exists already"},
		// shape
		{"single optional in group", sql(docs, "AND (", "@opt A", "d.y = 1)"), "ambiguous"},
		{"optional RIGHT JOIN", sql("SELECT 1 FROM t", "@opt F", "RIGHT JOIN f ON f.id = t.id"), "RIGHT and FULL"},
		{"optional FULL JOIN", sql("SELECT 1 FROM t", "@opt F", "FULL OUTER JOIN f ON f.id = t.id"), "RIGHT and FULL"},
		{"optional JOIN with comma", sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id, g"), "comma"},
		{"optional JOIN without ON", sql("SELECT 1 FROM t JOIN g", "@opt F", "JOIN f ON f.id = t.id ON true"), "own ON or USING"},
		{"optional JOIN with no ON", sql("SELECT 1 FROM t", "@opt F", "JOIN f"), "own ON or USING"},
		{"optional JOIN with a comma in ON and after", sql("SELECT 1 FROM t", "@opt F", "JOIN f ON g(f.id, 1), h"), "comma"},
		{"ON with markers and calls and a comma", sql("SELECT 1 FROM t JOIN u ON f(u.a)", "@opt A", "AND u.b = 1, v"), "followed by a comma"},
		{"sort keys apart", sql("SELECT 1 FROM t ORDER BY", "@sort A", "t.a, t.b,", "@sort C", "t.c"), "next to each other"},
		{"sort keys apart by an opt", sql("SELECT 1 FROM t ORDER BY", "@sort A", "t.a,", "@opt B", "t.b,", "@sort C", "t.c"), "next to each other"},
		{"two sorted ORDER BY", sql("SELECT (SELECT 1 FROM u ORDER BY", "@sort A", "u.a) FROM t ORDER BY", "@sort B", "t.b"), "only one ORDER BY"},
		{"sort with DISTINCT ON", sql("SELECT DISTINCT ON (t.a) t.a FROM t ORDER BY", "@sort A", "t.a"), "DISTINCT ON"},
		{"sort with DISTINCT ON, second key", sql("SELECT DISTINCT ON (t.a) t.a FROM t ORDER BY t.a,", "@sort A", "t.b"), "DISTINCT ON"},
		{"sort with USING after a call", sql("SELECT 1 FROM t ORDER BY", "@sort A", "f(t.a) USING >"), "USING is not supported"},
		{"empty sort item", sql("SELECT 1 FROM t ORDER BY", "@sort A", "t.a,"), "ORDER BY item expected"},
		{"empty set item", sql("UPDATE t SET", "@opt A", "a = 1, WHERE t.id = :id"), "SET item expected"},
		{"empty condition", sql(docs, "@opt A", "AND"), "condition expected"},
		// statements
		{"TABLE command", docs + " UNION TABLE docs", "TABLE is not supported"},
		{"MERGE", "MERGE INTO docs d USING s ON d.id = s.id WHEN MATCHED THEN DELETE", "only SELECT"},
		{"MERGE in a CTE", "WITH w AS (MERGE INTO t USING s ON true WHEN MATCHED THEN DELETE) SELECT 1", "MERGE is not supported"},
		{"DDL", "DROP TABLE x", "only SELECT"},
		{"nothing after a dot", "SELECT t., 1", "missing after \".\""},
		{"nothing after AS", "SELECT (SELECT 1 AS)", "missing after \"AS\""},
		{"nothing after DISTINCT", "SELECT 1 IS DISTINCT", "missing after \"DISTINCT\""},
		{"empty", "", "empty query"},
		{"only a semicolon", ";", "empty query"},
		{"two statements", "SELECT 1; DELETE FROM docs", "one statement"},
		{"unbalanced", "SELECT (1", "unbalanced \"(\""},
		{"unbalanced close", "SELECT 1)", "unbalanced \")\""},
		{"crossed", "SELECT (a[1)]", "unbalanced"},
		{"no relation", "SELECT 1 FROM", "relation expected"},
		{"no relation after LATERAL", "SELECT 1 FROM LATERAL", "relation expected"},
		{"no relation in parentheses", "SELECT 1 FROM (t JOIN )", "relation expected"},
		{"no relation after a comma", "SELECT 1 FROM t, WHERE true", "relation expected"},
		{"no relation after a comma in a join", "SELECT 1 FROM t JOIN u ON true, WHERE true", "relation expected"},
		{"no relation after JOIN", "SELECT 1 FROM t JOIN", "relation expected"},
		{"no relation after UPDATE", "UPDATE", "relation expected"},
		{"no relation in a subquery", "SELECT (SELECT 1 FROM)", "relation expected"},
		{"value as a relation", "SELECT 1 FROM :t", "relation expected, found \":t\""},
		{"bad relation", "SELECT 1 FROM 1", "relation expected, found"},
		// tokens
		{"native placeholder", "SELECT $1", "write values as :name, not \"$1\""},
		{"native placeholder and more", "SELECT $1 + 2", "write values as :name, not \"$1\""},
		{"unterminated string", "SELECT 'a", "unterminated string"},
		{"unterminated escape string", `SELECT E'a\'`, "unterminated string"},
		{"unterminated identifier", `SELECT "a`, "unterminated identifier"},
		{"unterminated comment", "SELECT /* /* */", "unterminated comment"},
		{"unterminated dollar string", "SELECT $a$ x $b$", "unterminated $a$"},
		{"carriage return", "SELECT 1\rFROM t", "carriage return"},
		{"carriage return in a comment", "SELECT 1 -- x\rFROM t", "carriage return"},
		{"control character", "SELECT \x01", "unexpected character"},
		{"only a close", "SELECT )", "unbalanced \")\""},
		{"unterminated comment, short", "SELECT /*/", "unterminated comment"},
		{"unterminated string after an escape", "SELECT 'a''", "unterminated string"},
		{"bad header", "SELECT 1\n-- name: r :many", "bad header"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := parse(c.sql); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
	for _, s := range []string{"SELECT 1", "'a'", ";"} {
		if _, err := Parse("q.sql", s, pg); err == nil || !strings.Contains(err.Error(), "before the first") {
			t.Errorf("SQL without a header: %v", err)
		}
	}
}

func TestErrorPosition(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{sql("SELECT 'a", "b'", "/* c", "*/ FROM t", "@opt A", ", u"), "q.sql:7: Q: @opt A must"},
		{sql(docs, "", "@otp A"), "q.sql:4: Q: unknown"},
		{sql("DROP", "TABLE x"), "q.sql:2: Q: only"},
		{sql("SELECT 1", "FROM", "LIMIT 1"), "q.sql:3: Q: relation expected"},
		{"", "q.sql:1: Q: empty"},
		{sql("SELECT 1", "FROM docs d"), "q.sql:3: Q: docs needs"},
		{sql("SELECT 1", "FROM t WHERE", "(t.a"), "q.sql:4: Q: unbalanced"},
	} {
		if _, err := parse(c.sql); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("want %q, got %v", c.want, err)
		}
	}
}

func TestAccepts(t *testing.T) {
	for _, s := range []string{
		"SELECT 1 FROM docs a JOIN docs b ON b.org_id = a.org_id WHERE a.org_id = :org",
		"SELECT 1 FROM docs a JOIN docs b ON a.org_id = b.org_id WHERE a.org_id = :org",
		"SELECT 1 FROM docs a, docs b, docs c WHERE c.org_id = b.org_id AND b.org_id = a.org_id AND a.org_id = :org",
		"SELECT 1 FROM docs a LEFT JOIN docs b ON b.org_id = a.org_id AND b.p = a.id WHERE :org = a.org_id",
		"SELECT 1 FROM docs WHERE org_id = :org AND x = 1",
		"SELECT 1 FROM t JOIN docs b ON :org = b.org_id",
		"SELECT 1 FROM docs a, docs b WHERE a.org_id = :org AND a.org_id = b.org_id",
		sql("WITH w AS (SELECT 1 FROM t WHERE", "@opt A", "t.a), y AS (SELECT 1 FROM w), z AS (SELECT 1 FROM t) SELECT 1 FROM y WHERE EXISTS (SELECT 1 FROM z)"),
		sql("SELECT 1 FROM t WHERE t.x", "@opt A", "AND t.a::text IN (SELECT 1 FROM u WHERE", "@opt B", "u.b)"),
		sql("SELECT DISTINCT ON (t.a) 1 FROM t ORDER BY", "@opt A", "t.a"),
		"INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org AND docs.x = 1",
		sql("SELECT 1 FROM docs d WHERE", "@opt A", "d.x = 1 AND d.org_id = :org"),
		sql("INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE", "@opt A", "docs.x = 1 AND docs.org_id = :org"),
		"SELECT 1 FROM docs a RIGHT JOIN t ON true WHERE a.org_id = :org",
		sql("SELECT 1 FROM t", "@opt D", "JOIN docs d ON d.org_id = :org AND d.id = t.id"),
		sql("SELECT 1 FROM docs a WHERE a.org_id = :org AND a.id IN (SELECT b.id FROM docs b WHERE b.org_id = a.org_id", "@opt X", "AND b.x = 1)"),
		sql("SELECT 1 FROM t WHERE (t.a, lower(t.b)::text) IN (SELECT u.a, u.b FROM u WHERE", "@opt X", "u.x = 1)"),
		sql("WITH w AS (SELECT * FROM docs d WHERE d.org_id = :org", "@opt X", "AND d.x IS NOT DISTINCT FROM :x), z AS (SELECT 1) SELECT * FROM w, z WHERE EXISTS (SELECT 1 FROM z) ORDER BY", "@sort A", "w.a, w.id"),
		sql("WITH w AS (SELECT * FROM t WHERE", "@opt X", "t.x = 1) SELECT * FROM w EXCEPT SELECT 1"),
		// Outer joins: what is always found, and conditions of an AND.
		sql("SELECT 1 FROM t LEFT JOIN u ON u.x = 1", "@opt X", "AND u.y = 1 WHERE u.x IS NULL"),
		sql("SELECT 1 FROM t LEFT JOIN u ON TRUE JOIN v ON (", "@opt X", "v.x = 1", "@opt Y", "OR v.y = 1)"),
		sql("SELECT 1 FROM (SELECT * FROM t WHERE", "@opt X", "t.x = 1", "@opt Y", "OR t.y = 1) s LEFT JOIN u ON TRUE"),
		sql("SELECT 1 FROM t LEFT JOIN u ON TRUE WHERE", "@opt X", "t.x = 1", "@opt Y", "OR t.y = 1"),
		sql("WITH w AS (SELECT * FROM u WHERE", "@opt X", "u.x = 1) SELECT 1 FROM t LEFT JOIN w ON TRUE"),
		sql("WITH w AS (SELECT * FROM u WHERE", "@opt X", "u.x = 1", "@opt Y", "OR u.y = 1) SELECT 1 FROM w LEFT JOIN t ON TRUE JOIN w z ON TRUE"),
		"SELECT ':no', $$ :no -- @opt $$, E'it\\'s :no', \"a:b\", 'a''b', \"c\"\"d\" FROM t -- plain comment\nWHERE t.a = :a::int",
		"SELECT 1 /* a /* nested */ b */ FROM t",
		"SELECT t.a[1:2], .5, 1.5e-3, t.b->>'x', 'a' || 'b' FROM t",
		"SELECT 1 FROM generate_series(1, 2) WITH ORDINALITY AS g(a, b) JOIN LATERAL (SELECT 1) l ON true",
		"SELECT t.table, t.merge FROM t",
		"SELECT count(*) AS from FROM docs WHERE docs.org_id = :org",
		"(SELECT 1) UNION ALL (SELECT 2) ORDER BY 1;",
		"INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO NOTHING",
		"INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org ON CONFLICT (k) DO UPDATE SET x = 2 WHERE docs.org_id = :org",
		"INSERT OR REPLACE INTO t (id) VALUES (:id)",
		"(SELECT 1 FROM t) FOR UPDATE",
		"SELECT 1 FROM t WHERE t.a IS DISTINCT FROM t.docs",
		"INSERT INTO t (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE t.a IS DISTINCT FROM excluded.docs",
		"INSERT INTO t AS z (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE excluded.a IS DISTINCT FROM z.docs",
		"SELECT 1 FROM t JOIN u ON conflict JOIN v ON true",
		"SELECT 1 FROM docs d JOIN u ON conflict WHERE d.org_id = :org",
		"SELECT sum(t.a) OVER w FROM t WINDOW w AS (ORDER BY t.b)",
		"INSERT INTO t (id) VALUES (:id) ON CONFLICT DO NOTHING",
		"INSERT INTO t (id) VALUES (:id) ON CONFLICT ON CONSTRAINT k DO UPDATE SET x = 1",
		"SELECT 1 FROM ONLY (public.docs) AS d WHERE d.org_id = :org",
		"SELECT 1 FROM ONLY (docs) WHERE docs.org_id = :org",
		"SELECT replace(t.a, 'a', 'b') FROM t",
		"SELECT 1 FROM docs * d WHERE d.org_id = :org",
		"SELECT E'a'\n'b\\'c' FROM t",
		"SELECT 'a'\n'b\\' FROM t",
		"SELECT E'a' 'b\\' FROM t",
		"SELECT u&t.a FROM t",
		"SELECT f&\"a\" FROM t",
		"SELECT e=\n'b\\' FROM t",
		"INSERT OR IGNORE INTO docs (id) VALUES (:id)",
		"UPDATE OR IGNORE docs SET x = 1 WHERE org_id = :org",
		"SELECT d.as as from FROM docs d WHERE d.org_id = :org",
		"SELECT 1 FROM t AS x(a, b)",
		"SELECT position((a) in b), position(a in b) FROM t",
		"SELECT 1 FROM a JOIN b CROSS JOIN c",
		"SELECT 1 FROM a CROSS JOIN b ON a.x = b.x",
		sql("SELECT 1 FROM a", "@opt A", "JOIN b ON right(b.x, 2) = a.x"),
		"INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = excluded.org_id",
		"INSERT INTO docs AS d (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1 WHERE d.x = 1 AND :org = d.org_id",
		"INSERT INTO docs (id) SELECT d.id FROM docs d WHERE d.org_id = :org ON CONFLICT (id) DO UPDATE SET x = 1 WHERE docs.org_id = :org",
		"INSERT INTO t (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET x = 1",
		"UPDATE docs SET x = 1 FROM t WHERE t.id = docs.id AND docs.org_id = :org",
		"DELETE FROM t USING u WHERE t.id = u.id AND u.a = :a",
		"DELETE FROM t WHERE t.a BETWEEN :a AND :b AND CASE WHEN t.x AND t.y OR t.z THEN true END",
		"SELECT 1\r\nFROM t\r\n",
		"SELECT 1 -- c\r\nFROM t",
		"SELECT 1 FROM docs d WHERE d.org_id = :org FOR UPDATE OF d",
		"SELECT 1 FROM t WHERE t.a IS NOT DISTINCT FROM t.b AND t.a IS DISTINCT FROM t.b",
		"SELECT DISTINCT t.a FROM t",
		"SELECT 1 FROM t JOIN u USING (id) NATURAL JOIN v CROSS JOIN w",
		"DELETE FROM t USING u JOIN docs d USING (id) WHERE t.a = :a AND d.org_id = :org",
		"SELECT 1 FROM t WHERE \"or\" = 1 AND t.or = 2",
		"SELECT 1 FROM docs d WHERE t.b BETWEEN 1 AND 2 AND d.org_id = :org",
		"SELECT 1 FROM docs d WHERE CASE WHEN d.x BETWEEN 1 AND 2 OR d.y THEN true END AND d.org_id = :org",
		sql("SELECT 1 FROM t WHERE ((SELECT 1) = 1", "@opt A", "OR t.b = 1)"),
		sql("SELECT 1 FROM t WHERE t.id IN ((SELECT u.id FROM u WHERE", "@opt A", "u.x = 1) UNION (SELECT 1))"),
		sql("SELECT 1 FROM t WHERE EXISTS ((SELECT u.id FROM u WHERE", "@opt A", "u.x = 1))"),
		sql("SELECT 1 FROM t", "@opt A", "JOIN u USING (id)", "@opt B", "NATURAL JOIN v", "@opt C", "CROSS JOIN w", "@opt D", "INNER JOIN x ON f(x.a, x.b)"),
		sql("SELECT DISTINCT t.a FROM t ORDER BY", "@sort A", "t.a"),
		sql("SELECT t.a FROM t WHERE f(t.a) ORDER BY", "@sort A", "f(t.a)"),
		sql("SELECT (SELECT DISTINCT ON (u.a) 1 FROM u) FROM t ORDER BY", "@sort A", "t.a"),
		"SELECT 1 FROM t WHERE NOT EXISTS (SELECT 1 FROM u) EXCEPT SELECT 1 FROM v",
	} {
		q, err := parse(s)
		if err != nil {
			t.Errorf("%s\n%v", s, err)
			continue
		}
		all := make([]bool, len(q.Frags))
		for i := range all {
			all[i] = true
		}
		if _, _, err := rt.Render(q.Template("$"), all, nil); err != nil {
			t.Errorf("%s\n%v", s, err)
		}
	}
}

// render lists the SQL for a selection given as "A B | S- T+".
func render(t *testing.T, q *Query, sel string) string {
	t.Helper()
	names, sorts, _ := strings.Cut(sel, "|")
	id := func(name string) int {
		for i, f := range q.Frags {
			if i > 0 && f.Name == name {
				return i
			}
		}
		t.Fatalf("no fragment %s", name)
		return 0
	}
	on := make([]bool, len(q.Frags))
	for _, n := range strings.Fields(names) {
		on[id(n)] = true
	}
	var picks []rt.Pick
	for _, n := range strings.Fields(sorts) {
		picks = append(picks, rt.Pick{Frag: id(n[:len(n)-1]), Desc: strings.HasSuffix(n, "-")})
	}
	text, args, err := rt.Render(q.Template("$"), on, picks)
	if err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprint(strings.Join(strings.Fields(text), " "), " ", args)
}

func TestRender(t *testing.T) {
	cases := []struct {
		sql  string
		want map[string]string
	}{
		{sql(docs, "@opt A", "AND d.a = :a", "AND", "@opt B", "d.b = :b"), map[string]string{
			"":    "SELECT 1 FROM docs d WHERE d.org_id = $1 [0]",
			"A":   "SELECT 1 FROM docs d WHERE d.org_id = $1 AND d.a = $2 [0 1]",
			"B":   "SELECT 1 FROM docs d WHERE d.org_id = $1 AND d.b = $2 [0 2]",
			"A B": "SELECT 1 FROM docs d WHERE d.org_id = $1 AND d.a = $2 AND d.b = $3 [0 1 2]",
		}},
		{sql("select 1 from t where", "@opt A", "t.a = 1", "having", "@opt B", "t.b = 1", "@opt C", "or t.c = 1"), map[string]string{
			"":  "select 1 from t WHERE TRUE HAVING FALSE []",
			"A": "select 1 from t WHERE t.a = 1 HAVING FALSE []",
			"C": "select 1 from t WHERE TRUE HAVING t.c = 1 []",
		}},
		{sql("SELECT 1 FROM t", "@opt J", "LEFT JOIN u ON u.id = t.id", "@opt K", "AND u.k = 1", "WHERE t.x = 1", "@opt J", "AND u.y = 1 ORDER BY t.a", "@opt O", ", u.z DESC,", "@sort S", "t.s NULLS LAST,", "@sort T", "t.t desc, t.id LIMIT 1"), map[string]string{
			"":              "SELECT 1 FROM t WHERE t.x = 1 ORDER BY t.a, t.id LIMIT 1 []",
			"J":             "SELECT 1 FROM t LEFT JOIN u ON u.id = t.id WHERE t.x = 1 AND u.y = 1 ORDER BY t.a, t.id LIMIT 1 []",
			"J K O | T+ S-": "SELECT 1 FROM t LEFT JOIN u ON u.id = t.id AND u.k = 1 WHERE t.x = 1 AND u.y = 1 ORDER BY t.a, u.z DESC, t.t desc, t.s DESC NULLS LAST, t.id LIMIT 1 []",
			"K":             "error: Q: K needs J",
			"O":             "error: Q: O needs J",
			"| S+":          "SELECT 1 FROM t WHERE t.x = 1 ORDER BY t.a, t.s ASC NULLS LAST, t.id LIMIT 1 []",
		}},
		{sql("UPDATE t SET", "@opt A", "a = :a,", "@opt B", "b = coalesce(:b, :a) WHERE t.id = :id"), map[string]string{
			"":    "error: Q: select at least one value to set",
			"B":   "UPDATE t SET b = coalesce($1, $2) WHERE t.id = $3 [1 0 2]",
			"A B": "UPDATE t SET a = $1, b = coalesce($2, $1) WHERE t.id = $3 [0 1 2]",
		}},
		{sql("SELECT 1 FROM t WHERE t.x", "@opt A", "AND t.a BETWEEN 1 AND 2", "@opt B", "AND CASE WHEN t.b BETWEEN 1 AND 2 AND t.c THEN t.d END", "@opt C", "AND t.e BETWEEN 3 AND 4 AND t.f"), map[string]string{
			"":  "SELECT 1 FROM t WHERE t.x AND t.f []",
			"A": "SELECT 1 FROM t WHERE t.x AND t.a BETWEEN 1 AND 2 AND t.f []",
			"B": "SELECT 1 FROM t WHERE t.x AND CASE WHEN t.b BETWEEN 1 AND 2 AND t.c THEN t.d END AND t.f []",
			"C": "SELECT 1 FROM t WHERE t.x AND t.e BETWEEN 3 AND 4 AND t.f []",
		}},
		{sql("SELECT sum(t.a) OVER w FROM t WHERE t.x", "@opt A", "AND t.a = 1 WINDOW w AS (ORDER BY t.b)"), map[string]string{
			"": "SELECT sum(t.a) OVER w FROM t WHERE t.x WINDOW w AS (ORDER BY t.b) []",
		}},
		{sql("SELECT 1 FROM t WHERE \"or\" = 1 AND t.or = 2", "@opt A", "AND t.a"), map[string]string{
			"": "SELECT 1 FROM t WHERE \"or\" = 1 AND t.or = 2 []",
		}},
		{sql("INSERT INTO t SELECT (SELECT 1 FROM u WHERE", "@opt A", "u.a) FROM t"), map[string]string{
			"": "INSERT INTO t SELECT (SELECT 1 FROM u WHERE TRUE) FROM t []",
		}},
		{sql("UPDATE t SET at = now(),", "@opt A", "a = :a WHERE t.id = :id"), map[string]string{
			"": "UPDATE t SET at = now() WHERE t.id = $1 [1]",
		}},
		{sql("SELECT 1 FROM t WHERE (t.p = 1 OR", "@opt A", "EXISTS (SELECT 1 FROM u WHERE u.b = :b", "@opt O", "ORDER BY u.a)) ORDER BY", "@opt P", "t.b"), nil},
		{sql("SELECT 1 FROM t WHERE t.a = 1 AND (", "@opt A", "EXISTS (SELECT 1 FROM u WHERE (u.b = 1", "@opt B", "OR u.c = 1))", "@opt C", "OR t.b = 1) ORDER BY", "@opt P", "t.b"), map[string]string{
			"":        "SELECT 1 FROM t WHERE t.a = 1 AND (FALSE ) []",
			"A":       "SELECT 1 FROM t WHERE t.a = 1 AND (EXISTS (SELECT 1 FROM u WHERE (u.b = 1)) ) []",
			"A B C P": "SELECT 1 FROM t WHERE t.a = 1 AND (EXISTS (SELECT 1 FROM u WHERE (u.b = 1 OR u.c = 1)) OR t.b = 1) ORDER BY t.b []",
			"B":       "error: Q: B needs A",
		}},
	}
	for _, c := range cases {
		q, err := parse(c.sql)
		if c.want == nil {
			if err == nil {
				t.Errorf("accepted: %s", c.sql)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s\n%v", c.sql, err)
			continue
		}
		for sel, want := range c.want {
			if got := render(t, q, sel); strings.ReplaceAll(got, " )", ")") != strings.ReplaceAll(want, " )", ")") {
				t.Errorf("%s\nselect %q\ngot  %s\nwant %s", c.sql, sel, got, want)
			}
		}
	}
}

func TestFragments(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id", "@opt G", "JOIN g ON g.id = f.id AND g.k = :k WHERE", "@opt X", "g.a = f.a AND t.b = :k ORDER BY", "@sort S", "g.s"),
			"Q[0] F G<F X<G S<G sort "},
		// a name takes the innermost of the parents its fragments need
		{sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id", "@opt G", "JOIN g ON g.id = f.id WHERE", "@opt X", "f.a = :a", "@opt X", "AND g.b = :b"),
			"Q F G<F X<G[0 1] "},
		{sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id", "@opt G", "JOIN g ON g.id = f.id WHERE", "@opt X", "g.a = :a", "@opt X", "AND f.b = :a"),
			"Q F G<F X<G[0] "},
		// a value used by two names belongs to what they share
		{sql("SELECT 1 FROM t", "@opt F", "JOIN f ON f.id = t.id WHERE", "@opt X", "f.a = :a", "@opt Y", "AND f.b = :a", "@opt Z", "AND t.b = :b"),
			"Q F[0] X<F Y<F Z[1] "},
		{sql("SELECT 1 FROM t WHERE", "@opt X", "t.a = :a", "@opt Y", "AND t.b = :a"), "Q[0] X Y "},
		{sql("SELECT 1 FROM t ORDER BY", "@sort S", "t.a = :a,", "@sort D", "t.b DESC,", "@sort E", "t.c ASC NULLS FIRST"),
			"Q[0] S sort D sort fixed E sort fixed "},
		// a parent can be written after what needs it
		{sql("SELECT (SELECT 1 FROM u WHERE", "@opt C", "EXISTS (SELECT 1 FROM v WHERE v.a = g.a", "@opt X", "AND v.b = g.b)) FROM t", "@opt G", "JOIN g ON g.id = t.id"),
			"Q C<G X<C G "},
		{sql("UPDATE t SET", "@opt A", "a = (SELECT 1 FROM u WHERE", "@opt B", "u.b) WHERE t.id = :id"), "Q[0] A B<A "},
		{sql("SELECT 1 FROM t ORDER BY", "@opt A", "(SELECT 1 FROM u WHERE", "@opt B", "u.b)"), "Q A B<A "},
		// an alias after AS, or a column of that name, is not a use
		{sql("SELECT t.f, 1 AS f FROM t", "@opt F", "JOIN x AS f ON f.id = t.id"), "Q F "},
	} {
		q, err := parse(c.sql)
		if err != nil {
			t.Errorf("%s\n%v", c.sql, err)
			continue
		}
		got := ""
		for i, f := range q.Frags {
			got += f.Name
			if f.Parent != 0 {
				got += "<" + q.Frags[f.Parent].Name
			}
			if len(f.Params) > 0 {
				got += fmt.Sprint(f.Params)
			}
			if f.Sort {
				got += " sort"
			}
			if f.Fixed {
				got += " fixed"
			}
			if got += " "; i > 0 && f.Line == 0 {
				t.Errorf("%s has no line", f.Name)
			}
		}
		if got != c.want {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, got, c.want)
		}
	}
}

func TestParse(t *testing.T) {
	qs, err := Parse("q.sql", "-- a file\n\n-- name: One :one\nSELECT :a, :b, :a;\n\n-- name: Two :exec\nDELETE FROM t WHERE t.id = :id\n", pg)
	if err != nil || len(qs) != 2 {
		t.Fatal(qs, err)
	}
	if q := qs[0]; q.Name != "One" || q.Kind != "one" || q.Line != 3 || fmt.Sprint(q.Params) != "[a b]" || q.Written("$") != "SELECT $1, $2, $1" {
		t.Errorf("%+v %q", q, q.Written("$"))
	}
	if q := qs[1]; q.Name != "Two" || q.Kind != "exec" || q.Line != 6 || q.Written("?") != "DELETE FROM t WHERE t.id = ?1" {
		t.Errorf("%+v %q", q, q.Written("?"))
	}
}

func TestRequire(t *testing.T) {
	for _, c := range []struct{ table, want string }{
		{"Docs", "docs.org_id = :param"},
		{"public.docs", "without the schema"},
	} {
		_, err := Parse("q.sql", "-- name: Q :many\nSELECT 1 FROM docs", Options{Lex: pg.Lex, Require: map[string]string{c.table: "org_id"}})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", c.table, c.want, err)
		}
	}
}

func TestRequireTwice(t *testing.T) {
	for column, want := range map[string]string{"org_id": "docs.org_id = :param", "tenant_id": "listed twice"} {
		_, err := Parse("q.sql", "-- name: Q :many\nSELECT 1 FROM docs", Options{Lex: pg.Lex, Require: map[string]string{"docs": "org_id", "Docs": column}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", column, want, err)
		}
	}
}

func TestExplicit(t *testing.T) {
	q, err := parse(sql("SELECT 1 -- note", "FROM t", "@opt J", "JOIN u ON u.id = t.id WHERE t.a = 1", "@opt A", "AND (t.b = :b", "@opt B", "OR t.c) ORDER BY", "@sort S", "t.s NULLS LAST, t.id"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(strings.Fields(q.Explicit("$")), " "), "SELECT 1 FROM t JOIN u ON u.id = t.id WHERE (t.a = 1) AND ( ((t.b = $1) OR (t.c))) ORDER BY t.s NULLS LAST, t.id"; strings.ReplaceAll(got, "( (", "((") != strings.ReplaceAll(want, "( (", "((") {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got, want := strings.Join(strings.Fields(q.Written("$")), " "), "SELECT 1 FROM t JOIN u ON u.id = t.id WHERE t.a = 1 AND (t.b = $1 OR t.c) ORDER BY t.s NULLS LAST, t.id"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestGrouped(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT 1 FROM t JOIN u ON WHERE a":                                                 "SELECT 1 FROM t JOIN u ON)) ((WHERE ((a))", // the same
		"SELECT 1 FROM t WHERE union":                                                       "SELECT 1 FROM t WHERE)) ((union",           // no database accepts that
		"SELECT 1 FROM t":                                                                   "SELECT 1 FROM t",
		"SELECT 1 FROM t JOIN u ON t.a = by LIMIT 1":                                        "SELECT 1 FROM t JOIN u ON ((t.a = by)) LIMIT 1",
		"SELECT 1 FROM t JOIN u ON t.a = set LIMIT 1":                                       "SELECT 1 FROM t JOIN u ON ((t.a = set)) LIMIT 1",
		"SELECT 1 FROM t JOIN u ON t.a = escape FOR UPDATE":                                 "SELECT 1 FROM t JOIN u ON ((t.a = escape)) FOR UPDATE",
		"SELECT 1 FROM t WHERE t.a = between LIMIT 1":                                       "SELECT 1 FROM t WHERE ((t.a = between)) LIMIT 1",
		"SELECT 1 FROM t WHERE a LIKE b ESCAPE offset LIMIT 1":                              "SELECT 1 FROM t WHERE ((a LIKE b ESCAPE offset)) LIMIT 1",
		"SELECT 1 FROM t JOIN u USING (id) CROSS JOIN v NATURAL JOIN w WHERE t.b":           "SELECT 1 FROM t JOIN u USING (id) CROSS JOIN v NATURAL JOIN w WHERE ((t.b))",
		"SELECT 1 FROM t JOIN u ON u.id = t.id AND u.b WHERE t.a = :a OR t.b ORDER BY t.id": "SELECT 1 FROM t JOIN u ON ((u.id = t.id) AND (u.b)) WHERE ((t.a = $1) OR (t.b)) ORDER BY t.id",
		"SELECT a FROM t WHERE a IN (SELECT b FROM u WHERE c) GROUP BY a HAVING a = 1":      "SELECT a FROM t WHERE ((a IN (SELECT b FROM u WHERE ((c))))) GROUP BY a HAVING ((a = 1))",
		"INSERT INTO t (a) VALUES (1) ON CONFLICT (a) WHERE a > 0 DO NOTHING":               "INSERT INTO t (a) VALUES (1) ON CONFLICT (a) WHERE a > 0 DO NOTHING",
		"INSERT INTO t (a) VALUES (1) ON CONFLICT (a) DO UPDATE SET b = 1 WHERE t.a = 1":    "INSERT INTO t (a) VALUES (1) ON CONFLICT (a) DO UPDATE SET b = 1 WHERE ((t.a = 1))",
		"INSERT INTO t (a) VALUES (1) ON CONFLICT (a) WHERE a > 0 DO UPDATE SET b = 1":      "INSERT INTO t (a) VALUES (1) ON CONFLICT (a) WHERE a > 0 DO UPDATE SET b = 1",
		"INSERT INTO t (a) VALUES (1) ON CONFLICT (a) DO UPDATE SET b = 1":                  "INSERT INTO t (a) VALUES (1) ON CONFLICT (a) DO UPDATE SET b = 1",
	} {
		if got := strings.Join(strings.Fields(must(t, in).Grouped("$")), " "); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func TestDialects(t *testing.T) {
	lite := Options{Lex: LexOptions{Backticks: true, Brackets: true, QuestionParams: true}}
	fold := Options{Lex: LexOptions{Backticks: true, Brackets: true, FoldQuoted: true}, Require: pg.Require}
	src := "-- name: Q :many\n"
	for _, c := range []struct {
		o         Options
		sql, want string // want "" means accepted
	}{
		{lite, "SELECT `a:b`, [c:d], \"e\" FROM t WHERE t.a = :a", ""},
		{lite, "SELECT ?1", "write values as :name"},
		{lite, "SELECT @a", "write values as :name"},
		{lite, "SELECT #a", "write values as :name"},
		{lite, "SELECT 1 =?", "write values as :name"},
		{lite, "SELECT $a", "write values as :name"},
		{lite, "SELECT $$a$$", "write values as :name"},
		{lite, "SELECT [a", "unterminated identifier"},
		{lite, "SELECT /* /* */ 1", ""},
		{lite, `SELECT E'a\'`, ""},
		{lite, `SELECT u&"a" FROM t`, ""},
		{fold, "SELECT 1 FROM \"Docs\" d", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM [Docs] d WHERE d.`ORG_ID` = :org", ""},
		{fold, "SELECT 1 FROM \"DOCS\" WHERE [Docs].org_id = :org", ""},
		// SQLite allows some keywords as names, and BETWEEN without parentheses as a limit.
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND offset = 1 OR d.x", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND 1 + for OR d.x", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND (d.x, 1) = (1, 1) AND NOT fetch OR d.x", "docs needs the condition d.org_id"},
		{fold, "SELECT offset, for FROM docs d WHERE offset = 1 AND d.org_id = :org LIMIT 1 OFFSET 2", ""},
		{fold, "SELECT 1 FROM docs d WHERE end = 1 AND CASE WHEN d.x AND d.org_id = :org AND d.x THEN 0 ELSE 1 END", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE CASE WHEN end AND d.org_id = :org AND d.x THEN 0 ELSE 1 END", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE CASE WHEN d.x LIKE end AND d.org_id = :org AND d.x THEN 0 ELSE 1 END", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND CASE WHEN d.x THEN like END OR d.x", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE CASE WHEN d.x THEN end END = 1 AND d.org_id = :org", ""},
		{fold, "SELECT 1 FROM docs d WHERE d.x IS DISTINCT FROM offset AND d.org_id = :org", ""},
		{fold, "SELECT 1 FROM docs d WHERE d.x NOT LIKE offset AND d.org_id = :org", ""},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND d.x IS NOT DISTINCT FROM offset OR d.x", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND d.x NOT LIKE offset OR d.x", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND NOT match LIMIT 1", ""},
		{fold, "SELECT 1 FROM t JOIN u ON offset, docs d WHERE t.x = :org", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM t JOIN u ON offset JOIN docs d ON d.x = t.x", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM t JOIN docs d ON d.x = offset AND d.org_id = :org", ""},
		{fold, "SELECT 1 FROM t, offset JOIN docs d ON d.org_id = :org LIMIT 1", ""},
		{fold, "SELECT 1 FROM t JOIN docs d ON d.org_id = :org AND d.x = by LIMIT 1", ""},
		{fold, "SELECT 1 FROM docs d WHERE d.x BETWEEN d.y BETWEEN 0 AND 1 AND d.org_id = :org", "docs needs the condition d.org_id"},
		{fold, "SELECT 1 FROM docs d WHERE d.x BETWEEN d.y BETWEEN 0 AND 1 AND 1 AND d.org_id = :org", ""},
		{fold, "SELECT 1 FROM docs d WHERE d.org_id = :org AND d.x = 1 \uFEFFOR 1", "unexpected byte order mark"},
		{pg, "SELECT `a`", "unexpected character"},
		{pg, "SELECT t.j ? 'a', t.j @> t.k, t.a # 1 FROM t", ""},
		{pg, `SELECT 'a\'`, ""},
		{pg, `SELECT e 'a\'`, ""},
		{pg, "SELECT 1 +-- @opt A", "own line"},
		{pg, "SELECT 1 +/* c */ 2", ""},
	} {
		_, err := Parse("q.sql", src+c.sql, c.o)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: want %q, got %v", c.sql, c.want, err)
		}
	}
}

// TestBeforeHeader has every kind of token where no query has started.
func TestBeforeHeader(t *testing.T) {
	for _, s := range []string{"SELECT", "'a'", `"a"`, "`a`", "[a]", "$$a$$", "1", ":a", "::", "(", "+"} {
		_, err := Parse("q.sql", s+"\n-- name: Q :many\nSELECT 1", Options{Lex: LexOptions{DollarQuotes: s[0] == '$', Backticks: true, Brackets: true}})
		if err == nil || !strings.Contains(err.Error(), "SQL before the first") {
			t.Errorf("%s: %v", s, err)
		}
	}
}

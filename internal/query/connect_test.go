package query

import (
	"strings"
	"testing"
)

var tables = map[string][]string{
	"docs":     {"id", "org_id", "owner_id", "folder_id", "title", "day"},
	"shares":   {"doc_id", "user_id", "level"},
	"users":    {"id", "name"},
	"comments": {"id", "org_id", "doc_id", "body"},
	"links":    {"doc_id", "folder_id"},
	"z":        {"zz"},
}

// TestConnected has the queries that tell apart what the rules must see. The names
// that a query must not be able to do without are in internal/property/connect.go,
// where databases judge.
func TestConnected(t *testing.T) {
	const ( // parts of the errors
		loose  = "nothing connects "
		exists = "nothing connects this subquery"
	)
	const d = "SELECT d.id FROM docs d WHERE "
	const shared = "s.doc_id = d.id"
	const opt = "\n-- @opt A\n"
	const opt2 = "\n-- @opt B\n"
	for _, c := range []struct{ sql, want string }{
		// Names of a table outside.
		{d + "d.id IN (SELECT id FROM shares)", "q.sql:2: Q: id can be a column of d, which is outside this subquery; write d.id"},
		{d + "d.id IN (SELECT doc_id FROM shares)", ""},
		{d + "d.id IN (SELECT d.id FROM shares)", ""},
		{d + "d.id IN (SELECT \"id\" FROM shares)", "\"id\" can be a column of d"},
		{d + "d.id IN (SELECT ID FROM shares)", "ID can be a column of d"},
		{"SELECT id FROM docs WHERE EXISTS (SELECT 1 FROM shares WHERE doc_id = docs.id)", ""},
		{"SELECT id FROM docs WHERE EXISTS (SELECT 1 FROM shares WHERE doc_id = id)", "id can be a column of docs"},
		{d + "d.id IN (SELECT DISTINCT id FROM shares)", "id can be"},
		{d + "d.id IN (SELECT ALL id FROM shares)", "id can be"},
		{d + "d.id IN (SELECT DISTINCT ON (user_id) id FROM shares)", "id can be"},
		{d + "d.id IN (SELECT count(id) FROM shares)", "id can be"},
		{d + "d.id IN (SELECT (user_id) id FROM shares)", ""},
		{d + "d.id IN (SELECT user_id id FROM shares)", ""},
		{d + "d.id IN (SELECT user_id AS id FROM shares)", ""},
		{d + "d.id IN (SELECT id::text::int FROM shares)", "id can be"},
		{d + "d.id IN (SELECT level::title FROM shares)", ""},
		{d + "d.id IN (SELECT extract(day FROM level) FROM shares)", ""},
		{d + "d.id IN (SELECT extract(year FROM day) FROM shares)", "day can be"},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level = date '2026-01-01')", ""},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level = day '2026-01-01')", ""},
		{d + "d.id IN (SELECT f(day => 1) FROM shares)", ""},
		{d + "d.id IN (SELECT f(day := 1) FROM shares)", ""},
		{d + "d.id IN (SELECT day(1) FROM shares)", ""},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level ILIKE title)", "title can be"},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level[id] = 1)", "id can be"},
		{d + "d.id IN (SELECT (SELECT id) FROM shares)", "id can be"},
		{d + "d.id IN (SELECT (SELECT doc_id) FROM shares)", ""},
		{d + "d.id = (SELECT id)", ""},
		{d + "d.id IN (VALUES (id))", ""},
		{d + "d.id IN (SELECT doc_id FROM id)", ""},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE current_date > level AND rowid = 1 AND nobody = 1)", ""},
		{"SELECT 1 FROM unnest(:ids) i WHERE i IN (SELECT doc_id FROM shares WHERE current_date > level AND rowid = 1)", ""},
		{"SELECT 1 FROM unnest(:ids) i WHERE i IN (SELECT i FROM shares)", "i can be a column of i"},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT a FROM shares)", "a can be a column of i"},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT a FROM g(1) s)", ""}, // cannot tell, and i has no known a
		{"SELECT 1 FROM docs, users u WHERE docs.owner_id = u.id AND u.id IN (SELECT title FROM shares)", "title can be a column of docs"},
		{"SELECT 1 FROM users u WHERE EXISTS (SELECT 1 FROM docs d WHERE d.owner_id = u.id AND d.id IN (SELECT name FROM shares))", "name can be a column of u"},
		{"SELECT 1 FROM users u WHERE EXISTS (SELECT 1 FROM docs d WHERE d.owner_id = u.id AND d.id IN (SELECT title FROM shares))", "title can be a column of d"},
		// ORDER BY and GROUP BY know the names of the select list.
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY id LIMIT 1)", ""},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY user_id, id LIMIT 1)", ""},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY id DESC LIMIT 1)", ""},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY id ASC LIMIT 1)", ""},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY id NULLS LAST LIMIT 1)", ""},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY id + 1 LIMIT 1)", "id can be"},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY -id LIMIT 1)", "id can be"},
		{d + "d.id = (SELECT level FROM shares ORDER BY id LIMIT 1)", "id can be"},
		{d + "d.id IN (SELECT level AS id FROM shares GROUP BY id)", ""},
		{d + "d.id IN (SELECT level AS id FROM shares WHERE id = 1)", "id can be"},
		{d + "d.id IN (SELECT level AS id FROM shares UNION SELECT user_id FROM shares ORDER BY id)", ""},
		// The names of subqueries and common table expressions.
		{"WITH w AS (SELECT s.doc_id FROM shares s) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{"WITH w AS (SELECT s.doc_id FROM shares s) " + d + "d.id IN (SELECT doc_id FROM w)", ""},
		{"WITH w AS (SELECT s.doc_id AS id FROM shares s) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (SELECT s.doc_id id FROM shares s) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (SELECT s.level + s.id FROM shares s) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{"WITH w AS (SELECT s.level + id FROM users s) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{"WITH w AS (SELECT * FROM users) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (SELECT u.* FROM shares s JOIN users u ON u.id = s.user_id) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (SELECT s.* FROM shares s JOIN users u ON u.id = s.user_id) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{"WITH w AS (SELECT DISTINCT ON (s.level) s.doc_id AS id FROM shares s) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (SELECT DISTINCT id FROM users) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w (id) AS (SELECT s.doc_id FROM shares s) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w (a) AS (SELECT u.id FROM users u) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{"WITH w (a) AS (SELECT u.name, u.id FROM users u) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (UPDATE users SET name = :n WHERE id = :id RETURNING id) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (INSERT INTO users (name) VALUES (:n) RETURNING *) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (INSERT INTO shares (level) VALUES (:n) RETURNING *) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{"WITH w AS (VALUES (1)) " + d + "d.id IN (SELECT column1 FROM w)", ""},
		{"WITH w AS (SELECT s.doc_id FROM shares s) " + d + "d.id IN (WITH w AS (SELECT u.id FROM users u) SELECT id FROM w)", ""},
		{"WITH w AS (SELECT u.id FROM users u) " + d + "d.id IN (WITH w AS (SELECT s.doc_id FROM shares s) SELECT id FROM w)", "id can be"},
		{"WITH RECURSIVE w AS (SELECT u.id FROM users u UNION SELECT w.id + 1 FROM w) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH RECURSIVE w AS (SELECT * FROM w) " + d + "d.id IN (SELECT id FROM w)", "id can be"},
		{d + "d.id IN (SELECT id FROM (SELECT user_id AS id FROM shares) s)", ""},
		{d + "d.id IN (SELECT id FROM (SELECT user_id FROM shares) s)", "id can be"},
		{d + "d.id IN (SELECT id FROM shares s (id))", ""},
		{d + "d.id IN (SELECT id FROM users s (x))", "id can be"},
		{d + "d.id IN (SELECT id FROM users s (x, id))", ""},
		{d + "d.id IN (SELECT id FROM users s (x, y))", "id can be"},
		{d + "d.id IN (SELECT day FROM generate_series(1, 2) g (day))", ""},
		{d + "d.id IN (SELECT day FROM generate_series(1, 2) day)", ""},
		{d + "d.id IN (SELECT day FROM generate_series(1, 2) g)", "day can be"},
		// What a subquery cannot read.
		{"SELECT 1 FROM docs d JOIN (SELECT doc_id, id FROM shares) s ON " + shared, ""},
		{"SELECT 1 FROM docs d JOIN LATERAL (SELECT doc_id, id FROM shares) s ON " + shared, "id can be"},
		{"SELECT 1 FROM docs d WHERE EXISTS (SELECT 1 FROM (SELECT id FROM shares) s WHERE s.id = d.id)", "id can be a column of d"},
		{"SELECT 1 FROM docs d WHERE d.id IN (WITH w AS (SELECT id FROM shares) SELECT w.id FROM w)", "id can be a column of d"},
		{"INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET title = (SELECT title FROM shares)", "title can be a column of docs"},
		{"INSERT INTO docs (id) VALUES (:id) RETURNING (SELECT title FROM shares)", "title can be a column of docs"},
		{"INSERT INTO docs (id) SELECT u.id FROM users u WHERE u.id IN (SELECT title FROM shares)", ""},
		{"INSERT INTO docs (id) SELECT u.id FROM users u RETURNING (SELECT name FROM shares)", ""},

		// EXISTS.
		{d + "EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :v)", "q.sql:2: Q: " + exists},
		{d + "NOT EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :v)", exists},
		{d + "EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :v AND " + shared + ")", ""},
		{d + "EXISTS (SELECT 1 FROM shares s WHERE d.id = :v)", exists},
		{d + "EXISTS (SELECT 1 FROM shares s)", exists},
		{d + "EXISTS (SELECT 1 FROM shares s GROUP BY s.level HAVING max(s.doc_id) = d.id)", ""},
		{d + "EXISTS (SELECT 1 FROM unnest(d.tags) t WHERE t = :t)", ""},
		{d + "EXISTS (SELECT 1 FROM unnest(:tags) t WHERE t = d.title)", ""},
		{d + "EXISTS (SELECT 1 FROM unnest(:tags) t WHERE t = :t)", exists},
		{d + "EXISTS (SELECT 1 FROM shares s WHERE " + shared + " UNION SELECT 1 FROM links l WHERE l.folder_id = :f)", exists},
		{d + "EXISTS ((SELECT 1 FROM shares s WHERE " + shared + ") UNION (SELECT 1 FROM links l WHERE l.folder_id = :f))", exists},
		{d + "EXISTS ((SELECT 1 FROM shares s WHERE " + shared + ") UNION (SELECT 1 FROM links l WHERE l.folder_id = d.folder_id))", ""},
		{d + "EXISTS (SELECT 1 FROM shares s, users u WHERE " + shared + " AND u.id = :v)", loose + "u"},
		{d + "EXISTS (SELECT 1 FROM users u, shares s WHERE " + shared + " AND u.id = :v)", loose + "u"},
		{d + "EXISTS (SELECT 1 FROM users u, shares s WHERE s.user_id = u.id)", exists},
		{d + "EXISTS (SELECT 1 FROM users u, shares s WHERE " + shared + " AND u.id = d.owner_id)", ""},
		{d + "EXISTS (SELECT 1 FROM users u WHERE EXISTS (SELECT 1 FROM shares s WHERE " + shared + " AND s.user_id = u.id))", ""},
		{d + "EXISTS (SELECT 1 FROM users u WHERE EXISTS (SELECT 1 FROM shares s WHERE s.user_id = u.id))", exists},
		{d + "EXISTS (SELECT 1 FROM (SELECT s.doc_id FROM shares s WHERE " + shared + ") x)", ""},
		{d + "EXISTS (SELECT 1 FROM (SELECT s.doc_id FROM shares s) x)", exists},
		{d + "EXISTS (WITH w AS (SELECT s.doc_id FROM shares s WHERE " + shared + ") SELECT 1 FROM w)", ""},
		{d + "EXISTS (WITH w AS (SELECT s.doc_id FROM shares s WHERE s.level = 1) SELECT 1 FROM w)", exists},
		{"SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = :v)", ""},
		{"SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = :v) FROM docs d", exists},
		{"SELECT 1 FROM docs d JOIN (SELECT EXISTS (SELECT 1 FROM users u) AS x) y ON y.x = d.id", ""},
		{"SELECT 1 FROM docs d WHERE d.id = (SELECT 1 WHERE EXISTS (SELECT 1 FROM users u))", exists},
		{"INSERT INTO docs (id) SELECT CAST(:id AS int) WHERE EXISTS (SELECT 1 FROM users u WHERE u.id = :v)", ""},
		{"INSERT INTO docs AS o (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET title = 'x' WHERE EXISTS (SELECT 1 FROM shares s WHERE s.doc_id = o.id)", ""},
		{"INSERT INTO docs AS o (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET title = 'x' WHERE EXISTS (SELECT 1 FROM shares s WHERE s.doc_id = excluded.id)", ""},
		{"INSERT INTO docs AS o (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET title = 'x' WHERE EXISTS (SELECT 1 FROM shares s)", exists},
		{"INSERT INTO docs AS o (id) SELECT 1 UNION SELECT 2 ON CONFLICT (id) DO UPDATE SET title = 'x' WHERE EXISTS (SELECT 1 FROM shares s WHERE s.doc_id = o.id)", ""},
		{d + ":v IN (SELECT u.id FROM users u WHERE u.name = 'admin')", ""},
		{d + "d.id IN (SELECT s.doc_id FROM shares s, users u WHERE s.user_id = :v)", loose + "u"},
		{d + "d.id = (SELECT count(*) FROM shares s, users u WHERE s.user_id = u.id)", ""},

		// Joins.
		{"SELECT 1 FROM docs d JOIN shares s ON s.user_id = :v", "q.sql:2: Q: " + loose + "s"},
		{"SELECT 1 FROM docs d JOIN shares s ON s.doc_id = s.doc_id", loose + "s"},
		{"SELECT 1 FROM docs d JOIN shares s ON " + shared, ""},
		{"SELECT 1 FROM docs d LEFT JOIN shares s ON s.user_id = :v", loose + "s"},
		{"SELECT 1 FROM docs d,\nshares s", "q.sql:3: Q: " + loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE " + shared, ""},
		{"SELECT 1 FROM docs d, shares s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, shares s WHERE doc_id = level", loose + "s"},
		{"SELECT 1 FROM docs, public.shares WHERE public.shares.doc_id = public.docs.id", ""},
		{"SELECT 1 FROM docs, public.shares WHERE public.shares.doc_id = public.shares.level", loose + "shares"},
		{"SELECT 1 FROM docs d, unknown_view s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, f() s, g() u WHERE u.a = d.id AND doc_id = title", loose + "s"},
		{"SELECT 1 FROM docs d CROSS JOIN shares s", ""},
		{"SELECT 1 FROM docs d CROSS JOIN shares s, users u", loose + "u"},
		{"SELECT 1 FROM docs d, users u CROSS JOIN shares s", loose + "u"},
		{"SELECT 1 FROM docs d, users u CROSS JOIN shares s WHERE s.doc_id = d.id", ""},
		{"SELECT 1 FROM docs d JOIN (users u CROSS JOIN links l) ON u.id = d.owner_id", ""},
		{"SELECT 1 FROM docs d JOIN (users u JOIN links l ON true) ON u.id = d.owner_id", loose + "l"},
		{"SELECT 1 FROM docs d CROSS JOIN (users u JOIN links l ON true)", loose + "l"},
		{"SELECT 1 FROM shares s JOIN links l USING (doc_id)", ""},
		{"SELECT 1 FROM shares s JOIN links l USING (doc_id) JOIN comments c USING (doc_id)", ""},
		{"SELECT 1 FROM shares s CROSS JOIN docs d JOIN links l USING (folder_id)", ""},
		{"SELECT 1 FROM shares s, docs d JOIN links l USING (folder_id)", loose + "d"},
		{"SELECT 1 FROM shares s JOIN users u ON true JOIN links l USING (doc_id)", loose + "u"},
		{"SELECT 1 FROM shares s NATURAL JOIN links l", ""},
		{"SELECT 1 FROM shares s NATURAL JOIN docs d", loose + "d"},
		{"SELECT 1 FROM f() s NATURAL JOIN docs d", loose + "d"},
		{"SELECT 1 FROM docs d JOIN comments c ON c.doc_id = d.id JOIN users u ON u.id = d.owner_id", ""},
		{"SELECT 1 FROM docs d JOIN comments c ON c.doc_id = d.id JOIN users u ON u.id = :v WHERE d.owner_id = :v", loose + "u"},
		{"SELECT 1 FROM docs d JOIN (SELECT count(*) AS n FROM users) t ON true", loose + "t"},
		{"SELECT 1 FROM docs d CROSS JOIN (SELECT count(*) AS n FROM users) t", ""},
		{"SELECT 1 FROM docs d LEFT JOIN LATERAL (SELECT c.body FROM comments c WHERE c.doc_id = d.id LIMIT 1) x ON true", ""},
		{"SELECT 1 FROM docs d LEFT JOIN LATERAL (SELECT c.body FROM comments c WHERE c.id = :c LIMIT 1) x ON true", loose + "x"},
		{"SELECT 1 FROM docs d JOIN LATERAL (SELECT d.id + 1 AS n) x ON true", ""},
		{"SELECT 1 FROM docs d JOIN LATERAL ((SELECT c.body FROM comments c WHERE c.doc_id = d.id) UNION (SELECT 'x')) x ON true", ""},
		{"SELECT 1 FROM docs d, unnest(d.tags) t", ""},
		{"SELECT 1 FROM docs d, unnest(:tags) t", loose + "t"},
		{"SELECT 1 FROM generate_series(1, 5) AS g(day) LEFT JOIN docs d ON d.folder_id = g.day", ""},
		{"SELECT 1 FROM comments a JOIN comments b ON b.id > a.id", ""},
		{"WITH RECURSIVE t AS (SELECT u.id, 1 AS n FROM users u WHERE u.id = :v UNION ALL SELECT u.id, t.n + 1 FROM users u JOIN t ON t.id + 1 = u.id) SELECT t.n FROM t", ""},
		{"WITH RECURSIVE t AS (SELECT u.id FROM users u UNION ALL SELECT u.id FROM users u JOIN t ON true) SELECT t.n FROM t", loose + "t"},
		{"WITH w (id) AS (SELECT u.id FROM users u) SELECT 1 FROM docs d JOIN w ON true", loose + "w"},
		{"SELECT 1 FROM docs d UNION SELECT 1 FROM docs d, shares s", loose + "s"},
		{"SELECT 1 FROM docs d, shares s UNION SELECT 1 FROM docs d", loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE count(s) = d.id", ""},

		// Conditions.
		{"SELECT 1 FROM docs d, shares s WHERE d.owner_id = :v AND s.user_id = :v", loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE (d.owner_id = :v AND s.user_id = :v)", loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE d.owner_id = :v OR s.user_id = :v", loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE d.owner_id = :v OR " + shared, ""},
		{"SELECT 1 FROM docs d, shares s WHERE NOT (d.owner_id = :v OR s.user_id = :v)", loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE NOT (d.owner_id = :v OR " + shared + ")", ""},
		{"SELECT 1 FROM docs d, shares s WHERE d.id IN (SELECT l.doc_id FROM links l WHERE l.folder_id = s.level)", ""},
		{"SELECT 1 FROM docs d, shares s WHERE d.id IN (SELECT l.doc_id FROM links l WHERE l.folder_id = 1) AND s.level = 1", loose + "s"},
		{"SELECT 1 FROM docs d, shares s WHERE d.id IN ((SELECT l.doc_id FROM links l WHERE l.folder_id = s.level))", ""},
		{"SELECT 1 FROM docs d, shares s WHERE d.id IN (SELECT s.doc_id)", ""},
		{"SELECT 1 FROM docs d, shares s WHERE EXISTS (SELECT 1 FROM links l WHERE l.doc_id = d.id AND l.folder_id = s.level)", ""},
		{"SELECT 1 FROM docs d, shares s WHERE EXISTS (SELECT 1 FROM links l WHERE l.doc_id = d.id AND s.level = 1)", loose + "s"},
		{"SELECT (SELECT 1 FROM links l WHERE l.doc_id = d.id AND l.folder_id = s.level) FROM docs d, shares s", loose + "s"},
		{"SELECT 1 FROM docs d, shares s ORDER BY (SELECT 1 FROM links l WHERE l.doc_id = d.id AND l.folder_id = s.level)", loose + "s"},
		{"SELECT s.doc_id = d.id FROM docs d, shares s", loose + "s"},

		// Markers.
		{"SELECT 1 FROM docs d JOIN shares s ON true WHERE" + opt + shared, loose + "s"},
		{"SELECT 1 FROM docs d JOIN shares s ON" + opt + shared, loose + "s"},
		{"SELECT 1 FROM docs d JOIN shares s ON true WHERE (s.level = 1" + opt + "AND " + shared + ")", loose + "s"},
		{"SELECT 1 FROM docs d" + opt + "JOIN shares s ON " + shared, ""},
		{"SELECT 1 FROM docs d" + opt + "JOIN shares s ON s.user_id = :v", loose + "s"},
		{"SELECT 1 FROM docs d" + opt + "JOIN shares s ON s.user_id = :v WHERE" + opt + shared, ""},
		{"SELECT 1 FROM docs d" + opt + "JOIN shares s ON s.user_id = :v WHERE" + opt2 + shared, loose + "s"},
		{"SELECT 1 FROM docs d" + opt + "JOIN shares s ON " + shared + opt2 + "JOIN users u ON u.id = s.user_id", ""},
		{"SELECT 1 FROM docs d JOIN users u ON true" + opt + "JOIN shares s ON " + shared + " AND s.user_id = u.id", loose + "u"},
		{"SELECT 1 FROM docs d JOIN shares s ON (" + opt + shared + opt2 + "OR s.level = d.folder_id)", ""},
		{"SELECT 1 FROM docs d JOIN shares s ON (" + opt + shared + opt2 + "OR s.user_id = :v)", loose + "s"},
		{"SELECT 1 FROM docs d JOIN shares s ON (" + opt + "s.user_id = :v" + opt2 + "OR " + shared + ")", loose + "s"},
		{"SELECT 1 FROM docs d JOIN shares s ON (" + shared + opt2 + "OR s.user_id = :v)", ""},
		{"SELECT 1 FROM docs d JOIN shares s ON (s.user_id = :v" + opt2 + "OR " + shared + ")", loose + "s"},
		{"SELECT 1 FROM docs d WHERE" + opt + "EXISTS (SELECT 1 FROM shares s WHERE " + shared + ")", ""},
		{"SELECT 1 FROM docs d WHERE" + opt + "EXISTS (SELECT 1 FROM shares s WHERE s.level = 1" + opt2 + "AND " + shared + ")", exists},

		// A name belongs to the only relation whose columns are not all known.
		{"SELECT 1 FROM docs d, (SELECT f(1)) s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, (SELECT 1 AS a) s WHERE doc_id = title", loose + "s"},
		{"SELECT 1 FROM docs d, (SELECT f(1), 1 AS a) s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, (SELECT * FROM g() x CROSS JOIN users) s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, (SELECT f(1), u.* FROM users u) s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, (SELECT u.* FROM users u) s WHERE doc_id = title", loose + "s"},
		{"SELECT 1 FROM docs d, (SELECT (u).* FROM users u) s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, (SELECT u.*, f(1) FROM users u) s WHERE doc_id = title", ""},
		{"SELECT 1 FROM docs d, (VALUES (1)) s WHERE doc_id = title", ""},
		// What the code could mix up.
		{"SELECT 1 FROM unnest(:ids) i WHERE i.i IN (SELECT doc_id FROM shares FOR KEY SHARE)", ""},
		{"SELECT 1 FROM unnest(:ids) i WHERE i.i IN (SELECT doc_id FROM shares FOR SHARE)", ""},
		{"SELECT 1 FROM unnest(:ids) i WHERE i.i IN (SELECT doc_id FROM shares FOR NO KEY UPDATE)", ""},
		{"SELECT 1 FROM unnest(:ids) i WHERE i.i IN (SELECT doc_id FROM shares FOR UPDATE)", ""},
		{"WITH w AS (1) SELECT 1 FROM w", ""},
		{"SELECT 1 FROM comments c JOIN links l ON f(doc_id)", loose + "l"},
		{"SELECT 1 FROM docs d JOIN shares s USING", loose + "s"},
		{"SELECT 1 FROM shares s NATURAL LEFT JOIN links l", ""},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE over = title)", "title can be"},
		{"WITH w AS (SELECT ALL * FROM users) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"WITH w AS (SELECT DISTINCT ON (s.name) * FROM users s) " + d + "d.id IN (SELECT id FROM w)", ""},
		{"UPDATE docs SET title = 'x' WHERE id = :id RETURNING (SELECT title FROM shares)", "title can be a column of docs"},
		{"INSERT INTO docs (id) SELECT u.id FROM users u WHERE u.id IN (SELECT name FROM shares) ON CONFLICT DO NOTHING", "name can be a column of u"},
		{d + "d.id IN (SELECT DISTINCT f(level) id FROM shares)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT a FROM g(1) s CROSS JOIN shares)", ""},
		{d + "d.id = (SELECT level AS id FROM shares ORDER BY id, user_id LIMIT 1)", ""},
		{d + "d.id IN (SELECT user_id FROM shares UNION SELECT level AS id FROM shares GROUP BY id)", ""},
		{"SELECT 1 FROM docs d, f() s, g() u WHERE u.a = s.a AND doc_id = title", loose + "s"},
		{"SELECT 1 FROM docs d, (SELECT s.level FROM shares s) WHERE (d).id = 1", loose},
		{"SELECT 1 FROM docs d JOIN LATERAL (SELECT count(*) AS n FROM comments c WHERE c.doc_id = d.id) x ON true", ""},
		{"SELECT 1 FROM docs d, shares s WHERE d.id IN (SELECT l.doc_id FROM links l WHERE (SELECT s.level) = 1)", loose + "s"},
		{"SELECT 1 FROM f() s, g() u JOIN docs d USING (folder_id) WHERE s.a = u.a", loose + "d"},
		{"SELECT 1 FROM docs d JOIN (f() a JOIN g() b ON a.x = b.x) USING (folder_id)", loose + "a"},
		{"SELECT EXISTS (WITH w AS (SELECT s.doc_id FROM shares s WHERE " + shared + ") SELECT 1 FROM w) FROM docs d", ""},
		{"SELECT EXISTS (SELECT 1 FROM shares s WHERE " + shared + ") FROM docs d", ""},
		{"SELECT 1 FROM docs d, shares s WHERE", loose + "s"},
		{"SELECT 1 FROM docs d JOIN users u ON u.id = d.owner_id JOIN shares s ON (" + opt + shared + opt2 + "OR (u.name = d.title AND u.id = s.level))", ""},
		{"SELECT 1 FROM docs d, shares s WHERE (SELECT s.level = 1 AND d.id = 1)", ""},
		{"SELECT 1 FROM docs d, shares s WHERE EXISTS (SELECT d.id, s.level FROM links l WHERE l.doc_id = d.id)", loose + "s"},
		{d + "EXISTS (SELECT 1 FROM shares s WHERE " + shared + " AND s.user_id IN (SELECT u.id FROM users u WHERE u.name = 'admin'))", ""},
		{d + "d.id IN (SELECT s.doc_id + u.id FROM shares s, users u)", loose + "u"},
		{"SELECT 1 FROM docs d, shares s GROUP BY d.id HAVING EXISTS (SELECT 1 FROM links l WHERE l.doc_id = max(d.id) AND l.folder_id = max(s.level))", ""},
		{"SELECT 1 FROM docs d" + opt + "JOIN shares s ON " + shared + " JOIN users u ON true WHERE" + opt + "s.user_id = u.id", loose + "u"},

		// Each condition of an OR connects, but with another relation.
		{"SELECT 1 FROM docs d JOIN users u ON u.id = d.owner_id JOIN shares s ON (" + opt + shared + opt2 + "OR s.user_id = u.id)", ""},
		{"SELECT 1 FROM docs d JOIN shares s ON (" + opt + shared + opt2 + "OR s.user_id = u.id) JOIN users u ON u.id = d.owner_id", ""},
		{"SELECT 1 FROM docs d JOIN users u ON true JOIN shares s ON (" + opt + shared + opt2 + "OR s.user_id = u.id)", loose},
		{"SELECT 1 FROM docs d JOIN users u ON u.id = d.owner_id WHERE EXISTS (SELECT 1 FROM shares s WHERE (" + opt + shared + opt2 + "OR s.user_id = u.id))", ""},
		{"SELECT 1 FROM docs d JOIN users u ON u.id = d.owner_id WHERE EXISTS (SELECT 1 FROM shares s WHERE (" + opt + shared + opt2 + "OR s.user_id = :v))", exists},
		{"SELECT 1 FROM docs d JOIN shares s ON (" + opt + shared + opt2 + "OR s.user_id = u.id) JOIN users u ON (\n-- @opt C\nu.id = d.owner_id\n-- @opt D\nOR u.id = d.folder_id)", ""},
		{"SELECT 1 FROM docs d JOIN shares s ON ((" + opt + shared + opt2 + "OR s.level = d.id)\n-- @opt C\nOR s.user_id = d.id)", ""},
		{"SELECT 1 FROM docs d JOIN shares s ON (\n-- @opt C\n(" + opt + shared + opt2 + "OR s.level = d.id)\n-- @opt D\nOR s.user_id = d.id)", ""},
		{"SELECT 1 FROM docs d JOIN shares s ON true WHERE\n-- @opt C\n(" + opt + shared + opt2 + "OR s.level = d.id)", loose + "s"},
		// Words that are no columns.
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level = 1 AND NOT title)", "title can be"},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT doc_id FROM shares GROUP BY doc_id HAVING count(*) FILTER (WHERE level = 1) > 0)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT row_number() OVER (PARTITION BY user_id ORDER BY level) FROM shares)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT row_number() OVER (ORDER BY level) FROM shares)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT sum(level) OVER (ORDER BY level ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) FROM shares)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT sum(level) OVER (ORDER BY level ROWS BETWEEN CURRENT ROW AND UNBOUNDED FOLLOWING) FROM shares)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT doc_id FROM shares WHERE (level = 1) IS UNKNOWN AND (level = 2) IS NOT UNKNOWN)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT doc_id FROM shares WHERE level BETWEEN SYMMETRIC 1 AND 2)", ""},
		{"SELECT 1 FROM f(:ids) i, docs d HAVING count(d.id) FILTER (WHERE d.id > 1) > 0", loose + "d"},
		{"SELECT 1 FROM f(:ids) i, docs d WHERE (d.id = 1) IS UNKNOWN", loose + "d"},
		{"SELECT 1 FROM f(:ids) i WHERE EXISTS (SELECT s FROM shares s WHERE s.doc_id = i.a)", ""},
		{"SELECT 1 FROM docs d WHERE EXISTS (SELECT title FROM shares title WHERE title.doc_id = d.id)", "title can be a column of d"},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT sum(level) OVER (w ROWS 1 PRECEDING) FROM shares WINDOW w AS (PARTITION BY doc_id))", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT sum(level) OVER w FROM shares WINDOW w AS (ORDER BY doc_id))", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT doc_id FROM shares WHERE now() > level::timestamp with time zone AND level = 1)", ""},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level AT TIME ZONE title > now())", "title can be"},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT doc_id FROM ONLY shares)", ""},
		{"SELECT 1 FROM f(:ids) i WHERE i.a IN (SELECT doc_id FROM shares FOR UPDATE)", ""},
		// A select list can be empty.
		{"SELECT FROM docs ORDER BY title", ""},
		{d + "EXISTS (SELECT FROM shares s WHERE " + shared + ")", ""},
		// Aliases of joins.
		{"SELECT 1 FROM docs d JOIN (shares s JOIN users u ON u.id = s.user_id) AS j ON j.doc_id = d.id", ""},
		{"SELECT 1 FROM docs d JOIN (shares s JOIN users u ON u.id = s.user_id) j ON j.doc_id = d.id", ""},
		{"SELECT 1 FROM docs d JOIN (shares s JOIN users u ON u.id = s.user_id) j ON j.doc_id = :v", loose + "s"},
		{"SELECT 1 FROM shares s JOIN links l USING (doc_id) AS j JOIN docs d ON j.doc_id = d.id", ""},
		{"SELECT 1 FROM shares s JOIN links l USING (doc_id) AS j JOIN docs d ON j.doc_id = :v", loose + "d"},

		{d + "EXISTS (SELECT 1 FROM (shares s JOIN users u ON u.id = s.user_id) j WHERE j.doc_id = d.id)", ""},
		{"SELECT 1 FROM docs d JOIN (shares s JOIN users u ON u.id = s.user_id) j ON j = level(d.id)", loose + "s"}, // cannot tell whose column a whole row is

		// Writes.
		{"UPDATE comments SET body = :b FROM docs d WHERE d.id = :d", loose + "d"},
		{"UPDATE comments SET body = :b FROM docs d WHERE d.id = :d AND comments.doc_id = d.id", ""},
		{"UPDATE comments SET body = d.title FROM docs d WHERE d.id = :d", loose + "d"},
		{"DELETE FROM comments USING docs d WHERE d.id = :d", loose + "d"},
		{"DELETE FROM comments USING docs d WHERE d.id = :d AND comments.doc_id = d.id", ""},
		{"DELETE FROM docs WHERE org_id = :o AND docs.id IN (SELECT id FROM shares)", "id can be a column of docs"},
		{"WITH w AS (DELETE FROM comments USING docs d WHERE d.id = :d RETURNING 1) SELECT 1 FROM w", loose + "d"},
	} {
		q, err := Parse("q.sql", "-- name: Q :many\n"+c.sql, Options{Lex: pg.Lex})
		if err != nil {
			t.Errorf("%v\n%s", err, c.sql)
			continue
		}
		checkConnected(t, q[0], c.sql, c.want)
	}
}

func checkConnected(t *testing.T, q *Query, sql, want string) {
	t.Helper()
	err := q.Connected(func(name string) []string { return tables[name] })
	if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
		t.Errorf("got  %v\nwant %q\n%s", err, want, sql)
	}
}

// TestConnectedLite is about names that SQLite reads in another way.
func TestConnectedLite(t *testing.T) {
	lite := LexOptions{Backticks: true, Brackets: true, QuestionParams: true, FoldQuoted: true, BareColumns: true}
	const d = "SELECT d.id FROM docs d WHERE "
	for _, c := range []struct{ sql, want string }{
		{d + "d.id IN (SELECT level AS id FROM shares WHERE id = 1)", ""},
		{d + "d.id IN (SELECT level AS id FROM shares WHERE title = 1)", "title can be"},
		{d + "d.id IN (SELECT id AS id FROM shares)", "id can be"},
		{d + "d.id IN (SELECT id 'id' FROM shares)", "id can be"},
		{d + "d.id IN (SELECT id AS id FROM shares WHERE level = 1)", "id can be"},
		{d + "EXISTS (SELECT 1 FROM shares WHERE [ID] = doc_id)", "[ID] can be"},
		{d + "d.id IN (SELECT doc_id FROM shares WHERE level IS title)", "title can be"},
	} {
		q, err := Parse("q.sql", "-- name: Q :many\n"+c.sql, Options{Lex: lite})
		if err != nil {
			t.Fatal(err)
		}
		checkConnected(t, q[0], c.sql, c.want)
	}
}

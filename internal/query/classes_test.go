package query

import (
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/schema"
)

// family has docs with a tenant, files and notes below docs, pages below files,
// lines below notes with the key of docs, and vault, which the database guards.
func family() Options {
	link := func(column, parent, ref, key string) schema.Link {
		return schema.Link{Column: column, Parent: parent, Ref: ref, Key: key, Refuses: true}
	}
	loose := link("doc", "docs", "id", "docs.id")
	loose.Refuses = false
	loose.Aliases = []string{"rowid", "oid"}
	return Options{
		Require: map[string]string{"docs": "org"},
		Through: map[string]schema.Link{
			"Files": link("doc", "docs", "id", "Docs.id"), "pages": link("file", "files", "id", "files.id"),
			"notes": link("doc", "docs", "id", "docs.id"), "lines": link("note", "notes", "doc", "docs.id"),
			"keys": link("vault", "vault", "id", "vault.id"), "loose": loose,
		},
		Guarded: map[string]bool{"Vault": true, "docs": true, "files": true}, // the last two are listed too, which counts
	}
}

func parseFamily(kind, sql string) error {
	_, err := Parse("q.sql", "-- name: Q :"+kind+"\n"+strings.ReplaceAll(sql, "@opt", "\n-- @opt"), family())
	return err
}

func TestChildrenAccepted(t *testing.T) {
	const visible = "(SELECT d.id FROM docs d WHERE d.org = :org)"
	const parent = "(SELECT d.id FROM docs d WHERE d.org = :org AND d.id = :doc)"
	for _, sql := range []string{
		"SELECT f.id FROM files f JOIN docs d ON d.id = f.doc WHERE d.org = :org",
		"SELECT f.id FROM docs d JOIN files f ON d.id = f.doc WHERE d.org = :org",
		"SELECT f.id FROM docs d JOIN files f ON f.doc = d.id AND d.org = :org WHERE d.org = :org",
		"SELECT f.id FROM Files f, docs d WHERE f.doc = d.id AND d.org = :org",
		"SELECT f.id FROM docs d LEFT JOIN files f ON f.doc = d.id WHERE d.org = :org",
		"SELECT d.id FROM docs d @opt F\nJOIN files f ON f.doc = d.id\nWHERE d.org = :org",
		"SELECT f.id FROM files f JOIN docs d ON d.id = f.doc AND d.org = :org LEFT JOIN people p ON p.id = f.by",
		"SELECT f.id FROM files f WHERE f.doc IN " + visible,
		"SELECT id FROM files WHERE doc IN " + visible + " AND id = :id",
		"SELECT f.id FROM files f WHERE f.doc IN (SELECT d.id AS doc FROM docs d WHERE d.org = :org)",
		"SELECT f.id FROM files f WHERE f.doc IN (SELECT n.doc FROM notes n JOIN docs d ON d.id = n.doc WHERE d.org = :org)",
		"SELECT p.id FROM people p JOIN files f ON f.by = p.id AND f.doc IN " + visible,
		"SELECT p.id FROM pages p JOIN files f ON f.id = p.file JOIN docs d ON d.id = f.doc WHERE d.org = :org",
		"SELECT p.id FROM pages p WHERE p.file IN (SELECT f.id FROM files f WHERE f.doc IN " + visible + ")",
		"SELECT f.id, n.doc FROM docs d JOIN files f ON f.doc = d.id JOIN notes n ON n.doc = f.doc WHERE d.org = :org",
		"SELECT l.id FROM lines l JOIN docs d ON d.id = l.note WHERE d.org = :org",
		"SELECT l.id FROM lines l JOIN notes n ON n.doc = l.note JOIN docs d ON d.id = n.doc WHERE d.org = :org",
		"SELECT d.id FROM docs d WHERE d.org = :org AND EXISTS (SELECT 1 FROM files f WHERE f.doc = d.id)",
		"SELECT d.id FROM docs d WHERE d.org = :org AND NOT EXISTS (SELECT 1 FROM files f WHERE f.doc = d.id AND f.v = 1)",
		"SELECT d.id, (SELECT count(*) FROM files f WHERE f.doc = d.id) FROM docs d WHERE d.org = :org",
		"SELECT f.id FROM files f WHERE @opt F\nf.v = 1 AND f.doc IN " + visible,
		"SELECT f.id FROM people p RIGHT JOIN docs d ON d.owner = p.id JOIN files f ON f.doc = d.id WHERE d.org = :org",
		// The database looks after vault.
		"SELECT v.id FROM vault v",
		"SELECT k.id FROM keys k JOIN vault v ON v.id = k.vault",
		"SELECT k.id FROM keys k WHERE k.vault IN (SELECT v.id FROM vault v)",
		"WITH docs AS (SELECT 1 AS id) SELECT v.id FROM vault v",
	} {
		if err := parseFamily("many", sql); err != nil {
			t.Errorf("%v\n%s", err, sql)
		}
	}
	for _, sql := range []string{
		"UPDATE files SET v = :v WHERE id = :id AND doc IN " + visible,
		"UPDATE files AS f SET v = :v, by = d.owner FROM docs d WHERE d.id = f.doc AND d.org = :org",
		"UPDATE files SET v = doc WHERE doc IN " + visible,
		"DELETE FROM files WHERE doc IN " + visible,
		"INSERT INTO files (doc, v) VALUES (" + parent + ", :v)",
		"INSERT INTO files (v, doc) VALUES (:v, " + parent + "), (1, " + parent + ")",
		"INSERT INTO files (v, doc) SELECT f.v, f.doc FROM files f JOIN docs d ON d.id = f.doc WHERE d.org = :org",
		"INSERT INTO files (doc, v) SELECT d.id AS doc, d.v * 2 FROM docs d WHERE d.org = :org AND d.id = :doc",
		"INSERT INTO files (doc) SELECT d.id FROM docs d WHERE d.org = :org UNION SELECT n.doc FROM notes n JOIN docs d ON d.id = n.doc WHERE d.org = :org",
		"INSERT INTO lines (note) VALUES (" + parent + ")",
		"INSERT INTO loose (doc) SELECT d.id FROM docs d WHERE d.org = :org AND d.id = :doc",
		"WITH RECURSIVE files AS (SELECT 1 AS x) INSERT INTO files (doc) SELECT d.id FROM docs d WHERE d.org = :org",
		"INSERT INTO loose (doc, v) SELECT d.id, count(*) FROM docs d WHERE d.org = :org GROUP BY d.id, d.cube",
		"INSERT INTO files (doc) SELECT d.id FROM people p LEFT JOIN docs d ON d.org = :org",
		"UPDATE files SET rowid = 1 WHERE doc IN " + visible,
		"UPDATE loose SET v = rowid WHERE doc IN " + visible,
		"INSERT INTO keys (vault) VALUES ((SELECT v.id FROM vault v WHERE v.id = :id))",
		"INSERT INTO files (id, doc) VALUES (:id, " + parent + ") ON CONFLICT (id) DO NOTHING",
		"INSERT INTO files (id, doc, v) VALUES (:id, " + parent + ", 1) ON CONFLICT (id) DO UPDATE SET v = excluded.v WHERE files.doc = excluded.doc",
		"INSERT INTO vault (id) VALUES (:id)",
	} {
		if err := parseFamily("exec", sql); err != nil {
			t.Errorf("%v\n%s", err, sql)
		}
	}
}

func TestChildrenRejected(t *testing.T) {
	const visible = "(SELECT d.id FROM docs d WHERE d.org = :org)"
	const parent = "(SELECT d.id FROM docs d WHERE d.org = :org AND d.id = :doc)"
	const alone = "files must be tied to its parent docs"
	for _, c := range []struct{ sql, want string }{
		{"SELECT id FROM files", alone + " without @opt: join it ON docs.id = files.doc, or write files.doc IN (SELECT p.id FROM docs p WHERE ...)"},
		{"SELECT id FROM files WHERE doc = :doc", alone},
		{"SELECT f.id FROM files f JOIN docs d ON d.id = f.doc", "files must be tied"},
		{"SELECT f.id FROM docs d JOIN files f ON f.doc = d.id", "docs needs the condition"},
		{"SELECT f.id FROM files f LEFT JOIN docs d ON d.id = f.doc AND d.org = :org", alone},
		{"SELECT f.id FROM docs d RIGHT JOIN files f ON d.id = f.doc WHERE d.org = :org", alone},
		{"SELECT f.id FROM files f @opt D\nJOIN docs d ON d.id = f.doc AND d.org = :org", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org @opt D\nAND f.doc = d.id", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND (f.doc = d.id OR f.v = 1)", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND NOT f.doc = d.id", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND f.doc <= d.id", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND f.doc = d.owner", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND f.id = d.id", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND f.doc = f.doc", alone},
		{"SELECT f.id FROM files f, docs d WHERE d.org = :org AND f.doc + 1 = d.id", alone},
		{"SELECT p.id FROM pages p JOIN docs d ON d.id = p.file WHERE d.org = :org", "pages must be tied to its parent files"},
		{"SELECT p.id FROM pages p JOIN files f ON f.id = p.file", "must be tied"},
		{"SELECT f.id FROM files f JOIN notes n ON n.doc = f.doc", "must be tied"},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT d.id FROM docs d WHERE d.org = :org) OR f.v = 1", alone},
		{"SELECT f.id FROM files f WHERE @opt D\nf.doc IN " + visible, alone},
		{"SELECT f.id FROM files f WHERE f.doc NOT IN " + visible, alone},
		{"SELECT f.id FROM files f WHERE NOT f.doc IN " + visible, alone},
		{"SELECT f.id FROM files f WHERE f.id IN " + visible, alone},
		{"SELECT f.id FROM files f WHERE f.doc IN " + visible + " = false", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (:doc)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT d.owner FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT d.id + 1 FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT d - id FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT id FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT e.id FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT * FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT f.doc FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT d.id FROM docs d WHERE d.org = :org UNION SELECT p.id FROM people p)", alone},
		{"SELECT f.id FROM files f WHERE f.doc IN (SELECT p.id FROM people p UNION SELECT d.id FROM docs d WHERE d.org = :org)", alone},
		{"SELECT f.id FROM files f WHERE EXISTS (SELECT 1 FROM docs d WHERE d.id = f.doc AND d.org = :org)", alone},
		{"SELECT p.id FROM people p LEFT JOIN files f ON f.by = p.id AND EXISTS (SELECT 1 FROM docs d WHERE d.org = :org AND f.doc = d.id)", alone},
		{"SELECT d.id FROM docs d WHERE d.org = :org AND EXISTS (SELECT 1 FROM files f WHERE doc = d.id)", alone},
		{"SELECT f.id FROM files f(id, doc) JOIN docs d ON d.id = f.doc WHERE d.org = :org", "files is listed under through, so its columns cannot be renamed"},
		{"DELETE FROM files WHERE id = :id", alone},
		{"UPDATE files SET v = 1 WHERE id = :id", alone},
		{"SELECT k.id FROM keys k, vault v WHERE k.vault = v.id OR k.v = 1", "keys must be tied"},
		{"SELECT k.id FROM keys k, vault v WHERE k.v = 1 OR k.v = 2 AND k.vault = v.id", "keys must be tied"},
		{"SELECT d.id FROM docs d JOIN files f ON f.doc = d.id WHERE f.doc IN " + visible, "docs needs the condition"}, // true, but the rule for docs is simple
		{"WITH n AS (INSERT INTO files (doc) VALUES (:doc) RETURNING id) SELECT n.id FROM n", "files.doc must come from"},
		{"WITH u AS (UPDATE files SET v = 1 WHERE files.doc IN " + visible + " RETURNING id), n AS (INSERT INTO files (doc) VALUES (:doc) RETURNING id) SELECT n.id FROM n", "files.doc must come from"},
		// Something else that has the name of the parent.
		{"WITH docs AS (SELECT 1 AS id, 2 AS org) SELECT f.id FROM files f JOIN docs d ON d.id = f.doc WHERE d.org = :org", alone},
		{"WITH vault AS (SELECT 1 AS id) SELECT k.id FROM keys k JOIN vault v ON v.id = k.vault", "keys must be tied to its parent vault"},
		{"SELECT k.id FROM keys k JOIN vault v(x, id) ON v.id = k.vault", "keys must be tied"},
		{"SELECT k.id FROM keys k", "keys must be tied"},

		{"SELECT v.id FROM vault v WHERE v.id IS DISTINCT FROM \"Files\"", "cannot tell how the table Files is used here"},
		{"UPDATE files SET v = 1,\ndoc = :doc WHERE doc IN " + visible, "q.sql:3: Q: files.doc cannot be changed"},
		{"UPDATE files SET (v,\ndoc) = (1, 2) WHERE doc IN " + visible, "q.sql:3: Q: files.doc cannot be changed"},
		{"UPDATE files AS f SET doc = " + parent + " WHERE f.doc IN " + visible, "files.doc cannot be changed"},
		{"INSERT INTO files (doc) VALUES (:doc)", "files.doc must come from a row of docs that the query is allowed to see: name the columns and write (SELECT p.id FROM docs p WHERE ... AND p.id = :doc)"},
		{"INSERT INTO files (doc) VALUES (" + parent + "), (:doc)", "files.doc must come from"},
		{"INSERT INTO files (doc) VALUES (:doc), (" + parent + ")", "files.doc must come from"},
		{"INSERT INTO files (doc) VALUES (" + parent + " + 1)", "files.doc must come from"},
		{"INSERT INTO files (doc) VALUES ((SELECT d.owner FROM docs d WHERE d.org = :org))", "files.doc must come from"},
		{"INSERT INTO files (doc) VALUES ((SELECT p.id FROM people p))", "files.doc must come from"},
		{"INSERT INTO files (id, doc) VALUES (" + parent + ", :doc)", "files.doc must come from"},
		{"INSERT INTO files (id, doc) VALUES (" + parent + ")", "files.doc must come from"},
		{"INSERT INTO files (v) VALUES (1)", "files.doc must come from"},
		{"INSERT INTO files VALUES (1, " + parent + ")", "files.doc must come from"},
		{"INSERT INTO files DEFAULT VALUES", "files.doc must come from"},
		{"INSERT INTO files (doc) SELECT p.id FROM people p", "files.doc must come from"},
		{"INSERT INTO files (doc) SELECT :doc FROM docs d WHERE d.org = :org", "files.doc must come from"},
		{"INSERT INTO files (doc) SELECT d.id FROM docs d WHERE d.org = :org UNION SELECT p.id FROM people p", "files.doc must come from"},
		{"INSERT INTO files (v, doc) SELECT p.*, d.id FROM people p, docs d WHERE d.org = :org", "files.doc must come from"},
		{"INSERT INTO files (v, doc) SELECT d.id FROM docs d WHERE d.org = :org", "files.doc must come from"},
		{"INSERT INTO loose (doc) VALUES (" + parent + ")", "loose.doc would be NULL or a new number and no error; use INSERT INTO loose (...) SELECT p.id, ... FROM docs p"},
		{"INSERT INTO loose (doc) SELECT d.id FROM people p LEFT JOIN docs d ON d.org = :org", "loose.doc could be NULL, or a new number"},
		{"INSERT INTO loose (doc, v) SELECT d.id, count(*) FROM docs d WHERE d.org = :org", "loose.doc could be NULL"},
		{"INSERT INTO loose (doc) SELECT d.id FROM docs d WHERE d.org = :org GROUP BY ROLLUP (d.id)", "loose.doc could be NULL"},
		{"INSERT INTO loose (doc) SELECT d.id FROM docs d WHERE d.org = :org GROUP BY CUBE (d.id)", "loose.doc could be NULL"},
		{"INSERT INTO loose (doc) SELECT d.id FROM docs d WHERE d.org = :org GROUP BY GROUPING SETS ((d.id), ())", "loose.doc could be NULL"},
		{"INSERT INTO loose (doc) SELECT p.id FROM people p", "loose.doc must come from"},
		{"INSERT INTO loose (doc, oid) SELECT d.id, :id FROM docs d WHERE d.org = :org", "oid is another name of loose.doc"},
		{"UPDATE loose SET rowid = :id WHERE doc IN " + visible, "loose.doc cannot be changed"},
		{"WITH RECURSIVE files AS (SELECT 1 AS x) INSERT INTO files (doc) SELECT p.b FROM people p(a, b)", "files.doc must come from"},
		{"WITH RECURSIVE files AS (SELECT 1 AS x), y AS (SELECT 2 AS z) INSERT INTO files (doc) SELECT y.z FROM y", "files.doc must come from"},
		{"WITH RECURSIVE files AS (SELECT 1 AS x), y AS (SELECT 2 AS z) INSERT INTO files (doc) VALUES ((SELECT y.z FROM y))", "files.doc must come from"},
		{"INSERT INTO files (id, doc) VALUES (1, " + parent + ") ON CONFLICT (id) DO SELECT RETURNING *", "ON CONFLICT DO SELECT on files can return a row of others (it is listed under through)"},
		{"INSERT INTO docs (id, org) VALUES (1, :org) ON CONFLICT (id) DO SELECT RETURNING *", "ON CONFLICT DO SELECT on docs can return a row of others (it is listed under require)"},
		{"INSERT INTO files (id, doc) VALUES (1, " + parent + ") ON CONFLICT (id) DO UPDATE SET v = 1", "ON CONFLICT DO UPDATE on files needs WHERE files.doc = excluded.doc, without @opt (it is listed under through)"},
		{"INSERT INTO files (id, doc) VALUES (1, " + parent + ") ON CONFLICT (id) DO UPDATE SET v = 1 WHERE files.doc = :doc", "needs WHERE files.doc = excluded.doc"},
		{"INSERT INTO files (id, doc) VALUES (1, " + parent + ") ON CONFLICT (id) DO UPDATE SET doc = 1 WHERE files.doc = excluded.doc", "files.doc cannot be changed"},
		{"INSERT INTO files (doc, doc) VALUES (" + parent + ", 7)", "files.doc is named twice"},
		{"INSERT INTO files (doc) VALUES", "files.doc must come from a row of docs"},
		{"INSERT OR REPLACE INTO files (id, doc) VALUES (1, " + parent + ")", "OR REPLACE on files can delete rows of others (it is listed under through)"},
	} {
		kind := "many"
		if !strings.HasPrefix(c.sql, "SELECT") && !strings.HasPrefix(c.sql, "WITH") {
			kind = "exec"
		}
		if err := parseFamily(kind, c.sql); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("got %v, want %q\n%s", err, c.want, c.sql)
		}
	}
}

package query

import (
	"strings"
	"testing"
)

// tenants has docs and notes with a tenant, orgs whose key is the tenant, and people.
var tenants = Options{
	Lex:     pg.Lex,
	Require: map[string]string{"docs": "org", "Notes": "org", "orgs": "id"},
	Aliases: map[string][]string{"Orgs": {"rowid", "oid"}},
}

func parseTenants(sql string) (*Query, error) {
	qs, err := Parse("q.sql", "-- name: Q :exec\n"+strings.ReplaceAll(sql, "@opt", "\n-- @opt"), tenants)
	if err != nil {
		return nil, err
	}
	return qs[0], nil
}

func TestTenant(t *testing.T) {
	for _, c := range []struct{ sql, want string }{ // the value that names the tenant
		{"SELECT p.id FROM people p WHERE p.id = :id", ""},
		{"SELECT p.id FROM people p WHERE p.org = :org AND 1 = :one", ""},
		{"SELECT d.id FROM docs d WHERE d.id = :id AND d.org = :org", "org"},
		{"SELECT d.id FROM docs d WHERE :o = d.org AND d.id = :id", "o"},
		{"SELECT d.id FROM docs d JOIN notes n ON n.doc = d.id AND n.org = :org WHERE d.org = :org", "org"},
		{"SELECT d.id FROM docs d JOIN notes n ON n.org = d.org WHERE d.org = :org AND d.id = :id", "org"},
		{"SELECT d.id FROM docs d WHERE d.org = :org AND d.org <> :other AND (d.org = :a OR d.id = 1)", "org"}, // these take rows away
		{"SELECT p.id FROM people p WHERE p.id IN (SELECT d.owner FROM docs d WHERE d.org = :org) AND p.id = :id", "org"},
		{"UPDATE docs SET title = :title WHERE org = :org AND id = :id", "org"},
		{"UPDATE people SET org = :org WHERE id = :id", ""},
		{"DELETE FROM docs WHERE id = :id AND org = :org", "org"},
		{"UPDATE orgs SET name = :name WHERE id = :id", "id"},

		{"INSERT INTO docs (title, org) VALUES (:title, :org)", "org"},
		{"INSERT INTO docs (title, org) VALUES (:title, :org), ('x', :org)", "org"},
		{"INSERT INTO docs (title, org) VALUES (:title, CAST(:org AS bigint))", "org"},
		{"INSERT INTO docs (title, org) VALUES (:title, :org::int8)", "org"},
		{"INSERT INTO docs (title, org) SELECT :title, :org", "org"},
		{"INSERT INTO docs (title, org) SELECT p.name, CAST(:org AS INT) AS org FROM people p WHERE p.id = :id", "org"},
		{"INSERT INTO docs (title, org) SELECT p.name, :org AS o FROM people p WHERE p.id = :id", "org"},
		{"INSERT INTO docs (title, org) SELECT d.title, d.org FROM docs d WHERE d.id = :id AND d.org = :org", "org"},
		{"INSERT INTO docs (title, org) SELECT n.title, n.org AS org FROM people p JOIN notes n ON n.by = p.id AND n.org = :org WHERE p.id = :id", "org"},
		{"INSERT INTO docs (title, org) SELECT 'a', :org UNION ALL SELECT d.title, d.org FROM docs d WHERE d.org = :org", "org"},
		{"INSERT INTO docs (org, n) SELECT d.org, count(*) FROM docs d WHERE d.org = :org GROUP BY d.org", "org"},
		{"INSERT INTO docs (org) WITH x AS (SELECT 1) SELECT :org FROM x", "org"},
		{"INSERT INTO docs (org, title) SELECT DISTINCT :org, p.name FROM people p", "org"},
		{"INSERT INTO docs (org, title) SELECT ALL d.org, d.title FROM docs d WHERE d.org = :org", "org"},
		{"INSERT INTO people (org) VALUES (:org)", ""},
		{"INSERT INTO orgs (name) VALUES (:name)", ""}, // a new tenant gets its number from the database
		{"INSERT INTO docs (id, org) VALUES (:id, :org) ON CONFLICT (id) DO UPDATE SET title = :title WHERE docs.org = :org", "org"},
		{"INSERT INTO docs (id, org) VALUES (:id, :org) ON CONFLICT (id) DO UPDATE SET title = :title WHERE docs.org = excluded.org", "org"},
		{"INSERT INTO docs (id) VALUES (:id) ON CONFLICT (id) DO UPDATE SET title = :title WHERE docs.org = :o", "o"},
		{"WITH x AS (INSERT INTO docs (org) VALUES (:org) RETURNING id) SELECT x.id FROM x WHERE x.id = :id", "org"},
	} {
		q, err := parseTenants(c.sql)
		if err != nil {
			t.Errorf("%v\n%s", err, c.sql)
			continue
		}
		got := ""
		if p := q.Tenant(); p >= 0 {
			got = q.Params[p]
		}
		if got != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.sql, got, c.want)
		}
	}
}

func TestOtherTenants(t *testing.T) {
	const value = "docs.org must be a :param, which is the tenant (it is listed under require)"
	const change = "docs.org cannot be changed: the row would belong to another tenant (it is listed under require)"
	two := func(a, b string) string {
		return "the query is about two tenants, :" + a + " and :" + b + "; write a query for each"
	}
	for _, c := range []struct{ sql, want string }{
		{"SELECT a.id FROM docs a JOIN docs b ON b.title = a.title AND b.org = :b WHERE a.org = :a", two("b", "a")},
		{"SELECT d.id FROM docs d WHERE d.org = :a AND d.org = :b", two("a", "b")},
		{"SELECT d.id FROM docs d WHERE d.org = :a AND EXISTS (SELECT 1 FROM notes n WHERE n.org = :b AND n.doc = d.id)", two("a", "b")},
		{"SELECT d.id FROM docs d WHERE d.org = :a UNION SELECT d.id FROM docs d WHERE d.org = :b", two("a", "b")},
		{"INSERT INTO docs (id, org) VALUES (:id, :a) ON CONFLICT (id) DO UPDATE SET title = 'x' WHERE docs.org = :b", two("a", "b")},
		{"INSERT INTO docs (org, title) SELECT :to, d.title FROM docs d WHERE d.org = :from", two("to", "from")},
		{"INSERT INTO docs (org) VALUES (:a), (:b)", two("a", "b")},

		{"UPDATE docs SET org = :to WHERE org = :org", change},
		{"UPDATE docs SET org = :org WHERE org = :org", change},
		{"UPDATE docs SET title = 'x', org = 1 WHERE org = :org", change},
		{"UPDATE docs SET title = 'x' @opt Move\n, org = :to WHERE org = :org", change},
		{"UPDATE docs SET (title, org) = ('x', 1) WHERE org = :org", change},
		{"UPDATE docs AS d SET org = 1 WHERE d.org = :org", change},
		{"INSERT INTO docs (id, org) VALUES (:id, :org) ON CONFLICT (id) DO UPDATE SET org = excluded.org WHERE docs.org = :org", change},
		{"UPDATE orgs SET id = :new WHERE id = :org", "orgs.id cannot be changed"},
		{"UPDATE orgs SET rowid = :new WHERE id = :org", "orgs.id cannot be changed"},
		{"UPDATE orgs SET name = 'x', oid = :new WHERE id = :org", "orgs.id cannot be changed"},
		{"INSERT INTO orgs (rowid) VALUES (:id)", "rowid is another name of orgs.id; write only that (it is listed under require)"},

		{"INSERT INTO docs VALUES (1, :org)", "name the columns of docs"},
		{"INSERT INTO docs (org) VALUES", value},
		{"INSERT INTO docs (org) VALUES (:org),", value},
		{"INSERT INTO docs (org) DEFAULT VALUES", value},
		{"INSERT INTO docs (org) SELECT DISTINCT 7", value},
		{"INSERT INTO docs (org) SELECT DISTINCT ON (d.id) 7 FROM docs d WHERE d.org = :org", value},
		{"INSERT INTO orgs (id, id) VALUES (:org, 7)", "orgs.id is named twice"},
		{"INSERT INTO docs (org, title, org) SELECT :org, 'x', 7", "docs.org is named twice"},
		{"INSERT INTO docs SELECT 1, :org", "name the columns of docs"},
		{"INSERT INTO docs (org) VALUES (7)", value},
		{"INSERT INTO docs (org) VALUES (:org), (7)", value},
		{"INSERT INTO docs (org) VALUES (7), (:org)", value},
		{"INSERT INTO docs (org) VALUES (:org + 1)", value},
		{"INSERT INTO docs (org) VALUES (DEFAULT)", value},
		{"INSERT INTO docs (org) VALUES (NULL)", value},
		{"INSERT INTO docs (org) VALUES (CAST(:org AS char))", value},
		{"INSERT INTO docs (org) VALUES (CAST(:org AS varchar(3)))", value},
		{"INSERT INTO docs (org) VALUES (CAST(:org + 1 AS int))", value},
		{"INSERT INTO docs (org) VALUES (:org::char)", value},
		{"INSERT INTO docs (org) VALUES (7::int)", value},
		{"INSERT INTO docs (org) VALUES (:org || uuid)", value},
		{"INSERT INTO docs (org) VALUES ((SELECT p.org FROM people p WHERE p.id = :id))", value},
		{"INSERT INTO docs (title, org) VALUES (:org)", value},
		{"INSERT INTO docs (org) SELECT 7", value},
		{"INSERT INTO docs (org) SELECT p.org FROM people p WHERE p.id = :id", value},
		{"INSERT INTO docs (org) SELECT p.* FROM people p", value},
		{"INSERT INTO docs (org) SELECT d.owner FROM docs d WHERE d.org = :org", value},
		{"INSERT INTO docs (org) SELECT d - org FROM docs d WHERE d.org = :org", value},
		{"INSERT INTO docs (org) SELECT e.org FROM docs d WHERE d.org = :org", value},
		{"INSERT INTO docs (title, org) SELECT :org", value},
		{"INSERT INTO docs (title, org) SELECT p.*, :org FROM people p", value},
		{"INSERT INTO docs (org) SELECT d.org FROM people p LEFT JOIN docs d ON d.org = :org", value},
		{"INSERT INTO docs (org, n) SELECT d.org, count(*) FROM docs d WHERE d.org = :org", value},
		{"INSERT INTO docs (org, n) SELECT d.org, count(*) FROM docs d WHERE d.org = :org GROUP BY ROLLUP (d.org)", value},
		{"INSERT INTO docs (org) SELECT :org UNION SELECT 7", value},
		{"INSERT INTO docs (org) SELECT 7 UNION SELECT :org", value},
		{"INSERT INTO docs (org) (SELECT 7)", value},
		{"INSERT INTO docs (org) SELECT 7 UNION VALUES (:org)", value},
		{"INSERT INTO docs (org) SELECT d.org + 1 FROM docs d WHERE d.org = :org", value},
		{"WITH x AS (INSERT INTO docs (org) VALUES (7) RETURNING id) UPDATE docs SET title = 'x' WHERE org = :org", value},
		{"WITH x AS (INSERT INTO docs (org) VALUES (7) RETURNING id) INSERT INTO docs (title) SELECT 'x' FROM x", value},
		{"WITH x AS (INSERT INTO docs (org) VALUES (7) RETURNING id) SELECT x.id FROM x WHERE x.id = :id", value},
	} {
		if _, err := parseTenants(c.sql); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n got %v\nwant %s", c.sql, err, c.want)
		}
	}
}

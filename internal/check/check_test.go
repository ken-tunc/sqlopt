package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

var (
	number = schema.Type{DB: "bigint", Go: "int64"}
	small  = schema.Type{DB: "integer", Go: "int32"}
	list   = schema.Type{DB: "bigint[]", Go: "int64", Array: true}
	text   = schema.Type{DB: "text", Go: "string"}
	point  = schema.Type{DB: "point"}
)

func column(table, name string, t schema.Type, notNull bool) schema.Column {
	return schema.Column{Table: table, Name: name, Type: t, NotNull: notNull}
}

var catalog = &schema.Catalog{Aggregates: map[string]bool{"count": true}, Tables: []schema.Table{
	{Name: "docs", Columns: []schema.Column{column("docs", "id", number, true), column("docs", "org", number, true),
		column("docs", "owner", number, true), column("docs", "note", text, false), column("docs", "up", number, false), column("docs", "size", number, true)}},
	{Name: "users", Columns: []schema.Column{column("users", "id", number, true)}},
	{Name: "recent", Columns: []schema.Column{column("recent", "id", number, false), column("recent", "org", number, false)}, Reads: []string{"users", "docs"}},
	{Name: "mine", Columns: []schema.Column{column("mine", "id", number, false), column("mine", "org", number, false)}, Reads: []string{"docs"}},
	{Name: "people", Columns: []schema.Column{column("people", "id", number, false)}, Reads: []string{"users"}},
}}

// fake is a database that finds nothing wrong, unless told otherwise.
type fake struct {
	params  []schema.Type
	columns []schema.Column
	tables  []string

	describe  func(sql string) (*Desc, error)
	canonical func(sql string) (string, error)
	noTables  error
	sampled   []string
	seen      []string
}

func (f *fake) Catalog() *schema.Catalog { return catalog }
func (f *fake) Close() error             { return nil }

func (f *fake) Describe(_ context.Context, sql string) (*Desc, error) {
	f.seen = append(f.seen, strings.Join(strings.Fields(sql), " "))
	if f.describe != nil {
		if d, err := f.describe(sql); d != nil || err != nil {
			return d, err
		}
	}
	d := &Desc{Columns: slices.Clone(f.columns)}
	for i, p := range f.params {
		if strings.Contains(sql, fmt.Sprintf("$%d", i+1)) {
			d.Params = append(d.Params, p)
		}
	}
	return d, nil
}

func (f *fake) Canonical(_ context.Context, sql string, _ []schema.Type) (string, error) {
	if f.canonical != nil {
		return f.canonical(sql)
	}
	return "", nil
}

func (f *fake) Tables(context.Context, string, []schema.Type) ([]string, error) {
	return f.tables, f.noTables
}

func run(t *testing.T, f Session, kind, sql string) (*Result, error) {
	t.Helper()
	lines := strings.Split(sql, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "@") {
			lines[i] = "-- " + l
		}
	}
	require := map[string]string{"docs": "org", "mine": "org"}
	var sampled []string
	if f, ok := f.(*fake); ok {
		sampled = f.sampled
	}
	qs, err := query.Parse("q.sql", "\n-- name: Q :"+kind+"\n"+strings.Join(lines, "\n"), query.Options{Require: require})
	if err != nil {
		t.Fatal(err)
	}
	return Query(context.Background(), f, "q.sql", qs[0], Options{
		Placeholder: "$", Classes: schema.Classes{Require: require}, Sampled: sampled,
		IDs: schema.IDs{"docs.id": "DocID", "docs.org": "OrgID", "docs.owner": "UserID", "users.id": "UserID", "docs.up": "DocID"},
	})
}

const one = "SELECT id FROM docs WHERE org = :org"

var id = []schema.Column{column("docs", "id", number, true)}

func TestRejected(t *testing.T) {
	bad := errors.New("syntax error")
	failOn := func(part string) func(string) (*Desc, error) {
		return func(sql string) (*Desc, error) {
			if strings.Contains(sql, part) {
				return nil, bad
			}
			return nil, nil
		}
	}
	differ := func(part string, d *Desc) func(string) (*Desc, error) {
		return func(sql string) (*Desc, error) {
			if strings.Contains(sql, part) {
				return d, nil
			}
			return nil, nil
		}
	}
	orgs := []schema.Type{number, number}
	for _, c := range []struct {
		name, kind, sql string
		f               fake
		want            string
	}{
		{"the query", "many", one, fake{params: orgs, columns: id, describe: failOn("SELECT")}, "q.sql:2: Q: the database rejects the query as written: syntax error"},
		{"type of a value", "many", one, fake{params: []schema.Type{point}, columns: id}, ":org has type point"},
		{"type of a column", "many", one, fake{params: orgs, columns: []schema.Column{column("", "p", point, false)}}, "column p has type point"},
		{"no columns", "many", one, fake{params: orgs}, "use :exec if"},
		{"columns", "exec", one, fake{params: orgs, columns: id}, "use :exec if"},
		{"no canonical form", "many", one, fake{params: orgs, columns: id, canonical: func(string) (string, error) { return "", bad }}, "cannot show how it reads the query: syntax error"},
		{"no canonical form when cut", "many", one + "\n@opt A\nAND id = 1", fake{params: orgs, columns: id, canonical: func(sql string) (string, error) {
			if strings.Contains(sql, "(id = 1)") {
				return "", bad
			}
			return "", nil
		}}, "does not accept the fragments as sqlopt cuts them: syntax error"},
		{"other reading", "many", one + "\n@opt A\nAND id = 1", fake{params: orgs, columns: id, canonical: func(sql string) (string, error) { return sql, nil }}, "in another way"},
		{"no tables", "many", one, fake{params: orgs, columns: id, noTables: bad}, "cannot list the tables of the query: syntax error"},
		{"hidden table", "many", "SELECT id FROM users", fake{columns: id, tables: []string{"zz", "users", "docs"}}, "docs is used in a way that sqlopt cannot check"},
		{"view", "many", "SELECT id FROM recent", fake{columns: id, tables: []string{"recent"}}, "recent shows rows of docs"},
		{"view after a listed table", "many", "SELECT r.id FROM recent r, docs d WHERE d.org = :org", fake{params: []schema.Type{number}, columns: id, tables: []string{"docs", "recent"}}, "recent shows rows of docs"},
		{"count below markers", "many", "SELECT u.id FROM users u JOIN (SELECT count(*) AS n FROM people p WHERE (\n@opt A\np.id = 1\n@opt B\nOR p.id = 2)) c ON c.n = 0", fake{columns: id}, "q.sql:3: Q: count(...) is computed from rows"},
		{"column of a type with the name of a function", "many", "SELECT u.id FROM users u JOIN (SELECT p.count AS n FROM people p WHERE (\n@opt A\np.id = 1\n@opt B\nOR p.id = 2)) c ON c.n = 0", fake{columns: id}, "count(...) is computed from rows"},
		{"name of a table outside", "many", one + "\nAND id IN (SELECT note FROM users)", fake{params: orgs, columns: id}, "q.sql:4: Q: note can be a column of docs"},
		{"table of the catalog of the database", "many", one + "\nAND id IN (SELECT note FROM pg_class)", fake{params: orgs, columns: id}, "q.sql:4: Q: note can be a column of docs"},
		{"table that nothing connects", "many", one + "\nAND EXISTS (SELECT 1 FROM users u)", fake{params: orgs, columns: id}, "q.sql:4: Q: nothing connects"},
		{"combination", "many", one + "\n@opt A\nAND id = 1\n@opt B\nAND id = 2", fake{params: orgs, columns: id, describe: func(sql string) (*Desc, error) {
			if strings.Contains(sql, "id = 2") && !strings.Contains(sql, "id = 1") {
				return nil, bad
			}
			return nil, nil
		}}, "invalid with B: syntax error\n  SELECT id FROM docs"},
		{"nothing selected", "many", one + "\n@opt A\nAND id = 1", fake{params: orgs, columns: id, describe: func(sql string) (*Desc, error) {
			if !strings.Contains(sql, "id = 1") {
				return nil, bad
			}
			return nil, nil
		}}, "invalid with nothing selected: "},
		{"sort key", "many", one + "\n@opt A\nAND id = 1\nORDER BY\n@sort B\nid,\n@sort C\norg", fake{params: orgs, columns: id, describe: failOn("org DESC")}, "invalid with sort by C: "},
		{"sort keys together", "many", one + "\n@opt A\nAND id = 1\nORDER BY\n@sort B\nid,\n@sort C\norg", fake{params: orgs, columns: id, describe: failOn("= 1\nORDER BY id ASC, org ASC")}, "invalid with A, sort by B, sort by C: "},
		{"type of a value changes", "many", one + "\n@opt A\nAND id = 1", fake{params: orgs, columns: id,
			describe: func(sql string) (*Desc, error) {
				if strings.Contains(sql, "id = 1") {
					return nil, nil
				}
				return &Desc{Params: []schema.Type{small}, Columns: id}, nil
			}}, ":org is bigint in the whole query but integer with nothing selected"},
		{"columns change", "many", one + "\n@opt A\nAND id = 1\nORDER BY\n@sort B\nid", fake{params: orgs, columns: id, describe: differ("DESC", &Desc{Params: orgs[:1]})}, "the result columns change with sort by B"},
		{"two keys in one", "many", one + "\nAND owner = :x\nAND id = :x", fake{params: orgs, columns: id}, "q.sql:5: Q: :x is used as UserID and as DocID"},
	} {
		if _, err := run(t, &c.f, c.kind, c.sql); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestResult(t *testing.T) {
	f := &fake{params: []schema.Type{number, number, number, list, number, text},
		columns: []schema.Column{column("docs", "id", number, true), column("docs", "note", text, false), column("", "n", number, false), column("users", "id", number, true)},
		tables:  []string{"docs", "users", "people"}}
	r, err := run(t, f, "many", `SELECT d.id, d.note, count(*) AS n, u.id FROM docs d LEFT JOIN users u ON u.id = d.owner
WHERE d.org = :org AND d.owner = :a AND d.id = :b AND d.owner = ANY(:c) AND d.id + 1 = :d AND d.note = :e`)
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, v := range r.Values {
		values = append(values, fmt.Sprint(v.Type.DB, " ", v.Type.Array, " ", v.ID, " ", v.Null))
	}
	if got := strings.Join(values, ", "); got != "bigint false OrgID false, bigint false UserID false, bigint false DocID false, "+
		"bigint[] true UserID false, bigint false  false, text false  false" {
		t.Error(got)
	}
	got := ""
	for _, c := range r.Columns {
		got += fmt.Sprintf("%s.%s %t, ", c.Table, c.Name, c.NotNull)
	}
	if got != "docs.id true, docs.note false, .n true, users.id false, " {
		t.Error(got)
	}
	if r.Checked != 1 || !r.Complete || r.Name != "Q" {
		t.Errorf("%+v", r)
	}
}

// TestTenantType checks that a CAST cannot give the tenant another type than that
// of its column.
func TestTenantType(t *testing.T) {
	const sql = "INSERT INTO docs (org) VALUES (CAST(:org AS int))"
	small := schema.Type{DB: "integer", Go: "int32"}
	list := number
	list.Array = true
	for _, p := range []schema.Type{small, list} {
		_, err := run(t, &fake{params: []schema.Type{p}}, "exec", sql)
		if want := ":org is the tenant, but it is " + p.DB + " here, and docs.org is " + number.DB + "; write CAST(:org AS " + number.DB + ")"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
	if _, err := run(t, &fake{params: []schema.Type{number}}, "exec", sql); err != nil {
		t.Error(err)
	}
}

func TestUnconnected(t *testing.T) {
	qs, err := query.Parse("q.sql", "-- name: Q :many\nSELECT u.id FROM users u, people p", query.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Query(context.Background(), &fake{columns: id}, "q.sql", qs[0], Options{Unconnected: true}); err != nil {
		t.Error(err)
	}
}

func TestListedView(t *testing.T) {
	f := &fake{params: []schema.Type{number}, columns: id, tables: []string{"mine"}}
	if _, err := run(t, f, "many", "SELECT id FROM mine WHERE org = :org"); err != nil {
		t.Error(err)
	}
}

func TestValues(t *testing.T) {
	for _, c := range []struct {
		sql, want string
		types     []schema.Type
	}{
		{"INSERT INTO docs (id, org, note, up) VALUES (:a, :b, :c, :d)", "DocID OrgID ? DocID?", []schema.Type{number, number, text, number}},
		{"INSERT INTO docs (note) VALUES (:a), (:a)", "?", []schema.Type{text}},
		{"INSERT INTO docs (org, note) VALUES (:a, :a)", "OrgID", []schema.Type{number}},
		{"INSERT INTO docs (note, org) VALUES (:a, :a)", "OrgID", []schema.Type{number}},
		{"INSERT INTO zz (a) VALUES (:a)", "", []schema.Type{text}},
		{"UPDATE docs SET note = 'x' WHERE org = :a AND size = :a", "OrgID", []schema.Type{number}},
		{"INSERT INTO docs (note) VALUES (upper(:a))", "", []schema.Type{text}},
		{"UPDATE docs SET up = :a WHERE org = :b AND up = :a", "DocID OrgID", []schema.Type{number, number}},
		{"UPDATE docs SET up = :a WHERE org = :b", "DocID? OrgID", []schema.Type{number, number}},
		{"UPDATE docs SET up = :a WHERE org = :b AND id = :c::int", "DocID? OrgID ", []schema.Type{number, number, small}},
		{"UPDATE docs SET note = 'x' WHERE org = :b AND id = ANY(:c)", "OrgID ", []schema.Type{number, number}},
		{"UPDATE docs SET note = 'x' WHERE org = :b AND id = :c", "OrgID ", []schema.Type{number, list}},
	} {
		r, err := run(t, &fake{params: c.types}, "exec", c.sql)
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		var got []string
		for _, v := range r.Values {
			if v.Null {
				v.ID += "?"
			}
			got = append(got, v.ID)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.sql, g, c.want)
		}
	}
}

func TestEveryCombination(t *testing.T) {
	f := &fake{params: []schema.Type{number}, columns: id}
	r, err := run(t, f, "many", `SELECT id FROM docs
@opt J
JOIN users u ON u.id = docs.owner
WHERE docs.org = :org
@opt A
AND u.a
@opt B
AND 1
ORDER BY
@sort X
x,
@sort Y
u.y,
@sort Z
z DESC, id`)
	if err != nil {
		t.Fatal(err)
	}
	const j, w = " JOIN users u ON u.id = docs.owner", " WHERE docs.org = $1"
	want := []string{
		"SELECT id FROM docs JOIN users u ON u.id = docs.owner WHERE docs.org = $1 AND u.a AND 1 ORDER BY x, u.y, z DESC, id",
	}
	for _, s := range []struct{ frags, order string }{{w, "x ASC, z DESC, "}, {j + w, "x ASC, u.y ASC, z DESC, "}, {j + w + " AND u.a", "x ASC, u.y ASC, z DESC, "},
		{w + " AND 1", "x ASC, z DESC, "}, {j + w + " AND 1", "x ASC, u.y ASC, z DESC, "}, {j + w + " AND u.a AND 1", "x ASC, u.y ASC, z DESC, "}} {
		want = append(want, "SELECT id FROM docs"+s.frags+" ORDER BY id", "SELECT id FROM docs"+s.frags+" ORDER BY "+s.order+"id")
	}
	want = append(want, "SELECT id FROM docs"+w+" ORDER BY x ASC, id", "SELECT id FROM docs"+w+" ORDER BY x DESC, id",
		"SELECT id FROM docs"+j+w+" ORDER BY u.y ASC, id", "SELECT id FROM docs"+j+w+" ORDER BY u.y DESC, id",
		"SELECT id FROM docs"+w+" ORDER BY z DESC, id", "SELECT id FROM docs"+w+" ORDER BY z DESC, id")
	for i, s := range f.seen {
		f.seen[i] = strings.ReplaceAll(strings.ReplaceAll(s, " ,", ","), " )", ")")
	}
	slices.Sort(want)
	slices.Sort(f.seen)
	if !slices.Equal(f.seen, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(f.seen, "\n"), strings.Join(want, "\n"))
	}
	if r.Checked != len(want)-1 {
		t.Error(r.Checked)
	}
}

func TestNothingToSet(t *testing.T) {
	f := &fake{params: []schema.Type{number}}
	r, err := run(t, f, "exec", "UPDATE docs SET\n@opt A\nnote = 'x'\nWHERE org = :org")
	if err != nil || r.Checked != 2 || len(f.seen) != 2 {
		t.Error(err, r, f.seen)
	}
}

func TestTooMany(t *testing.T) {
	for _, c := range []struct {
		n       int
		sampled []string
		checked int
	}{{12, nil, 4096}, {12, []string{"Q"}, 4096}, {13, nil, 0}, {13, []string{"Other"}, 0}, {13, []string{"Other", "Q"}, 1 + 1 + 13 + 13 + 13*12/2}} {
		sql := one
		for i := range c.n {
			sql += fmt.Sprintf("\n@opt A%d\nAND id = %d", i, i)
		}
		r, err := run(t, &fake{params: []schema.Type{number}, columns: id, sampled: c.sampled}, "many", sql)
		switch {
		case c.checked == 0:
			if err == nil || !strings.Contains(err.Error(), "more than 4096 combinations") {
				t.Error(err)
			}
		case err != nil:
			t.Error(err)
		case r.Checked != c.checked || r.Complete != (c.n == 12):
			t.Errorf("%d: %d checked, complete: %t", c.n, r.Checked, r.Complete)
		}
	}
}

func TestPairs(t *testing.T) {
	// 1, 3 and 6 stand alone, 2 needs 4, 4 needs 1, 5 is a sort key.
	q := &rt.Query{Frags: []rt.Frag{{}, {}, {Parent: 4}, {}, {Parent: 1}, {Sort: true}, {}}}
	var got []string
	for _, on := range pairs(q) {
		s := ""
		for i, b := range on {
			if b {
				s += fmt.Sprint(i)
			}
		}
		got = append(got, s)
	}
	slices.Sort(got)
	if g := strings.Join(got, ","); g != ",1,1234,12346,124,1246,13,134,1346,136,14,146,16,3,36,6" {
		t.Error(g)
	}
	sets, complete := every(q, 100)
	if len(sets) != 16 || !complete {
		t.Error(len(sets), complete)
	}
	if _, complete := every(q, 15); complete {
		t.Error("16 selections are more than 15")
	}
	if _, complete := every(q, 16); !complete {
		t.Error("16 selections are not more than 16")
	}
}

// untyped is a fake database that knows no types, except those of columns.
type untyped struct{ fake }

func (*untyped) TypeNamed(name string) schema.Type {
	return map[string]schema.Type{"": {}, "integer": number, "small": small, "text": text, "point": point, "boolean": {DB: "bool", Go: "bool"}}[name]
}

func TestInfer(t *testing.T) {
	n := column("", "n", schema.Type{}, false)
	for _, c := range []struct {
		sql     string
		params  int
		columns []schema.Column
		want    string // an error, or the types of values and columns
	}{
		{"SELECT id FROM docs WHERE org = :a", 1, id, "bigint OrgID, -> docs.id bigint true"},
		{"SELECT id FROM docs WHERE org = :a", 2, id, "the database finds 2 values, but sqlopt 1"},
		{"SELECT CAST(id AS integer) AS n FROM users WHERE id = CAST(:a AS small)", 1, []schema.Column{n}, "integer , -> .n bigint false"},
		{"SELECT id FROM docs WHERE org = :a AND note LIKE :b LIMIT :c", 3, id, "bigint OrgID, text , bigint , -> docs.id bigint true"},
		{"SELECT id FROM docs WHERE org = :a AND f(:a) AND f(:b) AND note = :b", 2, id, "bigint OrgID, text , -> docs.id bigint true"},
		{"SELECT id FROM docs\nWHERE org = :a\nAND f(:b)", 2, id, "q.sql:5: Q: cannot tell the type of :b; write CAST(:b AS TEXT)"},
		{"SELECT id FROM docs WHERE org = :a\nAND note = :a", 1, id, "q.sql:4: Q: :a is used as bigint and as text; use two values"},
		{"SELECT id FROM docs WHERE org = :a AND CAST(:b AS point)", 2, id, ":b has type point, which is not supported"},
		{"SELECT id FROM docs WHERE org = :a AND CAST(:b AS other)", 2, id, "cannot tell the type of :b"},
		{"SELECT id + 1 AS n FROM docs WHERE org = :a", 1, []schema.Column{n}, "cannot tell the type of column n; write CAST"},
		{"SELECT CAST(id AS point) AS n FROM docs WHERE org = :a", 1, []schema.Column{n}, "column n has type point"},
		{"SELECT count(*) FROM docs WHERE org = :a", 1, []schema.Column{column("", "count(*)", schema.Type{}, false)}, "column count(*) has no name"},
		{"SELECT count(*) AS größe_2 FROM docs WHERE org = :a", 1, []schema.Column{column("", "größe_2", schema.Type{}, false)}, "bigint OrgID, -> .größe_2 bigint true"},
		{"SELECT count(*) AS \"2 b\" FROM docs WHERE org = :a", 1, []schema.Column{column("", "2 b", schema.Type{}, false)}, "column 2 b has no name"},
		{"SELECT id FROM docs WHERE org = :a", 1, []schema.Column{column("docs", "my id", number, true)}, "bigint OrgID, -> docs.my id bigint true"},
		{"SELECT id FROM users UNION SELECT id FROM docs WHERE org = :a", 1, id, "cannot tell the type of column id"},
		{"SELECT CAST(id AS text) AS id FROM users UNION SELECT CAST(id AS text) FROM docs WHERE org = :a", 1, id, "bigint OrgID, -> .id text false"},
	} {
		f := &untyped{fake{params: make([]schema.Type, c.params), columns: c.columns}}
		f.describe = func(string) (*Desc, error) {
			return &Desc{Params: make([]schema.Type, c.params), Columns: slices.Clone(c.columns)}, nil
		}
		r, err := run(t, f, "many", c.sql)
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			for _, v := range r.Values {
				got += v.Type.DB + " " + v.ID + ", "
			}
			got += "->"
			for _, col := range r.Columns {
				got += fmt.Sprintf(" %s.%s %s %t", col.Table, col.Name, col.Type.DB, col.NotNull)
			}
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, got, c.want)
		}
	}
}

// TestShadowedView checks who decides which views a query reads: the database,
// and for one like SQLite, which can miss a view, the text as well.
func TestShadowedView(t *testing.T) {
	const sql = "WITH recent AS (SELECT id FROM users) SELECT id FROM recent"
	f := fake{columns: id, tables: []string{"users"}}
	if _, err := run(t, &f, "many", sql); err != nil {
		t.Error(err)
	}
	if _, err := run(t, &untyped{f}, "many", sql); err == nil || !strings.Contains(err.Error(), "recent shows rows of docs") {
		t.Errorf("a view in the text was overlooked: %v", err)
	}
}

func TestReplaces(t *testing.T) {
	docs := catalog.Table("docs")
	docs.Replaces = true
	defer func() { docs.Replaces = false }()
	f := fake{columns: id, params: []schema.Type{number}, tables: []string{"docs"}}
	if _, err := run(t, &f, "many", "SELECT id FROM docs WHERE org = :a"); err == nil || !strings.Contains(err.Error(), "docs has ON CONFLICT REPLACE") {
		t.Errorf("a table that deletes conflicting rows was accepted: %v", err)
	}
}

// TestIndex checks what may be written to a full-text index of several tenants.
func TestIndex(t *testing.T) {
	docs := catalog.Table("docs")
	defer func(old schema.Table) { *docs = old }(*docs)
	insert := func(columns string) string {
		return "INSERT INTO docs (" + columns + ") VALUES (:a, 1)"
	}
	for _, c := range []struct{ command, content, sql, want string }{
		{"", "", insert("org, docs"), ""},
		{"docs", "", insert("org, id"), ""},
		{"docs", "", insert("org, docs"), "an INSERT into docs.docs is an order to the index, which is that of all tenants (docs is listed under require)"},
		{"docs", "users", insert("org, id"), "a new row or rowid of docs could be about a row of users of another tenant; write only users"},
		{"docs", "users", "DELETE FROM docs WHERE org = :a", ""},
		{"docs", "users", "UPDATE docs SET id = 1 WHERE org = :a", ""},
		{"docs", "users", "UPDATE docs SET rowid = 1 WHERE org = :a", "a new row or rowid of docs could be about a row of users"},
		{"docs", "users", "UPDATE docs SET _rowid_ = 1 WHERE org = :a", "a new row or rowid of docs could be about a row of users"},
		{"docs", "users", "UPDATE docs SET oid = 1 WHERE org = :a", "a new row or rowid of docs could be about a row of users"},
		{"docs", "", "UPDATE docs SET rowid = 1 WHERE org = :a", ""},
	} {
		docs.Command, docs.Content = c.command, c.content
		f := fake{params: []schema.Type{number}, tables: []string{"docs"}}
		_, err := run(t, &f, "exec", c.sql)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// TestConditions checks that the database confirms where conditions end.
func TestConditions(t *testing.T) {
	for _, bad := range []error{nil, errors.New("syntax error")} {
		f := fake{columns: id, params: []schema.Type{number}, canonical: func(sql string) (string, error) {
			if strings.Contains(sql, "((") && bad == nil {
				return "other", nil
			} else if strings.Contains(sql, "((") {
				return "", bad
			}
			return "", nil
		}}
		if _, err := run(t, &f, "many", "SELECT id FROM docs WHERE org = :a"); err == nil || !strings.Contains(err.Error(), "reads the conditions in another way") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

// TestDocuments checks which values get the Go type of a JSON column.
func TestDocuments(t *testing.T) {
	data := schema.Type{DB: "jsonb", Go: "[]byte", JSON: true}
	plain := schema.Type{DB: "bytea", Go: "[]byte"}
	f := func(params ...schema.Type) *documents {
		return &documents{fake: fake{params: params}, cat: &schema.Catalog{Tables: []schema.Table{{Name: "t", Columns: []schema.Column{
			column("t", "id", text, true), column("t", "a", data, true), column("t", "b", data, false), column("t", "other", data, true), column("t", "free", data, false), column("t", "note", text, false)}}}}}
	}
	for _, c := range []struct {
		sql, want string // the types, or an error
		types     []schema.Type
	}{
		{"INSERT INTO t (id, a, b, other, free) VALUES (:v, :w, :x, :y, :z)", "ID x.A x.A? x.B ?", []schema.Type{text, data, data, data, data}},
		{"INSERT INTO t (a, b) VALUES (:v, :v)", "x.A", []schema.Type{data}},
		{"INSERT INTO t (b) VALUES (:v), (:v)", "x.A?", []schema.Type{data}},
		{"INSERT INTO t (b, free) VALUES (:v, :v)", "x.A?", []schema.Type{data}},
		{"INSERT INTO t (free, b) VALUES (:v, :v)", "x.A?", []schema.Type{data}},
		{"INSERT INTO t (a) VALUES (:v::text::jsonb)", "x.A", []schema.Type{text}},
		{"INSERT INTO t (a) VALUES (:v::int::text::jsonb)", "", []schema.Type{number}},
		{"INSERT INTO t (a) VALUES (f(:v))", "", []schema.Type{data}},
		{"INSERT INTO t (a, free) VALUES (:v, f(:v))", "x.A", []schema.Type{data}},
		{"INSERT INTO t (id, a) VALUES ('', '') ON CONFLICT (id) DO UPDATE SET a = :v, b = :w", "x.A x.A?", []schema.Type{data, data}},
		{"INSERT INTO t (a,\nother) VALUES (:v,\n:v)", "q.sql:5: Q: :v is stored as x.A and as x.B; use two values", []schema.Type{data}},
		{"INSERT INTO t (id, a) VALUES (:v,\n:v)", "q.sql:3: Q: :v is used as ID and as x.A; use two values", []schema.Type{text}},
		{"UPDATE t SET b = :v WHERE id = :w", "x.A? ID", []schema.Type{data, text}},
		{"UPDATE t SET b = :v WHERE id = :w AND b <> :v", "x.A ID", []schema.Type{data, text}},
		// Only what is stored is a whole document for certain.
		{"UPDATE t SET note = '' WHERE id = :v AND a = :w AND a @> :x", "ID  ", []schema.Type{text, data, data}},
		{"UPDATE t SET note = '' WHERE id = :v AND f(:w)", "ID ", []schema.Type{text, plain}},
	} {
		qs, err := query.Parse("q.sql", "\n-- name: Q :exec\n"+c.sql, query.Options{})
		if err != nil {
			t.Fatal(err)
		}
		a := schema.GoType{Import: "x", Name: "A"}
		r, err := Query(context.Background(), f(c.types...), "q.sql", qs[0], Options{Placeholder: "$",
			IDs: schema.IDs{"t.id": "ID"}, Docs: schema.Docs{"t.a": a, "t.b": a, "t.other": {Import: "x", Name: "B"}}})
		var got []string
		if err != nil {
			got = []string{err.Error()}
		} else {
			for _, v := range r.Values {
				g := v.ID + v.Doc.String()
				if v.Null {
					g += "?"
				}
				got = append(got, g)
			}
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %q\nwant %q", c.sql, g, c.want)
		}
	}
}

type documents struct {
	fake
	cat *schema.Catalog
}

func (d *documents) Catalog() *schema.Catalog { return d.cat }

// TestTimes checks columns with times in text, and the hints for types that are not supported.
func TestTimes(t *testing.T) {
	stamp, day := schema.Type{DB: "text", Go: "time.Time", Time: "%Y-%m-%d %H:%M:%f"}, schema.Type{DB: "text", Go: "time.Time", Time: "%Y-%m-%d"}
	old := catalog
	defer func() { catalog = old }()
	odd := point
	odd.Hint = "use two numbers"
	catalog = &schema.Catalog{Tables: []schema.Table{{Name: "events", Columns: []schema.Column{
		column("events", "id", number, true), column("events", "at", stamp, true), column("events", "day", day, true), column("events", "note", text, true), column("events", "place", odd, true)}}}}
	ids := []schema.Column{column("events", "id", number, true)}
	for _, c := range []struct {
		sql     string
		params  int
		columns []schema.Column
		want    string
	}{
		{"SELECT id FROM events WHERE at = :a OR at < :a", 1, ids, ""},
		{"SELECT id FROM events\nWHERE at = :a\nOR day = :a", 1, ids, "q.sql:5: Q: :a is used as a time in the format '%Y-%m-%d %H:%M:%f' and as a time in the format '%Y-%m-%d'; use two values"},
		{"SELECT id FROM events WHERE at = :a OR note = :a", 1, ids, "and as text; use two values"},
		{"SELECT id FROM events WHERE note = :a AND at > coalesce(:a, at)", 1, ids, "a column with times in the format '%Y-%m-%d %H:%M:%f' is compared"},
		{"SELECT id FROM events WHERE at = note", 0, ids, "a column with times in the format '%Y-%m-%d %H:%M:%f' is compared"},
		{"SELECT id FROM events WHERE place = :a", 1, ids, ":a has type point, which is not supported; use two numbers"},
		{"SELECT id FROM events WHERE id = CAST(:a AS point)", 1, ids, "not supported; cast it to another type"},
		{"SELECT place FROM events", 0, []schema.Column{column("events", "place", odd, true)}, "column place has type point, which is not supported; use two numbers"},
		{"SELECT place FROM events", 0, []schema.Column{column("events", "place", point, true)}, "not supported; leave it out or cast it"},
	} {
		f := &untyped{fake{params: make([]schema.Type, c.params), columns: c.columns}}
		if _, err := run(t, f, "many", c.sql); (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.sql, err)
		}
	}
}

// TestThrough checks the messages about tables that are listed under through or
// guarded by the database.
func TestThrough(t *testing.T) {
	old := catalog
	defer func() { catalog = old }()
	files := schema.Table{Name: "files", Columns: []schema.Column{column("files", "id", number, true), column("files", "doc", number, true)}}
	names := schema.Table{Name: "names", View: true, Reads: []string{"files"}}
	replacing := files
	replacing.Replaces = true
	classes := schema.Classes{Through: map[string]schema.Link{"files": {Column: "doc", Parent: "docs", Ref: "id", Key: "docs.id"}}, Guarded: map[string]bool{"docs": true, "part": true}}
	view := func(name string, invoker bool, reads ...string) schema.Table {
		return schema.Table{Name: name, View: true, Invoker: invoker, Reads: reads, Named: reads}
	}
	catalog = &schema.Catalog{Tables: append([]schema.Table{files, names,
		view("direct", true, "docs"), view("owner", false, "docs"), view("nested", true, "direct", "docs"), view("around", true, "owner", "docs"),
		{Name: "part", Below: true, Reads: []string{"docs"}}, {Name: "bare", Below: true, Reads: []string{"docs"}},
		{Name: "above", View: true, Invoker: true, Reads: []string{"bare", "docs"}, Named: []string{"docs"}},
		view("parts", true, "part", "docs"), view("bares", true, "bare", "docs"), view("unknown", true, "gone", "docs"),
	}, old.Tables...)}
	for _, c := range []struct {
		tables []string
		want   string
	}{
		{[]string{"docs"}, ""},
		{[]string{"files"}, "files is used in a way that sqlopt cannot check (it is listed under through)"},
		{[]string{"names"}, "names shows rows of files, which is listed under through; list names under require"},
		{[]string{"direct"}, ""},
		{[]string{"owner"}, "owner shows rows of docs without its row-level security; a view needs security_invoker = true"},
		{[]string{"nested"}, ""},
		{[]string{"around"}, "around shows rows of docs without"},
		{[]string{"part"}, ""},
		{[]string{"bare"}, "bare shows rows of docs without"},
		{[]string{"above"}, ""},
		{[]string{"parts"}, ""},
		{[]string{"bares"}, "bares shows rows of docs without"},
		{[]string{"unknown"}, ""},
		{[]string{"part", "bare"}, "bare shows rows of docs without"},
	} {
		c.want = strings.TrimSpace(c.want)
		_, err := runWith(t, &fake{columns: id, tables: c.tables}, "SELECT id FROM users", classes)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%v: got %v, want %q", c.tables, err, c.want)
		}
	}
	catalog.Tables[0] = replacing
	_, err := runWith(t, &fake{columns: id, tables: []string{"files"}}, "SELECT f.id FROM files f JOIN docs d ON d.id = f.doc", classes)
	if err == nil || !strings.Contains(err.Error(), "files has ON CONFLICT REPLACE in the schema, which can delete rows of others (it is listed under through)") {
		t.Error(err)
	}
	// The new row of an index comes from a parent, so it is about the same tenant.
	index := files
	index.Command, index.Content = "files", "docs"
	catalog.Tables[0] = index
	if _, err := runWith(t, &fake{columns: id, tables: []string{"files"}}, "INSERT INTO files (doc) SELECT d.id FROM docs d RETURNING id", classes); err != nil {
		t.Error(err)
	}
}

func runWith(t *testing.T, f Session, sql string, classes schema.Classes) (*Result, error) {
	t.Helper()
	qs, err := query.Parse("q.sql", "-- name: Q :many\n"+sql, query.Options{Require: classes.Require, Through: classes.Through, Guarded: classes.Guarded})
	if err != nil {
		t.Fatal(err)
	}
	return Query(context.Background(), f, "q.sql", qs[0], Options{Placeholder: "$", Classes: classes})
}

package sqlite

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

const searchable = `CREATE TABLE orgs (id INTEGER PRIMARY KEY);
CREATE TABLE entries (id INTEGER PRIMARY KEY, org_id INTEGER NOT NULL REFERENCES orgs, body TEXT NOT NULL, day TEXT CHECK (day IS strftime('%Y-%m-%d', day))) STRICT;
CREATE VIRTUAL TABLE Entries_FTS USING fts5(Body, org_id UNINDEXED, day UNINDEXED, content='entries', content_rowid='id', tokenize='trigram');
CREATE VIRTUAL TABLE notes USING fts5(title, body, size UNINDEXED);
CREATE VIRTUAL TABLE words USING fts5vocab('entries_fts', 'row');
CREATE VIEW found AS SELECT rowid AS id, body, day FROM entries_fts;
`

// classified checks a query like the command does, with the settings.
func classified(s *session, src string, require, through map[string]string, shared ...string) (*check.Result, error) {
	classes, err := schema.FindClasses(s.cat, require, through, shared)
	if err != nil {
		return nil, err
	}
	ids, err := schema.FindIDs(s.cat, nil)
	if err != nil {
		return nil, err
	}
	qs, err := query.Parse("q.sql", "-- name: Q :"+kind(src)+"\n"+src, query.Options{Lex: Dialect{}.Lex(), Require: classes.Require, Aliases: classes.Aliases, Through: classes.Through, Guarded: classes.Guarded})
	if err != nil {
		return nil, err
	}
	return check.Query(ctx, s, "q.sql", qs[0], check.Options{Placeholder: Dialect{}.Placeholder(), Classes: *classes, IDs: ids})
}

func kind(src string) string {
	if strings.HasPrefix(src, "SELECT") || strings.Contains(src, "RETURNING") {
		return "many"
	}
	return "exec"
}

// types writes the Go types of values -> columns.
func types(r *check.Result) string {
	var out []string
	for _, v := range r.Values {
		out = append(out, v.Type.Go+v.ID)
	}
	out = append(out, "->")
	for _, c := range r.Columns {
		null := "!"
		if !c.NotNull {
			null = ""
		}
		out = append(out, c.Name+" "+c.Type.Go+null)
	}
	return strings.Join(out, " ")
}

func TestFullTextQueries(t *testing.T) {
	s := open(t, searchable)
	for _, c := range []struct{ sql, want string }{ // want is an error, or values -> columns
		{"SELECT f.rowid, f.body, f.org_id, f.day, f.rank FROM entries_fts f WHERE f.entries_fts MATCH :q", "string -> rowid int64! body string org_id int64 day time.Time rank float64"},
		{"SELECT f.rowid, f.title, f.body FROM notes f WHERE notes MATCH :q ORDER BY rank", "string -> rowid int64! title string body string"},
		{"SELECT f.* FROM notes f WHERE f.title MATCH :q AND f.body = :b", "cannot tell the type of column size"},
		{"SELECT CAST(f.size AS INTEGER) AS size FROM notes f", "-> size int64"},
		{"SELECT e.id FROM entries e JOIN entries_fts f ON f.rowid = e.id WHERE entries_fts MATCH :q\nORDER BY\n-- @sort Best\nf.rank", "-> id int64!"},
		{"SELECT e.id, f.rowid FROM entries e LEFT JOIN entries_fts f ON f.rowid = e.id AND entries_fts MATCH :q", "string -> id int64! rowid int64"},
		{"SELECT e.id FROM entries e WHERE e.id IN (SELECT f.rowid FROM entries_fts f WHERE entries_fts MATCH :q) OR e.org_id = :o", "string int64OrgID -> id int64!"},
		{"SELECT f.rowid FROM entries_fts f WHERE f.rowid = :id AND entries_fts MATCH '\"' || replace(CAST(:q AS TEXT), '\"', '\"\"') || '\"'", "int64EntryID string -> rowid int64!"},
		{"SELECT CAST(snippet(entries_fts, 0, '[', ']', '', 9) AS TEXT) AS hit FROM entries_fts WHERE entries_fts MATCH :q", "string -> hit string"},
		{"SELECT f.rowid FROM entries_fts(CAST(:q AS TEXT)) f", "string -> rowid int64!"},
		{"SELECT f.body FROM entries_fts f WHERE f.org_id = :o", "int64OrgID -> body string"},
		{"SELECT i.id FROM found i WHERE i.body = :b", "string -> id int64"},
		// The rowid is that of the innermost table, orgs.
		{"SELECT f.rowid FROM entries_fts f WHERE f.rowid IN (SELECT o.id FROM orgs o WHERE rowid = CAST(:x AS INTEGER))", "int64 -> rowid int64!"},
		{"INSERT INTO notes (rowid, title, body) VALUES (:id, :title, :body)", "int64 string string ->"},
		{"INSERT INTO notes (notes) VALUES ('rebuild')", "->"},
		{"INSERT INTO notes (title) VALUES (:title) RETURNING rowid", "cannot have RETURNING"},
		{"DELETE FROM notes WHERE rowid = :id", "int64 ->"},
		// MATCH where no index can be used fails only when it runs.
		{"SELECT e.id FROM entries e JOIN entries_fts f ON f.rowid = e.id WHERE entries_fts MATCH :q OR e.org_id = :o", "no full-text index"},
		{"SELECT f.rowid FROM entries_fts f WHERE NOT entries_fts MATCH :q", "no full-text index"},
		{"SELECT e.id FROM entries e LEFT JOIN entries_fts f ON f.rowid = e.id WHERE f.body MATCH :q", "no full-text index"},
		{"SELECT e.id FROM entries e WHERE e.body MATCH :q", "no full-text index"},
		{"SELECT e.id FROM entries e JOIN entries_fts f ON f.rowid = e.id WHERE (e.org_id = :o\n-- @opt Text\nOR entries_fts MATCH :q)", "no full-text index"},
		// The data of the index, in the text or behind a view.
		{"SELECT CAST(c0 AS TEXT) AS body FROM notes_content", "notes_content holds the data of a virtual table"},
		{"DELETE FROM Entries_FTS_docsize WHERE id = :id", "entries_fts_docsize holds the data of a virtual table"},
	} {
		want := c.want
		r, err := classified(s, c.sql, nil, nil, "*")
		switch {
		case err != nil:
			if strings.Contains(want, "->") || !strings.Contains(err.Error(), want) {
				t.Errorf("%s\n%v", c.sql, err)
			}
		case !strings.HasSuffix(types(r), want):
			t.Errorf("%s\n got %s\nwant %s", c.sql, types(r), want)
		}
	}
	for ddl, want := range map[string]string{
		"CREATE VIRTUAL TABLE f USING fts5(a); CREATE VIEW v AS SELECT c0 FROM f_content;":      "f_content holds the data",
		"CREATE VIRTUAL TABLE f USING fts5(a, content='lost')":                                  "virtual f: content: no table lost",
		"CREATE TABLE t (b); CREATE VIRTUAL TABLE f USING fts5(a, content='t')":                 "no column t.a",
		"CREATE TABLE t (a); CREATE VIRTUAL TABLE f USING fts5(a, content=t, content_rowid=id)": "content_rowid: no column t.id",
	} {
		if _, err := (Dialect{}).Open(ctx, ddl); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", ddl, err)
		}
	}
}

// TestFullTextViews checks that the columns of a view on an index have types, which
// its model needs.
func TestFullTextViews(t *testing.T) {
	s := open(t, searchable)
	for column, want := range map[string]string{"id": "int64", "body": "string", "day": "time.Time"} {
		if got := s.cat.Column("found", column).Type.Go; got != want {
			t.Errorf("found.%s is %q, want %s", column, got, want)
		}
	}
}

// TestFullTextReturning checks that only an INSERT into the index itself cannot have
// RETURNING, not one that reaches it through a trigger.
func TestFullTextReturning(t *testing.T) {
	s := open(t, `CREATE TABLE a (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT);
CREATE VIRTUAL TABLE f USING fts5(body, content='a', content_rowid='id');
CREATE TRIGGER a_insert AFTER INSERT ON a BEGIN INSERT INTO f (rowid, body) VALUES (new.id, new.body); END;`)
	for sql, ok := range map[string]bool{
		"INSERT INTO a (body) VALUES ('x') RETURNING id":                         true,
		"INSERT INTO sqlite_sequence (name, seq) VALUES ('a', 9) RETURNING name": true, // not in the catalog
		"INSERT INTO f (body) VALUES ('x') RETURNING rowid":                      false,
	} {
		if _, err := s.Describe(ctx, sql); (err == nil) != ok {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

// TestFullTextOptions compares how sqlopt reads the options with what FTS5 does: the text
// that a query finds there tells which table it came from.
func TestFullTextOptions(t *testing.T) {
	for _, c := range []struct {
		args, reads, key string
	}{
		{"a", "", ""},
		{"a, content=''", "", ""},
		{"a, content UNINDEXED", "", ""},
		{"a, content='o', content_rowid='oid'", "o", ""}, // a column, not the row number
		{"a, tokenize = 'porter ascii', content='t', content_rowid='id'", "t", "id"},
		{"a, CONTENT = T, Content_RowID = ID", "t", "id"},
		{`a, content="t"`, "t", "id"},
		{"a, content=[t], content_rowid=rowid", "t", "id"},
		{"a /* , */, cont=`t`, content_=id -- x\n", "t", "id"},
		{"a, c='t', prefix='2 3'", "t", "id"},
		{"a, content='t', content_rowid='n'", "t", ""},
		{"a, content='v', content_rowid='id'", "t v", ""},
		{"a, content='odd '' name'", "odd ' name", ""},
	} {
		t.Run(c.args, func(t *testing.T) { // closes the database, which reserves much memory
			s := open(t, `CREATE TABLE t (id INTEGER PRIMARY KEY, n INT, a TEXT); CREATE VIEW v AS SELECT id, a FROM t; CREATE TABLE "odd ' name" (a TEXT); CREATE TABLE o (id INTEGER PRIMARY KEY, oid INT, a TEXT);
CREATE VIRTUAL TABLE "using" USING "fts5"(`+c.args+`);
CREATE VIEW behind AS SELECT a FROM "using";
INSERT INTO t VALUES (1, 1, 'outside'); INSERT INTO "odd ' name" VALUES ('outside'); INSERT INTO o VALUES (1, 1, 'outside');`)
			f := s.cat.Table("using")
			if got := strings.Join(f.Reads, " "); got != c.reads {
				t.Errorf("%s: reads %q", c.args, got)
			}
			if c.reads != "" {
				if got, want := s.cat.Table("behind").Reads, append(slices.Clone(f.Reads), "using"); len(got) != len(want) {
					t.Errorf("%s: the view reads %q", c.args, got)
				}
			}
			key := ""
			for _, fk := range f.ForeignKeys {
				key += fk.Refs[0]
			}
			if key != c.key || len(f.ForeignKeys) > 0 != (key != "") {
				t.Errorf("%s: the rowid refers to %q", c.args, key)
			}
			rows, err := s.rows(`SELECT a FROM "using"`)
			if outside := err == nil && len(rows) == 1 && rows[0][0] == "outside"; outside != (c.reads != "") {
				t.Errorf("%s: FTS5 finds %q, %v", c.args, rows, err)
			}
		})
	}
}

// TestFullTextTenants makes sure that an index shows and changes only what the
// tenant may see.
func TestFullTextTenants(t *testing.T) {
	s := open(t, searchable)
	org := map[string]string{"entries": "org_id"}
	both := map[string]string{"entries": "org_id", "entries_fts": "org_id"}
	link := map[string]string{"entries_fts": "rowid"}
	rest := []string{"orgs", "notes", "words"}
	for _, c := range []struct {
		sql     string
		require map[string]string
		through map[string]string
		shared  []string
		want    string // "" if it is accepted
	}{
		{"SELECT e.id FROM entries e WHERE e.org_id = :o", org, nil, rest, "table entries_fts is not listed"},
		{"SELECT e.id FROM entries e WHERE e.org_id = :o", org, nil, append(rest, "entries_fts"), "entries_fts.rowid refers to entries, which is not shared"},
		{"SELECT f.body FROM entries_fts f", org, nil, append(rest, "entries_fts", "entries_fts.rowid"), "entries_fts shows rows of entries"},

		{"SELECT e.id, f.body FROM entries e JOIN entries_fts f ON f.rowid = e.id WHERE e.org_id = :o AND entries_fts MATCH :q", org, link, rest, ""},
		{"SELECT f.body FROM entries_fts f WHERE f.rowid IN (SELECT e.id FROM entries e WHERE e.org_id = :o) AND entries_fts MATCH :q", org, link, rest, ""},
		{"SELECT f.body FROM entries_fts f WHERE entries_fts MATCH :q", org, link, rest, "entries_fts"},
		{"SELECT f.body FROM entries_fts f WHERE f.org_id = :o AND entries_fts MATCH :q", org, link, rest, "entries_fts"},
		{"SELECT f.body FROM entries_fts(CAST(:q AS TEXT)) f", org, link, rest, "entries_fts is used in a way"},
		{"SELECT i.body FROM found i", org, link, rest, "found shows rows of"},
		{"SELECT CAST(w.term AS TEXT) AS term FROM words w", org, link, rest, "words shows rows of"},
		{"INSERT INTO entries_fts (rowid, body) VALUES (:id, :body)", org, link, rest, "must come from a row of entries"},
		{"INSERT INTO entries_fts (rowid, body) SELECT e.id, e.body FROM entries e WHERE e.org_id = :o", org, link, rest, ""},
		{"INSERT INTO entries_fts (entries_fts, rowid) SELECT 'delete-all', e.id FROM entries e WHERE e.org_id = :o", org, link, rest, "is an order to the index"},
		{"UPDATE entries_fts SET oid = :id WHERE rowid IN (SELECT e.id FROM entries e WHERE e.org_id = :o)", org, link, rest, "cannot be changed"},

		{"SELECT f.body FROM entries_fts f WHERE f.org_id = :o AND entries_fts MATCH :q", both, nil, rest, ""},
		{"SELECT f.body FROM entries_fts f WHERE entries_fts MATCH :q", both, nil, rest, "entries_fts"},
		{"INSERT INTO entries_fts (rowid, body, org_id) VALUES (:id, :body, :o)", both, nil, rest, "could be about a row of entries"},
		{"UPDATE entries_fts SET rowid = :id, body = :body WHERE org_id = :o", both, nil, rest, "could be about a row of entries"},
		{"UPDATE entries_fts SET body = :body WHERE org_id = :o", both, nil, rest, ""},
		{"INSERT INTO entries_fts (entries_fts) VALUES ('delete-all')", both, nil, rest, "is an order to the index"},
		{"INSERT INTO entries (org_id, body) VALUES (:o, :body)", both, nil, rest, ""},
	} {
		_, err := classified(s, c.sql, c.require, c.through, c.shared...)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s\n%v\nwant %q", c.sql, err, c.want)
		}
	}
}

// TestFullTextSetup checks that only a schema with FTS5 makes the generated code use it.
func TestFullTextSetup(t *testing.T) {
	for ddl, want := range map[string]bool{"CREATE TABLE fts5 (a)": false, "CREATE VIRTUAL TABLE f USING FTS5(a)": true} {
		if got := open(t, ddl).cat.Setup; (got.Code != "") != want || fmt.Sprint(len(got.Imports)) != map[bool]string{true: "2", false: "0"}[want] {
			t.Errorf("%s: %v", ddl, got)
		}
	}
}

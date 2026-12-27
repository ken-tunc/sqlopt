package schema

import (
	"reflect"
	"strings"
	"testing"
)

// classTable has the columns that its foreign keys, written as "column>table.ref",
// and the other words name. A "!" at the end tells that the column refuses NULL.
func classTable(name string, words ...string) Table {
	t := Table{Name: name}
	for _, w := range words {
		column, to, refers := strings.Cut(w, ">")
		column, notNull := strings.CutSuffix(column, "!")
		if refers {
			fk := ForeignKey{}
			for _, r := range strings.Split(to, "+") {
				var ref string
				fk.Table, ref, _ = strings.Cut(r, ".")
				fk.Refs = append(fk.Refs, ref)
			}
			fk.Columns = strings.Split(column, "+")
			t.ForeignKeys = append(t.ForeignKeys, fk)
		}
		for _, c := range strings.Split(column, "+") {
			t.Columns = append(t.Columns, Column{Table: name, Name: c, NotNull: notNull})
		}
	}
	return t
}

// TestTenantAliases finds the names that SQLite adds to an INTEGER PRIMARY KEY.
func TestTenantAliases(t *testing.T) {
	orgs := classTable("orgs", "id!", "oid")
	orgs.Numbered = "id"
	docs := classTable("docs", "id!", "org!")
	docs.Numbered = "id"
	got, err := FindClasses(&Catalog{Tables: []Table{orgs, docs}}, map[string]string{"orgs": "id", "docs": "org"}, nil, nil)
	if want := map[string][]string{"orgs": {"rowid", "_rowid_"}}; err != nil || !reflect.DeepEqual(got.Aliases, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
}

func TestClasses(t *testing.T) {
	type names = map[string]string
	docs := classTable("docs", "id!", "org!", "owner!>users.id")
	users := classTable("users", "id!")
	files := classTable("files", "id!", "doc!>docs.id", "by>users.id")
	guarded := docs
	guarded.Guarded, guarded.Path = true, "docs"
	open := docs
	open.Open = true
	view := classTable("recent", "id")
	view.View = true
	part := classTable("docs_1", "id!", "org!")
	part.Below = true
	numbered := classTable("details", "doc!>docs.id", "rowid")
	numbered.Numbered = "doc"
	part.Partition, part.Reads = true, []string{"docs"}
	above := classTable("events", "id!")
	above.Reads = []string{"docs"}
	heir := func(name string, partition bool, reads ...string) Table {
		t := classTable(name, "id!", "org!")
		t.Below, t.Partition, t.Reads = true, partition, reads
		return t
	}
	link := func(column, parent, ref, key string, refuses bool) Link {
		return Link{Column: column, Parent: parent, Ref: ref, Key: key, Refuses: refuses}
	}

	for _, c := range []struct {
		name             string
		tables           []Table
		require, through names
		shared           []string
		want             any // the links, or a part of the error
	}{
		{"complete", []Table{docs, users, files}, names{"docs": "org"}, names{"files": "doc"}, []string{"users"}, map[string]Link{"files": link("doc", "docs", "id", "docs.id", true)}},
		{"views and partitions need no entry", []Table{docs, users, view, part}, names{"docs": "org"}, nil, []string{"users"}, map[string]Link{}},
		{"partition of a shared table", []Table{users, heir("users_1", true, "users")}, nil, nil, []string{"users"}, map[string]Link{}},
		{"heir of a table with a tenant", []Table{docs, users, heir("drafts", false, "docs")}, names{"docs": "org"}, nil, []string{"users"}, map[string]Link{}},
		{"heir of a shared table", []Table{users, heir("drafts", false, "users")}, nil, nil, []string{"users"}, "table drafts is not listed under require, through or shared"},
		{"nothing", []Table{docs, users}, nil, nil, nil, "table docs is not listed under require, through or shared\ntable users is not listed under require, through or shared"},
		{"same column", []Table{docs, users, classTable("notes", "id", "org")}, names{"docs": "org"}, nil, []string{"users"}, "table notes is not listed under require, through or shared; it has a column org, like docs"},
		{"child", []Table{docs, users, files}, names{"docs": "org"}, nil, []string{"users"}, "table files is not listed under require, through or shared; doc refers to docs"},
		{"child of a child", []Table{docs, files, users, classTable("pages", "file>files.id")}, names{"docs": "org"}, names{"files": "doc"}, []string{"users"}, "pages is not listed under require, through or shared; file refers to files"},
		{"key of a shared table", []Table{users, classTable("logins", "user>users.id")}, nil, nil, []string{"users"}, "table logins is not listed under require, through or shared"},
		{"unknown tables", []Table{users}, names{"a": "x"}, names{"b": "x"}, []string{"users", "c"}, "require: no table a in the schema\nthrough: no table b in the schema\nshared: no table c in the schema"},
		{"twice", []Table{docs, users}, names{"docs": "org"}, nil, []string{"docs", "users"}, "docs is listed under require and under shared"},

		{"no tenants", []Table{docs, users}, nil, nil, []string{"*"}, map[string]Link{}},
		{"no tenants but require", []Table{docs, users}, names{"docs": "org"}, nil, []string{"*"}, "nothing else can be listed"},
		{"no tenants but through", []Table{docs, users, files}, nil, names{"files": "doc"}, []string{"*"}, "nothing else can be listed"},
		{"no tenants but a table", []Table{docs, users}, nil, nil, []string{"users", "*"}, "nothing else can be listed"},
		{"no tenants but row-level security", []Table{guarded, users}, nil, nil, []string{"*"}, "but docs has row-level security"},

		{"key of the parent as tenant", []Table{docs, users, files}, names{"docs": "org", "files": "doc"}, nil, []string{"users"}, "require: files.doc refers to docs, so its value does not tell the tenant; list files under through, or docs under require if docs.id is the tenant"},
		{"key of a guarded parent as tenant", []Table{guarded, users, files}, names{"files": "doc"}, nil, []string{"users"}, "require: files.doc refers to docs"},
		{"key of the tenant", []Table{classTable("orgs", "id"), classTable("docs", "org>orgs.id")}, names{"docs": "org", "orgs": "id"}, nil, nil, map[string]Link{}},
		{"key of a shared table as tenant", []Table{users, classTable("notes", "user>users.id")}, names{"notes": "user"}, nil, []string{"users"}, map[string]Link{}},
		{"key of the table itself as tenant", []Table{classTable("orgs", "id", "root>orgs.id")}, names{"orgs": "root"}, nil, nil, map[string]Link{}},
		{"another key next to the tenant", []Table{docs, users, classTable("notes", "org", "doc>docs.id", "org+doc>docs.org+docs.id")}, names{"docs": "org", "notes": "org"}, nil, []string{"users"}, map[string]Link{}},

		{"through a column that is not there", []Table{docs, users, files}, names{"docs": "org"}, names{"files": "x"}, []string{"users"}, "through: no column files.x"},
		{"through a shared table", []Table{docs, users, files}, names{"docs": "org"}, names{"files": "by"}, []string{"users"}, "through: files.by has no foreign key of its own"},
		{"through a part of a key", []Table{docs, users, classTable("notes", "org+doc>docs.org+docs.id")}, names{"docs": "org"}, names{"notes": "doc"}, []string{"users"}, "through: notes.doc has no foreign key of its own"},
		{"through itself", []Table{classTable("notes", "id", "up>notes.id")}, nil, names{"notes": "up"}, nil, "through: notes.up has no foreign key of its own"},
		{"through two parents", []Table{docs, users, classTable("others", "id", "org"), classTable("notes", "x>docs.id", "x>others.id")}, names{"docs": "org", "others": "org"}, names{"notes": "x"}, []string{"users"}, "through: notes.x refers to docs and to others"},
		{"through a parent twice", []Table{docs, users, classTable("notes", "x>docs.id", "x>docs.id")}, names{"docs": "org"}, names{"notes": "x"}, []string{"users"}, map[string]Link{"notes": link("x", "docs", "id", "docs.id", false)}},
		{"through one of two parents", []Table{docs, users, classTable("notes", "x>users.id", "x>docs.id")}, names{"docs": "org"}, names{"notes": "x"}, []string{"users"}, map[string]Link{"notes": link("x", "docs", "id", "docs.id", false)}},
		{"in a circle", []Table{classTable("a", "id", "b>b.id"), classTable("b", "id", "a>a.id")}, nil, names{"a": "b", "b": "a"}, nil, "through: a leads back to itself"},
		{"in a circle of equal keys", []Table{classTable("a", "x>b.x"), classTable("b", "x>a.x")}, nil, names{"a": "x", "b": "x"}, nil, "through: b leads back to itself"},
		{"two steps", []Table{docs, users, files, classTable("pages", "file!>files.id")}, names{"docs": "org"}, names{"files": "doc", "pages": "file"}, []string{"users"},
			map[string]Link{"files": link("doc", "docs", "id", "docs.id", true), "pages": link("file", "files", "id", "files.id", true)}},
		{"the same key in two steps", []Table{docs, users, classTable("details", "doc!>docs.id"), classTable("pages", "doc>details.doc")}, names{"docs": "org"}, names{"details": "doc", "pages": "doc"}, []string{"users"},
			map[string]Link{"details": link("doc", "docs", "id", "docs.id", true), "pages": link("doc", "details", "doc", "docs.id", false)}},
		{"another key, then the same", []Table{docs, users, classTable("details", "doc!>docs.id"), classTable("pages", "id", "doc>details.doc"), classTable("lines", "page>pages.id")}, names{"docs": "org"}, names{"details": "doc", "pages": "doc", "lines": "page"}, []string{"users"},
			map[string]Link{"details": link("doc", "docs", "id", "docs.id", true), "pages": link("doc", "details", "doc", "docs.id", false), "lines": link("page", "pages", "id", "pages.id", false)}},
		{"a new number instead of NULL", []Table{docs, users, numbered}, names{"docs": "org"}, names{"details": "doc"}, []string{"users"}, map[string]Link{"details": {Column: "doc", Parent: "docs", Ref: "id", Key: "docs.id", Aliases: []string{"_rowid_", "oid"}}}},

		{"shared child", []Table{docs, users, files}, names{"docs": "org"}, nil, []string{"users", "files"}, "shared: files.doc refers to docs, which is not shared; list files under through, or files.doc under shared too"},
		{"shared child that is meant", []Table{docs, users, files}, names{"docs": "org"}, nil, []string{"users", "files", "files.doc"}, map[string]Link{}},
		{"shared child with two keys in one column", []Table{docs, users, classTable("notes", "x>docs.id", "x>docs.id")}, names{"docs": "org"}, nil, []string{"users", "notes", "notes.x"}, map[string]Link{}},
		{"shared child of a partition", []Table{docs, users, part, classTable("notes", "x>docs_1.id")}, names{"docs": "org"}, nil, []string{"users", "notes"}, "shared: notes.x refers to docs_1, which is not shared"},
		{"shared child of a table that does not exist", []Table{users, classTable("notes", "x>gone.id")}, nil, nil, []string{"users", "notes"}, map[string]Link{}},
		{"shared child of a table with a partition of its own", []Table{docs, users, above, classTable("notes", "x>events.id")}, names{"docs": "org"}, nil, []string{"users", "notes", "events"}, map[string]Link{}},
		{"key of a partition as tenant", []Table{docs, users, part, classTable("notes", "x>docs_1.id")}, names{"docs": "org", "notes": "x"}, nil, []string{"users"}, "require: notes.x refers to docs_1, so its value does not tell the tenant"},
		{"tenant of a partition", []Table{docs, users, part, classTable("notes", "x>docs_1.org")}, names{"docs": "org", "notes": "x"}, nil, []string{"users"}, map[string]Link{}},
		{"shared child of two columns", []Table{docs, users, classTable("notes", "org+doc>docs.org+docs.id")}, names{"docs": "org"}, nil, []string{"users", "notes"}, "shared: notes.org, doc refers to docs"},
		{"shared child of two columns that is meant", []Table{docs, users, classTable("notes", "org+doc>docs.org+docs.id")}, names{"docs": "org"}, nil, []string{"users", "notes", "notes.org, doc"}, map[string]Link{}},
		{"shared column without its table", []Table{docs, users, files}, names{"docs": "org"}, names{"files": "doc"}, []string{"users", "files.doc"}, "shared: files.doc is a column, list files too"},
		{"shared column without a key", []Table{docs, users}, names{"docs": "org"}, nil, []string{"users", "users.id"}, "shared: users.id is no foreign key; remove it"},

		{"row-level security", []Table{guarded, users}, nil, nil, []string{"users"}, map[string]Link{}},
		{"row-level security without effect", []Table{open, users}, nil, nil, []string{"users"}, "docs is not listed under require, through or shared; its row-level security does not count"},
		{"child of a guarded table", []Table{guarded, users, files}, nil, names{"files": "doc"}, []string{"users"}, map[string]Link{"files": link("doc", "docs", "id", "docs.id", true)}},
		{"forgotten child of a guarded table", []Table{guarded, users, files}, nil, nil, []string{"users"}, "files is not listed under require, through or shared; doc refers to docs"},
		{"shared child of a guarded table", []Table{guarded, users, files}, nil, nil, []string{"users", "files"}, "shared: files.doc refers to docs"},
	} {
		got, err := FindClasses(&Catalog{Tables: c.tables}, c.require, c.through, c.shared)
		if want, ok := c.want.(string); ok {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got %v, want %q", c.name, err, want)
			}
		} else if err != nil || !reflect.DeepEqual(got.Through, c.want) {
			t.Errorf("%s: got %v, %v, want %v", c.name, got, err, c.want)
		} else if got.Guarded["docs"] != (c.tables[0].Guarded && c.require["docs"] == "") {
			t.Errorf("%s: guarded %v", c.name, got.Guarded)
		}
	}

	// A table that is listed does not rely on its policies.
	got, err := FindClasses(&Catalog{Tables: []Table{guarded, users}}, names{"docs": "org"}, nil, []string{"users"})
	if err != nil || len(got.Guarded) != 0 {
		t.Error(got, err)
	}
}

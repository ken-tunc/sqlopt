package schema

import (
	"fmt"
	"strings"
	"testing"
)

func TestFindDocs(t *testing.T) {
	docs := table("docs", "id string, meta json, title string")
	docs.Columns[0].Type.JSON, docs.Columns[1].Type.JSON = true, true // as TEXT in SQLite
	for _, c := range []struct{ column, typ, want string }{
		{"docs.meta", "example.com/app/v2.Meta", "map[docs.meta:example.com/app/v2.Meta]"},
		{"docs.meta", "gopkg.in/x.v3.Y", "map[docs.meta:gopkg.in/x.v3.Y]"},
		{"docs.meta", "a.B", "map[docs.meta:a.B]"},
		{"docs.x", "a.B", `json: no column "docs.x"`},
		{"meta", "a.B", `json: no column "meta"`},
		{"docs.title", "a.B", "json: docs.title is string, which is not a type for JSON"},
		{"docs.id", "a.B", "json: docs.id is a key with the type DocID"},
		{"docs.meta", "Meta", `json: "Meta" for docs.meta is not an exported Go type`},
		{"docs.meta", ".Meta", "is not an exported Go type"},
		{"docs.meta", "a.meta", "is not an exported Go type"},
		{"docs.meta", "a.B[int]", "is not an exported Go type"},
		{"docs.meta", "a.", "is not an exported Go type"},
		{"docs.meta", "", "is not an exported Go type"},
	} {
		docs, err := FindDocs(&Catalog{Tables: []Table{docs}}, IDs{"docs.id": "DocID"}, map[string]string{c.column: c.typ})
		got := fmt.Sprint(docs)
		if err != nil {
			got = err.Error()
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) {
			t.Errorf("%s: %s\ngot  %s\nwant %s", c.column, c.typ, got, c.want)
		}
	}
	if (GoType{}).String() != "" {
		t.Error("no type has a name")
	}
}

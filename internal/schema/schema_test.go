package schema

import (
	"fmt"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for in, want := range map[string]string{
		"org_id": "OrgID", "documents": "Documents", "api_url_x": "APIURLX", "Id": "ID", "camelCase": "CamelCase",
		"a b-c.d": "ABCD", "über": "Über", "日本": "X日本", "2fa": "X2fa", "": "X", "%": "X", "a1_b": "A1B", "ids": "Ids",
		"html_http_ip_json_sql_uuid": "HTMLHTTPIPJSONSQLUUID",
	} {
		if got := GoName(in); got != want {
			t.Errorf("GoName(%q) = %s, want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"documents": "document", "companies": "company", "classes": "class", "boxes": "box", "branches": "branch",
		"dishes": "dish", "address": "address", "status": "status", "analysis": "analysis", "sheep": "sheep", "houses": "house",
		"entries_fts": "entries_fts", "gifts": "gift",
	} {
		if got := Singular(in); got != want {
			t.Errorf("Singular(%q) = %s, want %s", in, got, want)
		}
	}
}

// table makes a table from "column type" pairs. The first column is the key.
func table(name string, cols string, fks ...string) Table {
	t := Table{Name: name}
	for _, c := range strings.Split(cols, ", ") {
		n, typ, _ := strings.Cut(c, " ")
		t.Columns = append(t.Columns, Column{Table: name, Name: n, Type: Type{DB: typ, Go: typ}})
	}
	t.PrimaryKey = []string{t.Columns[0].Name}
	for _, fk := range fks { // a,b>table.c,d
		from, to, _ := strings.Cut(fk, ">")
		ref, cols, _ := strings.Cut(to, ".")
		t.ForeignKeys = append(t.ForeignKeys, ForeignKey{strings.Split(from, ","), ref, strings.Split(cols, ",")})
	}
	return t
}

func TestFindIDs(t *testing.T) {
	pair := table("pairs", "a int64, b string", "a>docs.id")
	pair.PrimaryKey = []string{"a", "b"}
	alone := table("alone", "a int64, b int64")
	alone.PrimaryKey = []string{"a", "b"}
	keyless := table("loose", "x int64")
	keyless.PrimaryKey = nil
	enum := table("moods", "mood string")
	enum.Columns[0].Type.Enum = "mood"
	array := table("lists", "list int64")
	array.Columns[0].Type.Array = true
	docs := table("docs", "id int64, owner int64, title string")
	for _, c := range []struct {
		name   string
		tables []Table
		named  map[string]string
		want   string // or the error
	}{
		{"keys", []Table{docs, table("users", "user_id string"), table("countries", "code string"), table("logs", "at time.Time")}, nil,
			"map[countries.code:CountryCode docs.id:DocID users.user_id:UserID]"},
		{"uuid", []Table{table("a", "id uuid.UUID")}, nil, "map[a.id:AID]"},
		{"numbers", []Table{table("a", "id int16"), table("b", "id int32")}, nil, "map[a.id:AID b.id:BID]"},
		{"other types", []Table{enum, array, table("c", "id bool")}, nil, "map[]"},
		{"composite", []Table{docs, pair}, nil, "map[docs.id:DocID pairs.a:DocID]"},
		{"composite without foreign keys", []Table{alone}, nil, "map[]"},
		{"no key", []Table{keyless}, nil, "map[]"},
		{"one refers to no key", []Table{docs, keyless, table("a", "id int64, d int64", "d>docs.id", "d>loose.x")}, nil, "map[a.d:DocID a.id:AID docs.id:DocID]"},
		{"foreign key", []Table{table("a", "id int64, doc int64, x int64", "doc>docs.id"), docs}, nil, "map[a.doc:DocID a.id:AID docs.id:DocID]"},
		{"second foreign key", []Table{table("a", "id int64, x int64, doc int64", "x>docs.owner", "doc>docs.id"), docs}, nil, "map[a.doc:DocID a.id:AID docs.id:DocID]"},
		{"no key, then one", []Table{docs, keyless, table("a", "id int64, d int64", "d>loose.x", "d>docs.id")}, nil, "map[a.d:DocID a.id:AID docs.id:DocID]"},
		{"key that refers", []Table{table("extras", "id int64", "id>docs.id"), docs}, nil, "map[docs.id:DocID extras.id:DocID]"},
		{"chain", []Table{table("a", "x int64, y int64", "y>extras.id"), table("extras", "id int64", "id>docs.id"), docs}, nil,
			"map[a.x:AX a.y:DocID docs.id:DocID extras.id:DocID]"},
		{"composite foreign key", []Table{table("a", "id int64, u string, v int64", "v,u>pairs.a,b"), pair, docs}, nil,
			"map[a.id:AID a.v:DocID docs.id:DocID pairs.a:DocID]"},
		{"to itself", []Table{table("nodes", "id int64, up int64", "up>nodes.id")}, nil, "map[nodes.id:NodeID nodes.up:NodeID]"},
		{"circle", []Table{table("a", "id int64", "id>b.id"), table("b", "id int64", "id>a.id")}, nil, "map[a.id:BID b.id:BID]"},
		{"unknown table", []Table{table("a", "id int64, b int64", "b>zz.id")}, nil, "map[a.id:AID]"},
		{"named", []Table{docs}, map[string]string{"docs.owner": "UserID"}, "map[docs.id:DocID docs.owner:UserID]"},
		{"named key", []Table{docs, table("a", "id int64, d int64", "d>docs.id")}, map[string]string{"docs.id": "Doc", "a.id": "Key"}, "map[a.d:Doc a.id:Key docs.id:Doc]"},
		{"two agree", []Table{docs, table("a", "id int64, d int64", "d>docs.id", "d>docs.id")}, nil, "map[a.d:DocID a.id:AID docs.id:DocID]"},
		{"two differ", []Table{docs, table("b", "id int64"), table("a", "id int64, d int64", "d>docs.id", "d>b.id")}, nil, "a.d refers to docs and to b"},
		{"two differ behind another", []Table{docs, table("b", "id int64"), table("z", "id int64", "id>a.d"), table("a", "id int64, d int64", "d>docs.id", "d>b.id")}, nil, "a.d refers to docs and to b"},
		{"two differ, named", []Table{docs, table("b", "id int64"), table("a", "id int64, d int64", "d>docs.id", "d>b.id")}, map[string]string{"a.d": "BID"},
			"map[a.d:BID a.id:AID b.id:BID docs.id:DocID]"},
		{"one name for two keys", []Table{table("orders", "item_id int64"), table("order_items", "id int64")}, nil, "orders.item_id and order_items.id would both be OrderItemID"},
		{"one name for two keys, named", []Table{table("orders", "item_id int64"), table("order_items", "id int64")}, map[string]string{"orders.item_id": "OrderItemID"},
			"map[order_items.id:OrderItemID orders.item_id:OrderItemID]"},
		{"no column", []Table{docs}, map[string]string{"docs.x": "X"}, `no column "docs.x"`},
		{"no table", []Table{docs}, map[string]string{"x": "X"}, `no column "x"`},
		{"not a key type", []Table{table("a", "id int64, f float64")}, map[string]string{"a.f": "F"}, "a.f is float64"},
		{"not a Go name", []Table{docs}, map[string]string{"docs.owner": "userID"}, `use "UserID"`},
		{"two Go types behind other columns", []Table{docs, table("a", "id int64, x int64, d int32", "d>docs.id")}, nil, "DocID would be int64 for docs.id and int32 for a.d"},
		{"two Go types", []Table{docs, table("a", "id int64, d int32", "d>docs.id")}, nil, "DocID would be int64 for docs.id and int32 for a.d"},
	} {
		ids, err := FindIDs(&Catalog{Tables: c.tables}, c.named)
		got := fmt.Sprint(map[string]string(ids))
		if err != nil {
			got = err.Error()
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) {
			t.Errorf("%s\ngot  %s\nwant %s", c.name, got, c.want)
		}
	}
}

// TestHidden checks that hidden columns are found, and get types of their own.
func TestHidden(t *testing.T) {
	docs, index := table("docs", "id int64"), table("search", "body string", "rowid>docs.id")
	index.PrimaryKey = nil
	index.Hidden = []Column{{Table: "search", Name: "rank", Type: Type{Go: "float64"}}, {Table: "search", Name: "rowid", Type: Type{Go: "int64"}}}
	c := &Catalog{Tables: []Table{docs, index}}
	if c.Column("search", "rowid") != &c.Tables[1].Hidden[1] || c.Column("search", "body") != &c.Tables[1].Columns[0] || c.Column("search", "x") != nil {
		t.Error("wrong column")
	}
	if got := c.Tables[1].All(); len(got) != 3 || got[0].Name != "body" || got[2].Name != "rowid" {
		t.Errorf("all columns are %v", got)
	}
	ids, err := FindIDs(c, nil)
	if got := fmt.Sprint(map[string]string(ids)); err != nil || got != "map[docs.id:DocID search.rowid:DocID]" {
		t.Errorf("%s %v", got, err)
	}
	index.Hidden[1].Type.Go = "int32"
	if _, err := FindIDs(c, nil); err == nil || !strings.Contains(err.Error(), "DocID would be int64 for docs.id and int32 for search.rowid") {
		t.Error(err)
	}
}

// TestContent checks that the columns of a full-text index have the types of those
// that they are about.
func TestContent(t *testing.T) {
	orgs, docs := table("orgs", "id int64"), table("docs", "id int64, org int64, rank int64, up int64", "org>orgs.id", "rank>orgs.id")
	index := table("a_search", "org int64, up int64")
	index.PrimaryKey, index.Content = nil, "docs"
	index.Hidden = []Column{{Table: "a_search", Name: "rank", Type: Type{Go: "float64"}}}
	c := &Catalog{Tables: []Table{index, docs, orgs}}
	ids, err := FindIDs(c, nil)
	if got, want := fmt.Sprint(map[string]string(ids)), "map[a_search.org:OrgID docs.id:DocID docs.org:OrgID docs.rank:OrgID orgs.id:OrgID]"; err != nil || got != want {
		t.Errorf("%s %v", got, err)
	}
	c.Tables[1].ForeignKeys = append(c.Tables[1].ForeignKeys, ForeignKey{Columns: []string{"org"}, Table: "docs", Refs: []string{"id"}})
	if _, err := FindIDs(c, nil); err == nil || !strings.Contains(err.Error(), "docs.org refers to orgs and to docs") {
		t.Error(err)
	}
}

func TestLookup(t *testing.T) {
	c := &Catalog{Tables: []Table{table("a", "id int64"), table("b", "id int64, x string")}}
	if c.Table("b") != &c.Tables[1] || c.Table("c") != nil || c.Column("b", "x") != &c.Tables[1].Columns[1] || c.Column("b", "y") != nil || c.Column("c", "x") != nil {
		t.Error("wrong table or column")
	}
}

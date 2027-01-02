package gen

import (
	"flag"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

var update = flag.Bool("update", false, "write testdata/golden")

var (
	number = schema.Type{DB: "bigint", Go: "int64"}
	text   = schema.Type{DB: "text", Go: "string"}
	stamp  = schema.Type{DB: "timestamp", Go: "time.Time"}
	data   = schema.Type{DB: "json", Go: "[]byte"}
	mood   = schema.Type{DB: "mood", Go: "string", Enum: "mood"}
)

func array(t schema.Type) schema.Type { t.Array = true; t.DB += "[]"; return t }

func table(name string, cols ...schema.Column) schema.Table {
	for i := range cols {
		cols[i].Table = name
	}
	return schema.Table{Name: name, Columns: cols}
}

func col(name string, t schema.Type) schema.Column {
	return schema.Column{Name: name, Type: t, NotNull: true}
}

func null(name string, t schema.Type) schema.Column { return schema.Column{Name: name, Type: t} }

func catalog() *schema.Catalog {
	return &schema.Catalog{
		Enums: []schema.Enum{{Name: "mood", Values: []string{"sad", `so "so"`}}},
		Tables: []schema.Table{
			table("docs", col("id", number), col("org_id", number), null("up_id", number), col("title", text), null("due_at", stamp),
				col("mood", mood), null("last_mood", mood), null("moods", array(mood)), col("tags", array(text)), null("data", data), null("place", schema.Type{DB: "point"})),
			table("notes", col("doc_id", number), col("body", text)),
		},
	}
}

var ids = schema.IDs{"docs.id": "DocID", "docs.org_id": "OrgID", "docs.up_id": "DocID", "notes.doc_id": "DocID"}

// results reads queries as package check would return them. types are those of
// the values, in order.
func results(t *testing.T, sql string, cols map[string][]schema.Column, types map[string]check.Value) []*check.Result {
	t.Helper()
	return resultsWith(t, query.Options{}, sql, cols, types)
}

func resultsWith(t *testing.T, o query.Options, sql string, cols map[string][]schema.Column, types map[string]check.Value) []*check.Result {
	t.Helper()
	qs, err := query.Parse("db/docs.sql", sql, o)
	if err != nil {
		t.Fatal(err)
	}
	var out []*check.Result
	for _, q := range qs {
		r := &check.Result{Query: q, Columns: cols[q.Name]}
		for _, p := range q.Params {
			v, ok := types[p]
			if !ok {
				v = check.Value{Type: number}
			}
			r.Values = append(r.Values, v)
		}
		out = append(out, r)
	}
	return out
}

func input(files ...File) Input {
	return Input{Package: "gen", Import: "example.com/app/gen", Driver: "pgx", DriverPkg: "embed", Placeholder: "$", Catalog: catalog(), IDs: ids, Files: files, TxOptions: []check.TxOption{
		{Name: "ReadOnly", Value: "ReadOnly: true", Doc: "ReadOnly is one\nof two."},
		{Name: "Serializable", Value: "Isolation: sql.LevelSerializable", Doc: "Serializable is the other."},
	}}
}

const queries = `
-- name: Search :many
SELECT * FROM notes n
-- @opt InDoc
JOIN docs d ON d.id = n.doc_id AND d.id = :doc_id
WHERE n.body = :body
  -- @opt Tagged
  AND d.tags = :tags
  -- @opt Pinned
  AND EXISTS (SELECT 1 FROM pins p WHERE p.doc_id = d.id
    -- @opt PinnedSince
    AND p.at BETWEEN :since AND :until)
  AND (
    -- @opt Mine
    n.owner = :q
    -- @opt Nobody
    OR n.owner IS NULL
  )
ORDER BY
  -- @sort Body
  n.body,
  -- @sort Latest
  n.at DESC NULLS LAST,
  -- @sort Due
  d.due_at NULLS FIRST,
  -- @sort Title
  d.title ASC,
  n.id;

-- name: Get :one
SELECT d.id, NULL AS "last", now() AS at, d.moods, d.data, d.mood FROM docs d WHERE d.id = :id AND :rt AND :type AND :S AND :s AND :queryGet;

-- name: Update :exec
UPDATE docs SET
  -- @opt Title
  title = :title,
  -- @opt Rest
  due_at = :due_at, last_mood = :last_mood, moods = :moods, data = :data, tags = :tags, mood = :mood
WHERE id = :id;

-- name: Copy :exec
INSERT INTO notes (body)
SELECT d.title FROM docs d WHERE
  -- @opt Titled
  d.title = :title
  -- @opt Untagged
  AND d.tags IS NULL
UNION ALL
SELECT n.body FROM notes n WHERE
  -- @opt Written
  n.body = :body;
`

var (
	resultColumns = map[string][]schema.Column{
		"Search": {{Table: "notes", Name: "doc_id", Type: schema.Type{DB: "domain", Go: "int64"}, NotNull: true}, catalog().Tables[1].Columns[1]},
		"Short":  catalog().Tables[1].Columns[1:],
		"Get": {{Table: "docs", Name: "id", Type: number}, {Name: "last", Type: text}, {Name: "at", Type: stamp, NotNull: true},
			{Table: "docs", Name: "moods", Type: array(mood)}, {Table: "docs", Name: "data", Type: data, NotNull: true}, {Table: "docs", Name: "mood", Type: mood, NotNull: true}},
	}
	valueTypes = map[string]check.Value{
		"doc_id": {Type: number, ID: "DocID"}, "id": {Type: number, ID: "DocID"}, "body": {Type: text}, "tags": {Type: array(text)}, "since": {Type: stamp}, "until": {Type: stamp},
		"title": {Type: text}, "due_at": {Type: stamp, Null: true}, "last_mood": {Type: mood, Null: true}, "moods": {Type: array(mood), Null: true}, "data": {Type: data, Null: true}, "mood": {Type: mood},
	}
)

// files are three .sql files; the last one needs few imports.
func files(t *testing.T) []File {
	return []File{
		{Name: "db/docs.sql", Queries: results(t, queries, resultColumns, valueTypes)}, {Name: "empty.sql"},
		{Name: "short.sql", Queries: results(t, "-- name: Short :many\nSELECT body FROM notes", resultColumns, nil)},
	}
}

func TestGolden(t *testing.T) {
	files, err := Generate(input(files(t)...))
	if err != nil {
		t.Fatal(err)
	}
	const dir = "testdata/golden"
	if *update {
		for name, src := range files {
			if !strings.HasPrefix(name, "internal/") {
				os.MkdirAll(dir, 0o755)
				if err := os.WriteFile(filepath.Join(dir, name+".txt"), src, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	want := []string{"db.go", "docs_sql.go", "internal/rt/array.go", "internal/rt/rt.go", "models.go", "short_sql.go"}
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	for name, src := range files {
		if !strings.HasPrefix(string(src), Header) {
			t.Errorf("%s has no header", name)
		}
		if strings.HasPrefix(name, "internal/") {
			original, err := os.ReadFile("../" + strings.TrimPrefix(name, "internal/"))
			if err != nil || Header+string(original) != string(src) {
				t.Errorf("%s is not a copy", name)
			}
			continue
		}
		golden, err := os.ReadFile(filepath.Join(dir, name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(golden) != string(src) {
			t.Errorf("%s differs from testdata/golden; look at the change, then run go test ./internal/gen -update\n%s", name, src)
		}
	}
}

// TestReuse checks what changes if the driver does not keep statements.
func TestReuse(t *testing.T) {
	in := input()
	plain, err1 := Generate(in)
	in.Reuse = true
	reuse, err2 := Generate(in)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	const name = "internal/rt/reuse.go"
	if plain[name] != nil || string(reuse[name]) != Header+string(rt.ReuseSource) {
		t.Errorf("%s is not copied exactly when it is needed", name)
	}
	want := strings.Replace(string(plain["db.go"]), `sql.Open("pgx", dsn)`, `rt.Open("pgx", dsn)`, 1)
	if got := string(reuse["db.go"]); got != want || got == string(plain["db.go"]) {
		t.Errorf("db.go does not open the database with rt.Open:\n%s", got)
	}
}

// TestSetup checks that code which the schema needs is added with its imports, and
// that hidden columns are only in the lists of types.
func TestSetup(t *testing.T) {
	in := input()
	plain, err1 := Generate(in)
	in.Catalog.Setup = schema.Setup{Code: "func init() { expvar.NewInt(html.EscapeString(\"x\")) }", Imports: []string{"expvar", "html"}}
	in.Catalog.Tables[1].Hidden = []schema.Column{{Table: "notes", Name: "rowid", Type: number}}
	in.IDs = maps.Clone(ids)
	in.IDs["notes.rowid"] = "NoteID"
	files, err2 := Generate(in)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	got := string(files["db.go"])
	for _, want := range []string{"\"expvar\"\n", "\"html\"\n", "\n" + in.Catalog.Setup.Code + "\n"} {
		if !strings.Contains(got, want) || strings.Contains(string(plain["db.go"]), want) {
			t.Errorf("%q is not there exactly when it is needed:\n%s", want, got)
		}
	}
	if models := string(files["models.go"]); !strings.Contains(models, "//   - notes.rowid\ntype NoteID int64") || strings.Contains(models, "Rowid") {
		t.Errorf("the hidden column is not only a type:\n%s", models)
	}
}

// TestGuarded checks what changes if tables rely on row-level security.
func TestGuarded(t *testing.T) {
	in := input()
	plain, err1 := Generate(in)
	in.Guarded = []string{"docs", `"App"."Tasks"`}
	guarded, err2 := Generate(in)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	const name = "internal/rt/rowsecurity.go"
	if plain[name] != nil || string(guarded[name]) != Header+string(rt.RowSecuritySource) {
		t.Errorf("%s is not copied exactly when it is needed", name)
	}
	if got := string(guarded["db.go"]); !strings.Contains(got, `}), rt.CheckRowSecurity(ctx, db.pool, []string{"docs", "\"App\".\"Tasks\""}))`) || !strings.Contains(got, "\"errors\"\n") || !strings.Contains(got, "// not subject to the row-level security") {
		t.Errorf("Check does not look at the policies:\n%s", got)
	}
}

// TestTenant checks that queries about a tenant are only there after ForTenant, and
// what they do with it.
func TestTenant(t *testing.T) {
	in := input(File{Name: "q.sql", Queries: resultsWith(t, query.Options{Require: map[string]string{"docs": "org_id"}}, `
-- name: Move :exec
UPDATE docs SET title = :title WHERE id = :id AND org_id = :tenant
  -- @opt In
  AND up_id = :up;
-- name: Remove :exec
DELETE FROM docs WHERE org_id = :tenant AND id = :id;
-- name: Notes :exec
DELETE FROM notes WHERE doc_id = :id;`, nil, map[string]check.Value{"title": {Type: text}, "id": {Type: number, ID: "DocID"}, "up": {Type: number, ID: "DocID"}, "tenant": {Type: number, ID: "OrgID"}})})
	plain, err := Generate(input())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain["db.go"]), "Tenant") {
		t.Error("without tenants there is ForTenant")
	}
	in.Tenant = "OrgID"
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"db.go":    "func (db *DB) ForTenant(tenant OrgID) *TenantDB {",
		"q_sql.go": "func (q *TenantQueries) Remove(id DocID) *RemoveQuery {\n\ts := rt.New(q.db, queryRemove)\n\trt.SetTenant(s, 0, q.tenant)\n\ts.Set(1, id)\n",
	} {
		if !strings.Contains(string(files[name]), want) {
			t.Errorf("no %q in %s:\n%s", want, name, files[name])
		}
	}
	if testing.Short() {
		t.Skip("the rest is slow")
	}
	files["use_test.go"] = []byte(`package gen

import (
	"context"
	"database/sql"
	"slices"
	"testing"
)

type conn struct{ args []any }

func (c *conn) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	c.args = args
	return c, nil
}
func (c *conn) QueryContext(context.Context, string, ...any) (*sql.Rows, error) { return nil, nil }
func (c *conn) LastInsertId() (int64, error) { return 0, nil }
func (c *conn) RowsAffected() (int64, error) { return 1, nil }

func Test(t *testing.T) {
	ctx, c := context.Background(), new(conn)
	db := &DB{Queries: Queries{c}}
	type notes interface{ Notes(DocID) *NotesQuery }
	type move interface{ Move(string, DocID) *MoveQuery }
	type choose interface{ ForTenant(OrgID) *TenantDB }
	for _, x := range []any{db, &Tx{}} {
		if _, ok := x.(move); ok {
			t.Errorf("%T has a query that needs a tenant", x)
		}
		if _, ok := x.(notes); !ok {
			t.Errorf("%T lacks a query that needs none", x)
		}
	}
	tenant := db.ForTenant(7)
	if _, ok := any(tenant).(choose); ok {
		t.Error("one tenant leads to another")
	}
	var _ notes = tenant
	var _ move = new(Tx).ForTenant(7)
	q := tenant.Move("a", 3)
	q.In(4)
	if _, err := q.Exec(ctx); err != nil || !slices.Equal(c.args, []any{"a", DocID(3), OrgID(7), DocID(4)}) {
		t.Error(err, c.args)
	}
	if _, err := (&Tx{Queries{c}}).ForTenant(8).Move("a", 3).Exec(ctx); err != nil || c.args[2] != any(OrgID(8)) {
		t.Error(err, c.args)
	}
	c.args = nil
	for _, none := range []*TenantDB{db.ForTenant(0), {}} {
		if _, err := none.Move("a", 3).Exec(ctx); err == nil || c.args != nil {
			t.Error(err, c.args)
		}
	}
}
`)
	files["../use/use_test.go"] = []byte("package use\n") // so that vet runs the tests
	vet(t, files)
}

// TestCompiles builds the same code. What it does is tested with a real
// database in the module of that database.
func TestCompiles(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	files, err := Generate(input(files(t)...))
	if err != nil {
		t.Fatal(err)
	}
	vet(t, files)
}

// vet compiles the generated files. Others can be next to them.
func vet(t *testing.T, files map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	files["../go.mod"] = []byte("module example.com/app\n\ngo 1.27\n")
	for name, src := range files {
		p := filepath.Join(dir, "gen", name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	command := "vet"
	if files["../use/use_test.go"] != nil {
		command = "test" // vets too
	}
	cmd := exec.Command("go", command, "./...")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// TestUUID checks that a key that is a UUID keeps the methods of uuid.UUID, and that
// only the files that need them import more packages.
func TestUUID(t *testing.T) {
	id := schema.Type{DB: "uuid", Go: "uuid.UUID"}
	in := input(File{Name: "keys.sql", Queries: results(t, "-- name: ByKey :exec\nDELETE FROM docs WHERE id = :id", nil, map[string]check.Value{"id": {Type: id, ID: "DocID"}})},
		File{Name: "plain.sql", Queries: results(t, "-- name: ByBatch :exec\nDELETE FROM docs WHERE batch = :batch AND part = ANY(:parts)", nil,
			map[string]check.Value{"batch": {Type: id}, "parts": {Type: array(id)}})})
	in.Catalog = &schema.Catalog{Tables: []schema.Table{table("docs", col("id", id), null("batch", id), col("part", id), col("data", data))}}
	in.IDs = schema.IDs{"docs.id": "DocID"}
	in.Docs = schema.Docs{"docs.data": {Import: "example.com/uuid", Package: "uuid", Name: "Meta"}}
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"models.go": {"\"database/sql\"\n", "\"database/sql/driver\"\n", "\t\"uuid\"\n", "uuid2 \"example.com/uuid\"\n", "Batch *uuid.UUID\n", "Data  uuid2.Meta\n",
			"type DocID uuid.UUID\n", "func (id DocID) String() string", "func (id DocID) MarshalText() ", "func (id *DocID) UnmarshalText(", "func (id DocID) Value() ", "func (id *DocID) Scan("},
		"keys_sql.go":  {"ByKey(id DocID)"},
		"plain_sql.go": {"ByBatch(batch uuid.UUID, parts []uuid.UUID)", "\t\"uuid\"\n", "rt.Array(parts)"},
	} {
		for _, w := range want {
			if !strings.Contains(string(files[name]), w) {
				t.Errorf("no %q in %s:\n%s", w, name, files[name])
			}
		}
	}
	if strings.Contains(string(files["keys_sql.go"]), `"uuid"`) {
		t.Errorf("uuid is imported but not used:\n%s", files["keys_sql.go"])
	}
}

// TestRenamed uses the names that would mislead: a result column keeps the type
// of the column it comes from, whatever AS calls it.
func TestRenamed(t *testing.T) {
	in := input(File{Name: "q.sql", Queries: results(t, "-- name: Q :many\nSELECT 1", map[string][]schema.Column{"Q": {
		{Table: "docs", Name: "key", From: "id", Type: number, NotNull: true},
		{Table: "docs", Name: "id", From: "size", Type: number, NotNull: true},
	}}, nil)})
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(files["q_sql.go"])), " "); !strings.Contains(got, "Key DocID ID int64 }") {
		t.Error(got)
	}
}

// TestBytes tells nil, which means empty, from nil that means NULL.
func TestBytes(t *testing.T) {
	files, err := Generate(input(File{Name: "q.sql", Queries: results(t, "-- name: Q :exec\nDELETE FROM docs WHERE a = :a AND b = :b", nil,
		map[string]check.Value{"a": {Type: data}, "b": {Type: data, Null: true}})}))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(files["q_sql.go"]); !strings.Contains(got, "s.Set(0, rt.Bytes(a))\n\ts.Set(1, b)") {
		t.Error(got)
	}
}

func TestNoArrays(t *testing.T) {
	in := input()
	in.Catalog = &schema.Catalog{}
	files, err := Generate(in)
	if err != nil || files["internal/rt/array.go"] != nil || files["internal/rt/json.go"] != nil || files["internal/rt/range.go"] != nil || files["internal/rt/time.go"] != nil || files["pgrange/pgrange.go"] != nil || files["internal/rt/rt.go"] == nil {
		t.Error(err, len(files))
	}
}

func TestErrors(t *testing.T) {
	n := []schema.Column{{Name: "n", Type: number}}
	one := func(name string) string { return "-- name: " + name + " :many\nSELECT 1;\n" }
	for _, c := range []struct {
		name, sql string
		cols      []schema.Column
		change    func(*Input)
		want      string
	}{
		{"reserved query name", one("Tx"), n, nil, "db/docs.sql:1: Tx: this name is reserved"},
		{"reserved query name", one("Close"), n, nil, "this name is reserved"},
		{"reserved query name", one("Check"), n, nil, "this name is reserved"},
		{"reserved query name", one("Queries"), n, nil, "this name is reserved"},
		{"reserved query name", one("ForTenant"), n, nil, "this name is reserved"},
		{"reserved query name", one("TenantQueries"), n, nil, "this name is reserved"},
		{"reserved type", one("Q"), n, func(in *Input) { in.Catalog.Enums[0].Name = "tenant_queries" }, "TenantQueries is needed by sqlopt itself"},
		{"reserved type", one("Q"), n, func(in *Input) { in.Catalog.Enums[0].Name = "TenantDB" }, "TenantDB is needed by sqlopt itself"},
		{"reserved type", one("Q"), n, func(in *Input) { in.Catalog.Tables[1].Name = "tenant_txs" }, "TenantTx is needed by sqlopt itself"},
		{"columns with one name", one("Q"), append(n, n...), nil, "Q: two columns become the Go name N"},
		{"column without a name", one("Q"), []schema.Column{{Name: "?column?", Type: number}}, nil, "give it one with AS"},
		{"row type taken", "-- name: Doc :many\nSELECT 1", n, func(in *Input) { in.Catalog.Tables[1].Name = "doc_rows" }, "DocRow is needed by the table doc_rows and by the query Doc"},
		{"query type taken", one("Q"), n, func(in *Input) { in.Catalog.Tables[1].Name = "q_query" }, "QQuery is needed by"},
		{"fragment type taken", "-- name: Q :many\nSELECT 1 FROM a\n-- @opt Row\nJOIN b ON TRUE\nWHERE TRUE\n-- @opt X\nAND b.x", n, nil, "QRow is needed by the query Q and by the query Q"},
		{"order type taken", one("Q") + "-- name: R :many\nSELECT 1 ORDER BY\n-- @sort A\na", n, func(in *Input) { in.Catalog.Tables[1].Name = "r_order" }, "ROrder is needed by"},
		{"key type taken", one("Q") + "-- name: R :many\nSELECT 1 ORDER BY\n-- @sort A\na", n, func(in *Input) { in.Catalog.Tables[1].Name = "r_sort_key" }, "RSortKey is needed by"},
		{"own name", "", nil, func(in *Input) { in.Catalog.Tables[1].Name = "db" }, ""},
		{"own name", "", nil, func(in *Input) { in.Catalog.Tables[1].Name = "Queries" }, ""},
		{"own name", "", nil, func(in *Input) { in.Catalog.Tables[1].Name = "DB" }, "DB is needed by sqlopt itself and by the table DB"},
		{"option type", "", nil, func(in *Input) { in.Catalog.Tables[1].Name = "tx_options" }, "TxOption is needed by sqlopt itself and by the table tx_options"},
		{"option", "", nil, func(in *Input) { in.Catalog.Tables[1].Name = "serializable" }, "Serializable is needed by sqlopt itself and by the table serializable"},
		{"option of another database", "", nil, func(in *Input) { in.Catalog.Tables[1].Name = "exclusive" }, ""},
		{"enum value", "", nil, func(in *Input) { in.Catalog.Enums[0].Values = []string{"a b", "a_b"} }, "MoodAB is needed by the enum mood and by the enum mood"},
		{"enum name", "", nil, func(in *Input) { in.Catalog.Enums[0].Name = "Tx" }, "Tx is needed by sqlopt itself and by the enum Tx"},
		{"ID type", "", nil, func(in *Input) { in.IDs = schema.IDs{"docs.id": "Mood"} }, "Mood is needed by the key docs.id and by the enum mood"},
		{"ID type", "", nil, func(in *Input) { in.IDs = schema.IDs{"docs.id": "Open"} }, "Open is needed by sqlopt itself and by the key docs.id"},
		{"table columns", "", nil, func(in *Input) { in.Catalog.Tables[1].Columns[1].Name = "doc id" }, "table notes: two columns become the Go name DocID"},
		{"package name", "", nil, func(in *Input) { in.Package = "a b" }, "models.go: "},
	} {
		cols := map[string][]schema.Column{}
		for _, q := range []string{"Q", "R", "Doc", "Tx", "Close", "Check", "Queries"} {
			cols[q] = c.cols
		}
		in := input(File{Name: "db/docs.sql", Queries: results(t, c.sql, cols, nil)})
		if c.change != nil {
			c.change(&in)
		}
		_, err := Generate(in)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestArgName(t *testing.T) {
	for in, want := range map[string]string{
		"org_id": "orgID", "id": "id", "url_path": "urlPath", "a": "a", "x_y": "xy", "x_yes": "xYes", "ab_c": "abC", "type": "type_", "q": "q_", "s": "s_", "h": "h_", "rt": "rt_",
		"true": "true_", "false": "false_", "createdAt": "createdAt", "id2": "id2", "http_url": "httpurl", "été": "été",
	} {
		if got := argName(in); got != want {
			t.Errorf("argName(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestDocuments uses JSON columns with Go types, from packages whose names are
// taken or no good names.
func TestDocuments(t *testing.T) {
	in := input(File{Name: "q.sql", Queries: results(t, `-- name: Q :many
SELECT 1 FROM docs WHERE a = :a AND b = :meta AND c = :rt;
-- name: Plain :many
SELECT 1`,
		map[string][]schema.Column{"Q": {
			{Table: "docs", Name: "x", From: "data", Type: data},
			{Table: "docs", Name: "data", Type: data, NotNull: true},
			{Name: "data2", Type: data}, {Table: "docs", Name: "y", From: "moods", Type: array(mood)}},
			"Plain": {{Name: "n", Type: number, NotNull: true}}},
		map[string]check.Value{"a": {Type: data, Doc: schema.GoType{Import: "example.com/app/meta", Package: "meta", Name: "Meta"}},
			"meta": {Type: data, Null: true, Doc: schema.GoType{Import: "example.com/app/other/meta", Package: "meta", Name: "Meta"}}, "rt": {Type: data}})})
	in.Catalog.Tables[0].Columns = append(in.Catalog.Tables[0].Columns, col("m1", data), col("m2", data), col("m3", data), col("m4", data), col("m5", data), col("m6", data), col("m7", data))
	for i := range in.Catalog.Tables[0].Columns {
		in.Catalog.Tables[0].Columns[i].Table = "docs"
	}
	in.Docs = schema.Docs{
		"docs.data": {Import: "example.com/app/meta", Package: "meta", Name: "Meta"},
		"docs.m1":   {Import: "example.com/app/other/meta", Package: "meta", Name: "Meta"},
		"docs.m2":   {Import: "example.com/app/rt", Package: "rt", Name: "Meta"},
		"docs.m3":   {Import: "example.com/app/v2", Package: "string", Name: "Meta"},
		"docs.m4":   {Import: "example.com/app/v3", Package: "queryQ", Name: "Meta"},
		"docs.m5":   {Import: "time", Package: "time", Name: "Time"},
		"docs.m6":   {Import: "example.com/app/go-x", Package: "x", Name: "Meta"},
		"docs.m7":   {Import: "example.com/app/meta3", Package: "meta", Name: "Meta"}, // gets the name of its directory
	}
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	words := func(name string) string { return strings.Join(strings.Fields(string(files[name])), " ") }
	for _, want := range []string{
		` "example.com/app/meta" `, ` meta2 "example.com/app/other/meta" `, ` rt2 "example.com/app/rt" `, ` json "example.com/app/v2" `,
		` json2 "example.com/app/v3" `, ` x "example.com/app/go-x" `, ` meta3 "example.com/app/meta3" `, ` "time" `,
		"Data *meta.Meta", "M1 meta2.Meta M2 rt2.Meta M3 json.Meta M4 json2.Meta M5 time.Time M6 x.Meta M7 meta3.Meta }",
	} {
		if !strings.Contains(words("models.go"), want) {
			t.Errorf("no %q in %s", want, files["models.go"])
		}
	}
	if strings.Contains(words("models.go"), `meta "example.com/app/meta"`) {
		t.Error("the import repeats the name of the package")
	}
	for _, want := range []string{
		"X *meta.Meta Data meta.Meta Data2 []byte Y []Mood }",
		"Q(a meta.Meta, meta *meta2.Meta, rt_ []byte)",
		"rt.SetJSON(s, 0, a) rt.SetNullJSON(s, 1, meta) s.Set(2, rt.Bytes(rt_))",
		"rt.ScanNullJSON(&r.X), rt.ScanJSON(&r.Data), &r.Data2, rt.ScanArray(&r.Y)",
	} {
		if !strings.Contains(words("q_sql.go"), want) {
			t.Errorf("no %q in %s", want, files["q_sql.go"])
		}
	}
	for _, p := range []string{"meta", "other/meta", "rt", "v2", "v3", "go-x", "meta3"} {
		name := map[string]string{"meta": "meta", "other/meta": "meta", "rt": "rt", "v2": "string", "v3": "queryQ", "go-x": "x", "meta3": "meta"}[p]
		files["../"+p+"/x.go"] = []byte("package " + name + "\n\ntype Meta struct{ A int }\n")
	}
	vet(t, files)
}

// TestRanges uses ranges next to a table and a value that are called like their types.
func TestRanges(t *testing.T) {
	stamps := schema.Type{DB: "tstzrange", Go: "pgrange.Range[time.Time]", Range: "timestamptz"}
	numbers := schema.Type{DB: "int4range", Go: "pgrange.Range[int32]", Range: "int4"}
	in := input(File{Name: "q.sql", Queries: results(t, "-- name: Q :many\nSELECT 1 FROM docs WHERE a = :pgrange AND b = :b AND c = :c",
		map[string][]schema.Column{"Q": {{Name: "a", Type: numbers}, {Name: "b", Type: numbers, NotNull: true}, {Table: "docs", Name: "c", From: "data", Type: data}}},
		map[string]check.Value{"pgrange": {Type: numbers}, "b": {Type: numbers, Null: true},
			"c": {Type: data, Doc: schema.GoType{Import: "example.com/app/pgrange", Package: "pgrange", Name: "Meta"}}})},
		File{Name: "r.sql", Queries: results(t, "-- name: R :exec\nDELETE FROM ranges WHERE a = :a", nil, map[string]check.Value{"a": {Type: stamps}})})
	in.Catalog.Tables = append(in.Catalog.Tables, table("ranges", col("a", stamps), null("b", stamps)))
	multi := numbers
	multi.Multi = true
	in.Files = append(in.Files, File{Name: "s.sql", Queries: results(t, "-- name: S :many\nSELECT 1 FROM docs WHERE a = :a AND b = :b AND c = :c AND d = :d",
		map[string][]schema.Column{"S": {{Name: "a", Type: multi}, {Name: "b", Type: multi, NotNull: true}, {Name: "c", Type: array(numbers)}}},
		map[string]check.Value{"a": {Type: multi}, "b": {Type: multi, Null: true}, "c": {Type: array(numbers)}, "d": {Type: array(numbers), Null: true}})})
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	words := func(name string) string { return strings.Join(strings.Fields(string(files[name])), " ") }
	for name, want := range map[string][]string{
		"models.go": {`"example.com/app/gen/pgrange" "time"`, "type Range struct { A pgrange.Range[time.Time] B *pgrange.Range[time.Time] }"},
		"s_sql.go": {
			"A []pgrange.Range[int32] B []pgrange.Range[int32] C []pgrange.Range[int32] }",
			"S(a []pgrange.Range[int32], b []pgrange.Range[int32], c []pgrange.Range[int32], d []pgrange.Range[int32])",
			`rt.SetMultirange(s, 0, a, "int4") rt.SetNullMultirange(s, 1, b, "int4") rt.SetRangeArray(s, 2, c, "int4") rt.SetNullRangeArray(s, 3, d, "int4")`,
			`rt.ScanMultirange(&r.A, "int4"), rt.ScanMultirange(&r.B, "int4"), rt.ScanRangeArray(&r.C, "int4")`,
		},
		"r_sql.go": {`"time"`, "R(a pgrange.Range[time.Time])"},
		"q_sql.go": {
			"Q(pgrange pgrange.Range[int32], b *pgrange.Range[int32], c pgrange2.Meta)",
			`rt.SetRange(s, 0, pgrange, "int4") rt.SetNullRange(s, 1, b, "int4") rt.SetJSON(s, 2, c)`,
			`rt.ScanNullRange(&r.A, "int4"), rt.ScanRange(&r.B, "int4"), &r.C`,
		},
	} {
		for _, w := range want {
			if !strings.Contains(words(name), w) {
				t.Errorf("no %q in %s", w, files[name])
			}
		}
	}
	if strings.Contains(words("q_sql.go"), `"time"`) {
		t.Error("time is not needed for int4range")
	}
	files["../pgrange/x.go"] = []byte("package pgrange\n\ntype Meta struct{ A int }\n")
	files["../use/use_test.go"] = []byte(`package use

import (
	"fmt"
	"testing"
	"time"

	"example.com/app/gen"
	"example.com/app/gen/pgrange"
)

func Test(t *testing.T) {
	_ = gen.Range{A: pgrange.From(time.Now())}
	got := fmt.Sprint(pgrange.Of("1", "2"), pgrange.From[int32](1), pgrange.Until[int64](2), pgrange.Empty[int32](),
		pgrange.New(pgrange.Excluding("1"), pgrange.Including("2")), pgrange.New(pgrange.Unbounded[int32](), pgrange.Excluding[int32](1)))
	if got != "[1,2) [1,) (,2) empty (1,2] (,1)" {
		t.Error(got)
	}
}
`)
	vet(t, files)
}

// TestTimes uses times stored as text next to those of a database that has a type for them.
func TestTimes(t *testing.T) {
	day, exact := text, text
	day.Go, day.Time = "time.Time", query.TimeFormats[1].SQL
	exact.Go, exact.Time = "time.Time", query.TimeFormats[0].SQL
	in := input(File{Name: "q.sql", Queries: results(t, "-- name: Q :many\nSELECT 1 FROM docs WHERE a = :a AND b = :b AND c = :c",
		map[string][]schema.Column{"Q": {col("x", day), null("y", exact), col("z", stamp)}},
		map[string]check.Value{"a": {Type: exact}, "b": {Type: day, Null: true}, "c": {Type: stamp}})})
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	if files["internal/rt/time.go"] == nil {
		t.Error("time.go is missing")
	}
	got := strings.Join(strings.Fields(string(files["q_sql.go"])), " ")
	for _, want := range []string{
		"X time.Time Y *time.Time Z time.Time }",
		"Q(a time.Time, b *time.Time, c time.Time)",
		`rt.SetTime(s, 0, a, "2006-01-02 15:04:05.000") rt.SetNullTime(s, 1, b, "2006-01-02") s.Set(2, c)`,
		`rt.ScanTime(&r.X, "2006-01-02"), rt.ScanNullTime(&r.Y, "2006-01-02 15:04:05.000"), &r.Z`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s is missing in\n%s", want, got)
		}
	}
	vet(t, files)
}

// TestOnlyRanges has no array, but the code for ranges needs that for arrays.
func TestOnlyRanges(t *testing.T) {
	in := input()
	in.Catalog = &schema.Catalog{Tables: []schema.Table{table("stays", col("a", schema.Type{DB: "int4range", Go: "pgrange.Range[int32]", Range: "int4"}))}}
	in.IDs = nil
	files, err := Generate(in)
	if err != nil {
		t.Fatal(err)
	}
	vet(t, files)
}

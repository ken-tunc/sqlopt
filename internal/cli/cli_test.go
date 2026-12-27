package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

var ctx = context.Background()

// fake is a database with the tables docs (id, org) and users (id).
type fake struct {
	closeErr error
	guarded  bool // docs has row-level security
	simple   bool // does not keep statements, so any driver will do
}

func (fake) Lex() query.LexOptions { return query.LexOptions{} }
func (fake) Placeholder() string   { return "$" }
func (fake) Driver() (name, pkg, module string) {
	return "fake", "example.com/fake/stdlib", "example.com/fake"
}

func (fake) TxOptions() []check.TxOption {
	return []check.TxOption{{Name: "Careful", Value: "ReadOnly: true", Doc: "Careful is an option."}}
}

func (f fake) ReuseStatements() bool { return !f.simple }

func (f fake) Open(_ context.Context, ddl string) (check.Session, error) {
	if ddl == "bad" {
		return nil, errors.New("syntax error")
	}
	return f, nil
}
func (f fake) Close() error { return f.closeErr }

func (f fake) Catalog() *schema.Catalog {
	number := schema.Type{DB: "bigint", Go: "int64"}
	return &schema.Catalog{Tables: []schema.Table{
		{Name: "docs", Guarded: f.guarded, Path: `"App".docs`, PrimaryKey: []string{"id"}, Columns: []schema.Column{{Table: "docs", Name: "id", Type: number, NotNull: true}, {Table: "docs", Name: "org", Type: number, NotNull: true},
			{Table: "docs", Name: "meta", Type: schema.Type{DB: "json", Go: "[]byte", JSON: true}}, {Table: "docs", Name: "more", Type: schema.Type{DB: "json", Go: "[]byte", JSON: true}}}},
		{Name: "users", PrimaryKey: []string{"id"}, Columns: []schema.Column{{Table: "users", Name: "id", Type: number, NotNull: true}}},
	}}
}

func (f fake) Describe(_ context.Context, sql string) (*check.Desc, error) {
	if strings.Contains(sql, "broken") {
		return nil, errors.New("no such column")
	}
	d := &check.Desc{Columns: f.Catalog().Tables[0].Columns[:1]}
	if strings.Contains(sql, "$1") {
		d.Params = []schema.Type{{DB: "bigint", Go: "int64"}}
	}
	if strings.Contains(sql, "SET meta = $1") {
		d.Params = []schema.Type{{DB: "json", Go: "[]byte", JSON: true}, {DB: "bigint", Go: "int64"}}
	}
	return d, nil
}
func (fake) Canonical(context.Context, string, []schema.Type) (string, error) { return "", nil }
func (fake) Tables(context.Context, string, []schema.Type) ([]string, error)  { return nil, nil }

const (
	bare   = `{"schema": "schema.sql", "queries": "sql", "out": "gen", "package": "gen", "import": "example.com/app/gen"`
	config = bare + `, "shared": ["*"]`
)

// project writes files, and the rest of a small project that works.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	all := map[string]string{
		"go.mod":      "module example.com/app\n\ngo 1.27\n",
		"schema.sql":  "ok",
		"sqlopt.json": config + "}",
		"sql/a.sql":   "-- name: ByID :many\nSELECT id FROM docs WHERE id = :id\n",
		"sql/b.sql":   "-- name: AllDocs :many\nSELECT id FROM docs\n",
		"sql/notes":   "not a query",
	}
	for name, src := range files {
		all[name] = src
	}
	dir := t.TempDir()
	for name, src := range all {
		put(t, dir, name, src)
	}
	return dir
}

func put(t *testing.T, dir, name, src string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(src), 0o644)); err != nil {
		t.Fatal(err)
	}
}

func sqlopt(dir, command string) (status int, stdout, stderr string) {
	var out, errs bytes.Buffer
	status = Main(ctx, fake{}, []string{"/bin/sqlopt-fake", command, filepath.Join(dir, "sqlopt.json")}, &out, &errs)
	return status, out.String(), errs.String()
}

// TestGuarded leaves docs to the database, which Check has to verify.
func TestGuarded(t *testing.T) {
	dir := project(t, map[string]string{"sqlopt.json": bare + `, "shared": ["users"]}`})
	var out, errs bytes.Buffer
	if status := Main(ctx, fake{guarded: true}, []string{"sqlopt-fake", "gen", filepath.Join(dir, "sqlopt.json")}, &out, &errs); status != 0 {
		t.Fatal(errs.String())
	}
	if src, err := os.ReadFile(filepath.Join(dir, "gen/db.go")); err != nil || !strings.Contains(string(src), `[]string{"\"App\".docs"}`) {
		t.Error(err, string(src))
	}
}

func TestGenerate(t *testing.T) {
	dir := project(t, nil)
	if status, out, errs := sqlopt(dir, "gen"); status != 0 || out != "ByID: 1 combinations checked\nAllDocs: 1 combinations checked\n" {
		t.Fatal(status, out, errs)
	}
	if status, _, errs := sqlopt(dir, "check"); status != 0 {
		t.Fatal(errs)
	}
	src, err := os.ReadFile(filepath.Join(dir, "gen/a_sql.go"))
	if err != nil || !strings.Contains(string(src), "func (q *Queries) ByID(id DocID) *ByIDQuery {") {
		t.Fatal(err, string(src))
	}
	if src, _ := os.ReadFile(filepath.Join(dir, "gen/db.go")); !strings.Contains(string(src), `_ "example.com/fake/stdlib"`) || !strings.Contains(string(src), `rt.Open("fake"`) || !strings.Contains(string(src), `Careful TxOption = "Careful"`) {
		t.Fatal(string(src))
	}

	// Changes by hand, extra and missing files are found, and gen repairs them.
	put(t, dir, "gen/a_sql.go", string(src)+"\n// edited\n")
	put(t, dir, "gen/internal/rt/more.go", "package rt\n")
	os.Remove(filepath.Join(dir, "gen/b_sql.go"))
	status, _, errs := sqlopt(dir, "check")
	for _, want := range []string{"a_sql.go is not what the .sql files generate; run gen", "more.go is not what the .sql files generate; remove it", "b_sql.go: no such file"} {
		if status != 1 || !strings.Contains(errs, want) {
			t.Errorf("%q not in %d %s", want, status, errs)
		}
	}
	if strings.Contains(errs, "db.go") {
		t.Error(errs)
	}
	if status, _, errs := sqlopt(dir, "gen"); status != 1 || !strings.Contains(errs, "more.go was not generated by sqlopt") {
		t.Error(status, errs)
	}
	if _, err := os.Stat(filepath.Join(dir, "gen/db.go")); err != nil {
		t.Error("gen has removed files before it refused:", err)
	}
	os.Remove(filepath.Join(dir, "gen/internal/rt/more.go"))
	os.Rename(filepath.Join(dir, "sql/b.sql"), filepath.Join(dir, "sql/c.sql"))
	put(t, dir, "gen/b_sql.go", "// Code generated by sqlopt. DO NOT EDIT.\n\npackage old\n")
	if status, _, errs := sqlopt(dir, "gen"); status != 0 {
		t.Error(errs)
	}
	if status, _, errs := sqlopt(dir, "check"); status != 0 {
		t.Error(errs)
	}
	if _, err := os.Stat(filepath.Join(dir, "gen/b_sql.go")); err == nil {
		t.Error("the old file is still there")
	}

	// Vendored code is not the user's.
	put(t, dir, "vendor/example.com/x/x.go", "package x\n\nimport _ \"database/sql\"\n")
	put(t, dir, "vendor/modules.txt", "")
	if status, _, errs := sqlopt(dir, "check"); status != 0 {
		t.Error(errs)
	}

	// check also reads the Go code.
	put(t, dir, "x.go", "package app\n\nimport _ \"database/sql\"\n")
	if status, _, errs := sqlopt(dir, "check"); status != 1 || !strings.Contains(errs, "x.go:3:8: import of database/sql is not allowed; write the query in sql") {
		t.Error(status, errs)
	}
	if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.Contains(errs, "x.go:3:8") {
		t.Error(status, errs)
	}
	if status, _, errs := sqlopt(dir, "gen"); status != 0 {
		t.Error(errs)
	}
}

// TestTenant generates and lints a project whose docs belong to tenants.
func TestTenant(t *testing.T) {
	const settings = bare + `, "require": {"docs": "org"}, "shared": ["users"], "types": {"docs.org": "OrgID"}, "tenant_from": ["auth", "gone"]}`
	call := func(pkg string) string {
		return "package " + pkg + "\n\nimport \"example.com/app/gen\"\n\nfunc org(db *gen.DB) *gen.TenantDB { return db.ForTenant(1) }\n"
	}
	dir := project(t, map[string]string{
		"sqlopt.json":       settings,
		"sql/a.sql":         "-- name: ByOrg :many\nSELECT id FROM docs WHERE org = :org\n",
		"sql/b.sql":         "-- name: Users :many\nSELECT id FROM users\n",
		"auth/auth.go":      call("auth"),
		"web/web_test.go":   call("web"),
		"web/out_test.go":   call("web_test"),
		"web/web.go":        "package web\n",
		"auth/deep/deep.go": "package deep\n",
	})
	if status, _, errs := sqlopt(dir, "gen"); status != 0 {
		t.Fatal(errs)
	}
	for name, want := range map[string]string{
		"gen/a_sql.go": "func (q *TenantQueries) ByOrg() *ByOrgQuery {", "gen/b_sql.go": "func (q *Queries) Users() *UsersQuery {",
		"gen/db.go": "func (db *DB) ForTenant(tenant OrgID) *TenantDB {",
	} {
		if src, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !strings.Contains(string(src), want) {
			t.Errorf("no %q in %s: %v\n%s", want, name, err, src)
		}
	}
	// What the fake driver replaces does not compile here.
	put(t, dir, "gen/db.go", "package gen\n\ntype OrgID int64\ntype DB struct{}\ntype TenantDB struct{}\n\nfunc (*DB) ForTenant(OrgID) *TenantDB { return nil }\n")
	for _, name := range []string{"gen/a_sql.go", "gen/b_sql.go", "gen/models.go", "gen/internal"} {
		os.RemoveAll(filepath.Join(dir, name))
	}
	if status, _, errs := sqlopt(dir, "lint"); status != 0 {
		t.Fatal(errs)
	}
	// A //line comment does not make a test out of a file.
	put(t, dir, "web/web.go", strings.Replace(call("web"), "func org(", "//line x_test.go:1\nfunc org2(", 1))
	if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.HasPrefix(errs, filepath.Join(dir, "web/web.go")+":6:49: ForTenant chooses the tenant") {
		t.Errorf("got %d\n%s", status, errs)
	}
	put(t, dir, "web/web.go", strings.Replace(call("web"), "org(", "org2(", 1))
	put(t, dir, "auth/deep/deep.go", call("deep"))
	const found = ":5:48: ForTenant chooses the tenant, which only the packages under tenant_from may do; take a *TenantDB or *TenantTx as a parameter instead\n"
	status, _, errs := sqlopt(dir, "lint")
	if want := filepath.Join(dir, "auth/deep/deep.go") + found + strings.Replace(filepath.Join(dir, "web/web.go")+found, ":48:", ":49:", 1); status != 1 || errs != want {
		t.Errorf("got %d\n%s\nwant\n%s", status, errs, want)
	}

	put(t, dir, "sqlopt.json", bare+`, "require": {"docs": "org", "users": "id"}}`)
	if status, _, errs := sqlopt(dir, "gen"); status != 1 || !strings.Contains(errs, "require: docs.org has no Go type of its own") {
		t.Error(errs)
	}
	put(t, dir, "sqlopt.json", bare+`, "require": {"docs": "org", "users": "id"}, "types": {"docs.org": "OrgID"}}`)
	if status, _, errs := sqlopt(dir, "gen"); status != 1 || !strings.Contains(errs, "require: docs.org is OrgID and users.id is UserID, but there can be only one kind of tenant") {
		t.Error(errs)
	}
	put(t, dir, "sqlopt.json", bare+`, "require": {"docs": "org", "users": "id"}, "types": {"docs.org": "UserID"}}`)
	put(t, dir, "sql/b.sql", "-- name: User :many\nSELECT id FROM users WHERE id = :id\n")
	os.RemoveAll(filepath.Join(dir, "gen"))
	if status, _, errs := sqlopt(dir, "gen"); status != 0 {
		t.Error(errs)
	}
}

func TestErrors(t *testing.T) {
	many := "-- name: Many :many\nSELECT id FROM docs WHERE TRUE"
	for i := range 13 {
		many += "\n-- @opt A" + string(rune('A'+i)) + "\nAND x"
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string // "" for success
	}{
		{"no JSON", map[string]string{"sqlopt.json": "{"}, "sqlopt.json: "},
		{"unknown setting", map[string]string{"sqlopt.json": config + `, "requires": {}}`}, `unknown field "requires"`},
		{"missing setting", map[string]string{"sqlopt.json": `{"schema": "a", "queries": "b", "out": "c", "package": "d"}`}, `"import" is missing`},
		{"driver without import", map[string]string{"sqlopt.json": config + `, "driver": {"name": "wrapped"}}`}, `sqlopt.json: "driver" needs a "name" and an "import"`},
		{"driver without name", map[string]string{"sqlopt.json": config + `, "driver": {"import": "example.com/x"}}`}, `"driver" needs a "name"`},
		{"unknown setting of the driver", map[string]string{"sqlopt.json": config + `, "driver": {"name": "a", "import": "b", "dsn": "c"}}`}, `unknown field "dsn"`},
		{"driver that cannot be replaced", map[string]string{"sqlopt.json": config + `, "driver": {"name": "a", "import": "b"}}`}, `sqlopt.json: "driver" cannot be set for this database; the generated code works with example.com/fake/stdlib only`},
		{"no schema", map[string]string{"sqlopt.json": strings.Replace(config, "schema.sql", "x.sql", 1) + "}"}, "x.sql: no such file"},
		{"bad schema", map[string]string{"schema.sql": "bad"}, "schema.sql: syntax error"},
		{"no queries", map[string]string{"sqlopt.json": strings.Replace(config, `"sql"`, `"nosql"`, 1) + "}"}, "nosql: no such file"},
		{"unknown required column", map[string]string{"sqlopt.json": bare + `, "require": {"docs": "x"}}`}, "require: no column docs.x"},
		{"required column without a type", map[string]string{"sqlopt.json": bare + `, "require": {"docs": "org"}}`}, "docs.org has no Go type of its own"},
		{"required", map[string]string{"sqlopt.json": bare + `, "require": {"docs": "org"}, "shared": ["users"], "types": {"docs.org": "OrgID"}}`}, "docs needs the condition docs.org = :param"},
		{"no class", map[string]string{"sqlopt.json": bare + "}"}, "table docs is not listed under require, through or shared\ntable users is not listed"},
		{"through nothing", map[string]string{"sqlopt.json": bare + `, "through": {"docs": "id"}, "shared": ["users"]}`}, "through: docs.id has no foreign key"},
		{"bad type", map[string]string{"sqlopt.json": config + `, "types": {"docs.x": "X"}}`}, `no column "docs.x"`},
		{"every error is shown 1", map[string]string{"sql/a.sql": "SELECT", "sql/c.sql": "-- name: C :many\nSELECT broken"}, "a.sql:1: "},
		{"every error is shown 2", map[string]string{"sql/a.sql": "SELECT", "sql/c.sql": "-- name: C :many\nSELECT broken"}, "c.sql:1: C: the database rejects the query"},
		{"every error is shown 3", map[string]string{"sql/c.sql": "-- name: C :many\nSELECT broken;\n-- name: D :many\nSELECT broken"}, "c.sql:3: D: the database rejects the query"},
		{"same name in two files", map[string]string{"sql/c.sql": "-- name: ByID :many\nSELECT 1"}, "ByIDRow is needed by"},
		{"sub-directory", map[string]string{"sql/x/c.sql": ""}, "sub-directories are not read"},
		{"hidden file", map[string]string{"sql/.c.sql": ""}, `start with "."`},
		{"underscore", map[string]string{"sql/_c.sql": ""}, `start with "_"`},
		{"other hidden file", map[string]string{"sql/.gitignore": ""}, ""},
		{"too many combinations", map[string]string{"sql/c.sql": many}, "too many to check them all"},
		{"sampled", map[string]string{"sql/c.sql": many, "sqlopt.json": config + `, "sampled": ["Many"]}`}, ""},
		{"sampled for nothing", map[string]string{"sql/c.sql": many, "sqlopt.json": config + `, "sampled": ["Many", "ByID"]}`}, "sampled: ByID does not exist or needs no sampling"},
		{"out is a file", map[string]string{"gen": "x"}, "gen"},
	} {
		status, out, errs := sqlopt(project(t, c.files), "gen")
		if c.want == "" && status != 0 || c.want != "" && (status != 1 || !strings.Contains(errs, c.want)) {
			t.Errorf("%s: %d %s", c.name, status, errs)
		}
		if c.name == "sampled" && !strings.Contains(out, "Many: 106 combinations checked, NOT all: only pairs of fragments\n") {
			t.Error(out)
		}
	}
	var stderr bytes.Buffer
	args := []string{"sqlopt-fake", "gen", filepath.Join(project(t, nil), "sqlopt.json")}
	if status := Main(ctx, fake{closeErr: errors.New("still in use")}, args, &stderr, &stderr); status != 1 || !strings.Contains(stderr.String(), "still in use") {
		t.Error("the scratch database was not removed, and nobody noticed")
	}
}

func TestUsage(t *testing.T) {
	for _, args := range []string{"", "x", "gen a b", "version a"} {
		var stderr bytes.Buffer
		if status := Main(ctx, fake{}, append([]string{"/bin/sqlopt-fake"}, strings.Fields(args)...), nil, &stderr); status != 2 || !strings.HasPrefix(stderr.String(), "usage: sqlopt-fake gen|check|lint") {
			t.Error(args, status, stderr.String())
		}
	}
	t.Chdir(project(t, nil))
	var out bytes.Buffer
	if status := Main(ctx, fake{}, []string{"sqlopt-fake", "gen"}, &out, &out); status != 0 {
		t.Error(out.String())
	}
}

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if status := Main(ctx, fake{}, []string{"/bin/sqlopt-fake", "version"}, &out, nil); status != 0 {
		t.Error(status)
	}
	if want := "sqlopt-fake " + version(debug.ReadBuildInfo()) + " " + runtime.Version() + "\n"; out.String() != want {
		t.Errorf("%q, want %q", &out, want)
	}
	released := &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}
	if v := version(released, true); v != "v0.1.0" {
		t.Error(v)
	}
	for _, v := range []string{version(nil, false), version(&debug.BuildInfo{}, true)} {
		if v != "(unknown version)" {
			t.Error(v)
		}
	}
}

func TestLint(t *testing.T) {
	imports := func(paths ...string) string {
		s := "//go:build never\n\npackage x\n"
		for _, p := range paths {
			s += "import _ \"" + p + "\"\n"
		}
		return s
	}
	dir := project(t, map[string]string{
		"sqlopt.json": config + `, "allow_dirs": ["testdb"], "allow_imports": ["example.com/orm/ok"]}`,
		"go.mod": `module example.com/app

go 1.27

require (
	example.com/fake v0.0.0
	example.com/orm v0.0.0
	example.com/uuid v0.0.0
)

replace (
	example.com/fake => ./third/fake
	example.com/orm => ./third/orm
	example.com/uuid => ./third/uuid
)
`,
		"third/fake/go.mod":          "module example.com/fake\n",
		"third/fake/conn/conn.go":    "package conn\n",
		"third/fake/stdlib/x.go":     "package stdlib\n",
		"third/orm/go.mod":           "module example.com/orm\n",
		"third/orm/orm.go":           "package orm\n\nimport _ \"example.com/orm/deep\"\n",
		"third/orm/deep/deep.go":     "package deep\n\nimport _ \"database/sql\"\n",
		"third/orm/ok/ok.go":         "package ok\n\nimport _ \"example.com/orm/deep\"\n",
		"third/orm/broken/broken.go": "package broken\n\nimport _ \"example.com/orm/missing\"\n",
		"third/uuid/go.mod":          "module example.com/uuid\n",
		"third/uuid/uuid.go":         "package uuid\n\nimport _ \"database/sql/driver\"\nimport _ \"os\"\n",
		"gen/db.go":                  strings.TrimPrefix(imports("database/sql", "example.com/fake/stdlib"), "//go:build never\n\n"),
		"testdb/db.go":               imports("database/sql"),
		"ok.go":                      imports("fmt", "example.com/app/gen", "example.com/app/gen/pgrange", "example.com/orm/ok", "example.com/uuid", "os/exec"),
		"ok.txt":                     "import",
	})
	if status, _, errs := sqlopt(dir, "lint"); status != 0 {
		t.Fatal(errs)
	}
	for _, c := range []struct{ file, path, want string }{
		{"a.go", "database/sql", "write the query in sql"},
		{"a_test.go", "database/sql/driver", "write the query in sql"},
		{"testdata/a.go", "unsafe", "write the query in sql"},
		{".hidden/a.go", "C", "write the query in sql"},
		{"_a.go", "plugin", "write the query in sql"},
		{"x/vendor/a.go", "database/sql", "write the query in sql"},
		{"testdb2/a.go", "database/sql", "write the query in sql"},
		{"a.go", "example.com/fake/conn", "it is the database driver"},
		{"a.go", "example.com/orm/deep", "it uses database/sql;"},
		{"a.go", "example.com/orm", "it uses database/sql through example.com/orm/deep;"},
		{"a.go", "example.com/orm/broken", "go list cannot load it"},
		{"a.go", "example.com/orm/ok2", "is not allowed: go list"},
		{"a.go", "example.com/application", "is not allowed: go list"},
		{"a.go", "nowhere", "is not allowed: go list"},
	} {
		put(t, dir, c.file, imports("fmt", c.path))
		status, _, errs := sqlopt(dir, "lint")
		if want := filepath.Join(dir, c.file) + ":5:8: import of " + c.path + " is not allowed"; status != 1 || strings.Count(errs, "\n") != 1 || !strings.Contains(errs, want) || !strings.Contains(errs, c.want) {
			t.Errorf("%s: %d %s", c.path, status, errs)
		}
		os.Remove(filepath.Join(dir, c.file))
	}
	// The same project through a link.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if status, _, errs := sqlopt(link, "lint"); status != 0 {
		t.Error("through a link: ", errs)
	}
	t.Chdir(link)
	var out bytes.Buffer
	if status := Main(ctx, fake{}, []string{"sqlopt-fake", "lint"}, &out, &out); status != 0 {
		t.Error("inside a link: ", out.String())
	}
	// Packages whose path starts like the module, but which are not read with it.
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "go.mod", string(mod)+"\nrequire example.com/app/nested v0.0.0\n\nreplace example.com/app/nested => ./nested\n")
	put(t, dir, "nested/go.mod", "module example.com/app/nested\n")
	put(t, dir, "nested/deep/deep.go", "package deep\n\nimport _ \"database/sql\"\n")
	if err := os.Symlink(filepath.Join(dir, "nested/deep"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "own/deep/deep.go", "package deep\n\nimport _ \"example.com/app/gen\"\n") // allowed, although it reaches database/sql
	put(t, dir, "nowhere/x.go", "package nowhere\n")                                      // example.com/app/nowhere
	put(t, dir, "a.go", imports("example.com/app", "example.com/app/own/deep"))
	if status, _, errs := sqlopt(dir, "lint"); status != 0 {
		t.Error(errs)
	}
	for _, path := range []string{"example.com/app/nested/deep", "example.com/app/link", "example.com/app/missing", "nowhere"} {
		put(t, dir, "a.go", imports(path))
		if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.Contains(errs, "import of "+path+" is not allowed") {
			t.Errorf("%s: %d %s", path, status, errs)
		}
	}
	os.Remove(filepath.Join(dir, "a.go"))
	os.Remove(filepath.Join(dir, "link"))
	put(t, dir, "go.mod", string(mod))
	os.Rename(filepath.Join(dir, "gen"), filepath.Join(dir, "../gone"))
	if status, _, errs := sqlopt(dir, "lint"); status != 0 {
		t.Error("before the code is generated: ", errs)
	}
	os.Rename(filepath.Join(dir, "../gone"), filepath.Join(dir, "gen"))
	put(t, dir, "go.work", "go 1.27\n\nuse (\n\t.\n\t./third/uuid\n)\n")
	if status, _, errs := sqlopt(dir, "lint"); status != 0 {
		t.Error("in a workspace: ", errs)
	}
	os.Remove(filepath.Join(dir, "go.work"))
	put(t, dir, "a.go", "package")
	if status, _, _ := sqlopt(dir, "lint"); status != 1 {
		t.Error("a file that cannot be read was ignored")
	}
	os.Remove(filepath.Join(dir, "a.go"))
	put(t, dir, "go.mod", "modul x\n")
	if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.Contains(errs, "unknown directive") {
		t.Error(status, errs)
	}
	os.Remove(filepath.Join(dir, "go.mod"))
	if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.Contains(errs, "go.mod") {
		t.Error(status, errs)
	}
}

// TestDriver replaces the driver with a wrapper in another module, which has a
// part that also hands out connections.
func TestDriver(t *testing.T) {
	dir := project(t, map[string]string{
		"sqlopt.json": config + `, "driver": {"name": "wrapped", "import": "example.com/wrap/driver"}, "allow_imports": ["example.com/core/ok", "example.com/core/errs"]}`,
		"go.mod": `module example.com/app

go 1.27

require (
	example.com/core v0.0.0
	example.com/fake v0.0.0
	example.com/wrap v0.0.0
)

replace (
	example.com/core => ./third/core
	example.com/fake => ./third/fake
	example.com/wrap => ./third/wrap
)
`,
		"third/fake/go.mod":        "module example.com/fake\n",
		"third/fake/conn/conn.go":  "package conn\n",
		"third/wrap/go.mod":        "module example.com/wrap\n",
		"third/wrap/driver/x.go":   "package driver\n\nimport (\n\t_ \"database/sql\"\n\t_ \"example.com/core/open\"\n)\n",
		"third/wrap/driver/y/y.go": "package y\n",
		"third/wrap/other/x.go":    "package other\n\nimport _ \"example.com/core/names\"\n",
		"third/core/go.mod":        "module example.com/core\n",
		"third/core/open/x.go":     "package open\n\nimport (\n\t_ \"example.com/core/conns\"\n\t_ \"example.com/core/errs\"\n\t_ \"example.com/core/names\"\n)\n",
		"third/core/errs/x.go":     "package errs\n\nimport _ \"database/sql/driver\"\n",
		"third/core/conns/x.go":    "package conns\n\nimport _ \"database/sql/driver\"\n",
		"third/core/names/x.go":    "package names\n",
		"third/core/uuid/x.go":     "package uuid\n\nimport _ \"database/sql/driver\"\n",
		"third/core/user/x.go":     "package user\n\nimport (\n\t_ \"os\"\n\t_ \"example.com/core/open\"\n)\n",
		"third/core/both/x.go":     "package both\n\nimport (\n\t_ \"example.com/core/open\"\n\t_ \"example.com/core/user\"\n)\n",
		"third/core/sql/x.go":      "package sql\n\nimport _ \"database/sql\"\n",
		"third/core/deep/x.go":     "package deep\n\nimport _ \"example.com/core/user\"\n",
		"third/core/ok/x.go":       "package ok\n\nimport _ \"example.com/core/open\"\n",
		"a.go":                     "package app\n\nimport _ \"example.com/app/gen\"\n",
	})
	run := func(command string) (int, string) {
		var out bytes.Buffer
		status := Main(ctx, fake{simple: true}, []string{"sqlopt-fake", command, filepath.Join(dir, "sqlopt.json")}, &out, &out)
		return status, out.String()
	}
	for _, command := range []string{"gen", "check"} {
		if status, out := run(command); status != 0 {
			t.Fatal(command, out)
		}
	}
	src, err := os.ReadFile(filepath.Join(dir, "gen/db.go"))
	if err != nil || !strings.Contains(string(src), `_ "example.com/wrap/driver"`) || !strings.Contains(string(src), `sql.Open("wrapped", dsn)`) || strings.Contains(string(src), "example.com/fake") {
		t.Error(err, string(src))
	}
	for _, c := range []struct{ path, want string }{ // want is "" for what is allowed
		{"example.com/wrap/driver", "it is the database driver"},
		{"example.com/wrap/driver/y", "it is the database driver"},
		{"example.com/fake/conn", "it is the database driver"},
		{"example.com/core/open", "it is a part of the database driver;"},
		{"example.com/core/conns", "it is a part of the database driver;"},
		{"example.com/core/user", "it uses the database driver through example.com/core/open;"},
		{"example.com/core/deep", "it uses the database driver through example.com/core/user;"},
		{"example.com/core/both", "it uses the database driver through example.com/core/open;"},
		{"example.com/core/sql", "it uses database/sql;"},
		{"example.com/core/names", ""},
		{"example.com/core/uuid", ""},
		{"example.com/core/ok", ""},
		{"example.com/wrap/other", ""},
	} {
		put(t, dir, "x.go", "package app\n\nimport _ \""+c.path+"\"\n")
		status, out := run("lint")
		if c.want == "" && status != 0 || c.want != "" && (status != 1 || !strings.Contains(out, "import of "+c.path+" is not allowed") || !strings.Contains(out, c.want)) {
			t.Errorf("%s: %d %s", c.path, status, out)
		}
	}
	// A part of the driver that is allowed stays so next to an import that is examined.
	put(t, dir, "x.go", "package app\n\nimport (\n\t_ \"example.com/core/errs\"\n\t_ \"example.com/core/names\"\n)\n")
	if status, out := run("lint"); status != 0 {
		t.Error(status, out)
	}
}

// TestOwnDriver has the driver in the module of the application.
func TestOwnDriver(t *testing.T) {
	for _, c := range []struct {
		allow string
		want  int
	}{{"", 1}, {`, "allow_imports": ["example.com/app/wrapped"]`, 0}} {
		dir := project(t, map[string]string{
			"sqlopt.json":    config + `, "driver": {"name": "wrapped", "import": "example.com/app/wrapped"}, "allow_dirs": ["wrapped"]` + c.allow + `}`,
			"wrapped/x.go":   "package wrapped\n\nimport _ \"database/sql/driver\"\n",
			"wrapped/y/y.go": "package y\n",
			"a.go":           "package app\n\nimport (\n\t_ \"example.com/app/wrapped\"\n\t_ \"example.com/app/wrapped/y\"\n)\n",
		})
		var out bytes.Buffer
		status := Main(ctx, fake{simple: true}, []string{"sqlopt-fake", "lint", filepath.Join(dir, "sqlopt.json")}, &out, &out)
		if status != c.want || strings.Contains(out.String(), "import of example.com/app/wrapped is not allowed; it is the database driver") != (c.want == 1) || strings.Contains(out.String(), "wrapped/y") {
			t.Errorf("%q: %d %s", c.allow, status, &out)
		}
	}
}

func TestJSON(t *testing.T) {
	setting := func(types string) string { return config + `, "json": {` + types + `}}` }
	files := map[string]string{
		"docmeta/a.go":      "package docmeta\n\nimport _ \"os\"\n\nvar X int\n\nfunc F() {}\n\ntype (\n\tA struct{}\n\tMeta = A\n)\n",
		"docmeta/b.go":      "package docmeta\n\ntype List[T any] struct{ X T }\n\ntype Any interface{}\n\ntype (\n\tFar = Near\n\tNear Any\n)\n",
		"docmeta/a_test.go": "package docmeta\n\ntype InTest struct{}\n",
		"cyclic/a.go":       "package cyclic\n\nimport \"example.com/app/deep\"\n\ntype Meta struct{ ID deep.ID }\n",
		"deep/a.go":         "package deep\n\nimport \"example.com/app/gen\"\n\ntype ID = gen.DocID\n",
		"cmd/a.go":          "package main\n\ntype Meta struct{}\n",
		"broken/a.go":       "package broken\n\ntype Meta struct{\n",
		"go-meta/a.go":      "package other\n\ntype Meta struct{}\n",
		"empty/a.txt":       "",
		"internal/m/a.go":   "package m\n\ntype Meta struct{}\n",
		"x/internal/m/a.go": "package m\n\ntype Meta struct{}\n",
	}
	for _, c := range []struct{ types, want string }{ // want is "" for success
		{`"docs.meta": "example.com/app/docmeta.Meta"`, ""},
		{`"docs.meta": "example.com/app/docmeta.Meta", "docs.more": "example.com/app/go-meta.Meta"`, ""},
		{`"docs.meta": "example.com/app/docmeta.Meta", "docs.more": "example.com/app/docmeta.A"`, ""},
		{`"docs.meta": "encoding/json/jsontext.Value"`, ""},
		{`"docs.org": "example.com/app/docmeta.Meta"`, "docs.org is bigint, which is not a type for JSON"},
		{`"docs.x": "example.com/app/docmeta.Meta"`, `no column "docs.x"`},
		{`"docs.meta": "example.com/app/docmeta.Mata"`, "json: type example.com/app/docmeta.Mata of docs.meta: the package has no such type"},
		{`"docs.meta": "example.com/app/docmeta.Meta", "docs.more": "example.com/app/docmeta.X"`, "docmeta.X of docs.more: the package has no such type"},
		{`"docs.meta": "example.com/app/docmeta.F"`, "the package has no such type"},
		{`"docs.meta": "example.com/app/docmeta.File"`, "the package has no such type"}, // os.File
		{`"docs.meta": "example.com/app/docmeta.InTest"`, "the package has no such type"},
		{`"docs.meta": "example.com/app/docmeta.List"`, "it is generic"},
		{`"docs.meta": "example.com/app/docmeta.Any"`, "it is an interface"},
		{`"docs.meta": "example.com/app/docmeta.Near"`, "it is an interface"},
		{`"docs.meta": "example.com/app/docmeta.Far"`, "it is an interface"},
		{`"docs.meta": "example.com/app/internal/m.Meta"`, ""},
		{`"docs.meta": "example.com/app/x/internal/m.Meta"`, "example.com/app/gen cannot import an internal package from there"},
		{`"docs.meta": "example.com/app/nowhere.Meta"`, "json: type example.com/app/nowhere.Meta of docs.meta: "},
		{`"docs.meta": "example.com/app/empty.Meta"`, "no required module provides package"},
		{`"docs.meta": "./docmeta.Meta"`, "./docmeta is not an import path; write example.com/app/docmeta"},
		{`"docs.meta": "example.com/app/cmd.Meta"`, "package main cannot be imported"},
		{`"docs.meta": "example.com/app/broken.Meta"`, "broken/a.go:"},
		{`"docs.meta": "example.com/app/cyclic.Meta"`, "its package uses the generated package example.com/app/gen"},
		{`"docs.meta": "example.com/app/gen.Doc"`, "its package uses the generated package example.com/app/gen"},
	} {
		files["sqlopt.json"] = setting(c.types)
		dir := project(t, files)
		for _, when := range []string{"first", "again"} { // also when the generated package exists
			status, _, errs := sqlopt(dir, "gen")
			if c.want == "" && status != 0 || c.want != "" && (status != 1 || !strings.Contains(errs, c.want)) {
				t.Errorf("%s, %s: %d %s", c.types, when, status, errs)
			}
			put(t, dir, "gen/models.go", "// Code generated by sqlopt. DO NOT EDIT.\n\npackage gen\n\ntype DocID int64\n")
		}
	}
	files["sqlopt.json"] = setting(`"docs.meta": "example.com/app/go-meta.Meta"`)
	files["sql/a.sql"] = "-- name: SetMeta :many\nUPDATE docs SET meta = :meta WHERE id = :id RETURNING id"
	dir := project(t, files)
	if status, _, errs := sqlopt(dir, "gen"); status != 0 {
		t.Fatal(errs)
	}
	src, err := os.ReadFile(filepath.Join(dir, "gen/models.go"))
	if err != nil || !strings.Contains(string(src), `other "example.com/app/go-meta"`) || !strings.Contains(string(src), "*other.Meta") {
		t.Error(err, string(src))
	}
	if src, err = os.ReadFile(filepath.Join(dir, "gen/a_sql.go")); err != nil || !strings.Contains(string(src), "SetMeta(meta *other.Meta, id DocID)") {
		t.Error(err, string(src))
	}
}

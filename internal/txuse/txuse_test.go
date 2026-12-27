package txuse

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What sqlopt generates, reduced to what matters here. A query tells what it
// ran on.
const (
	rtSource = `package rt

type Execer interface{ Name() string }
type Order struct{ s *State }
type Tags []string
type State struct {
	orders []Order
	next   *State
	db     Execer
}

func New(db Execer) *State  { return &State{db: db} }
func (s *State) Run() string { return s.db.Name() }
`
	genSource = `package gen

import "example.com/app/gen/internal/rt"

type DocID int64
type Doc struct{ ID DocID; Next *Doc; Execer Execer; Tags rt.Tags; Err error }
type Execer struct{ Name string }
type Queries struct{ db rt.Execer }
type DB struct{ Queries; pool int }
type Tx struct{ Queries }
type GetQuery struct{ s *rt.State; id DocID; Sort struct{ ID GetSortKey } }
type GetFolder struct{ s *rt.State }
type GetSortKey struct{ s *rt.State; frag int }

func (q *Queries) Get(id DocID) *GetQuery { return &GetQuery{s: rt.New(q.db), id: id} }
func (q *GetQuery) One() (Doc, error) { Ran = append(Ran, q.id); Log = append(Log, q.s.Run()); return Doc{}, nil }
func (q *GetQuery) Title(string) {}
func (q *GetQuery) Folder(int) *GetFolder { return &GetFolder{q.s} }
func (f *GetFolder) Since(int) {}
func (k GetSortKey) Asc() GetSortKey { return k }
func (db *DB) Close() error { return nil }
func (db *DB) Check() error { return nil }
type TxOption string
const ReadOnly TxOption = "ReadOnly"
func (db *DB) Tx(fn func(*Tx) error, options ...TxOption) error { return fn(&Tx{Queries{conn("tx")}}) }
type TenantQueries struct{ Queries; tenant int }
type TenantDB struct{ TenantQueries; pool int }
type TenantTx struct{ TenantQueries }
func (q *TenantQueries) Doc() *GetQuery { return q.Get(1) }
func (db *DB) ForTenant(t int) *TenantDB { return &TenantDB{TenantQueries{db.Queries, t}, 0} }
func (tx *Tx) ForTenant(t int) *TenantTx { return &TenantTx{TenantQueries{tx.Queries, t}} }
func (db *TenantDB) Tx(fn func(*TenantTx) error) error { return fn(nil) }
func Open() *DB { return &DB{Queries{conn("db")}, 0} }

var Log []string
var Ran []DocID

type conn string

func (c conn) Name() string { return string(c) }
`
	gen = "example.com/app/gen"
)

type importMap map[string]*types.Package

func (m importMap) Import(path string) (*types.Package, error) {
	if p := m[path]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("no package %s", path)
}

// find reads a package and returns "line: message" for every finding.
func find(t *testing.T, src string) []string { return findWith(t, Find, src) }

func findWith(t *testing.T, find func(string, []*ast.File, *types.Info) []Finding, src string) []string {
	t.Helper()
	fset, pkgs := token.NewFileSet(), importMap{}
	var found []string
	for _, p := range [][2]string{
		{gen + "/internal/rt", rtSource},
		{gen, genSource},
		{"example.com/other", "package other\n\nimport \"example.com/app/gen\"\n\ntype DB struct{}\nfunc (DB) Get(int) DB { return DB{} }\ntype Tx = gen.Tx\nvar Q *gen.Queries\nfunc Make(q *gen.Queries) *gen.Queries { return q }"},
		{"example.com/app", src},
	} {
		f, err := parser.ParseFile(fset, p[0], p[1], parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		info := &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Defs:       map[*ast.Ident]types.Object{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
		}
		conf := types.Config{Importer: pkgs}
		pkgs[p[0]], err = conf.Check(p[0], fset, []*ast.File{f}, info)
		if err != nil {
			t.Fatalf("%v\n%s", err, p[1])
		}
		found = nil
		for _, f := range find(gen, []*ast.File{f}, info) {
			found = append(found, fmt.Sprintf("%d: %s", fset.Position(f.Pos).Line, f.Msg))
		}
	}
	return found
}

const header = `package app

import (
	"example.com/app/gen"
	"example.com/other"
)

type context interface{ Value(any) any }
type repo struct{ *gen.Queries; n int }
type deep struct{ r repo; repo }
type pool struct{ *gen.DB }
type tree map[string]tree
type list []*gen.GetQuery
type box[T any] struct{ v T }
type plain struct{ next *plain; n [2]int; err error }
func (b *box[T]) load() T { return b.v }
type getter interface{ Get(gen.DocID) *gen.GetQuery }

type service struct {
	db    *gen.DB
	q     *gen.Queries
	pools map[string]*gen.DB
	pool  pool
	repo  repo
	deep  *deep
	list  list
	tree  tree
	any   any
	box   box[*gen.Queries]
	ctx   context
	other other.DB
	seq   func(func(*gen.Queries) bool)
	seqs  []func(func(*gen.Queries) bool)
	ids   func(func(gen.DocID) bool)
}

func (s *service) queries(n int) *gen.Queries { return s.q }
func (s *service) both() (*gen.GetQuery, error) { return s.q.Get(1), nil }
func (s *service) load(id gen.DocID) (gen.Doc, error) { return s.db.Get(id).One() }
func from(any) *gen.Queries { return nil }
func shared(q *gen.Queries) error { _, err := q.Get(1).One(); return err }
func use(...any) {}
func all(func(int, *gen.Queries) bool) {}

var s service
var db = s.db
var ctx context
var _ other.DB

`

func TestFind(t *testing.T) {
	const outside = " runs outside the transaction; use tx"
	const unbound = " does not come from tx, so it can run outside the transaction"
	for _, c := range []struct {
		body string // of a callback
		want string // "" if it is right
	}{
		// The transaction itself, and what is made from it.
		{"tx.Get(1).One()", ""},
		{"q := tx.Get(1); use(q.Sort.ID.Asc()); q.One()", ""},
		{"shared(&tx.Queries)", ""},
		{"q := &tx.Queries; q.Get(1)", ""},
		{"r := repo{Queries: &tx.Queries}; r.Get(1); r.Queries.Get(2); use(r)", ""},
		{"repo{&tx.Queries, 1}.Get(1)", ""},
		{"from(tx).Get(1)", ""},
		{"other.Make(&tx.Queries).Get(1)", ""},
		{"mk := func() *gen.Queries { return &tx.Queries }; mk().Get(1)", ""},
		{"var g getter = tx; g.Get(1).One()", ""},
		{"var a any = &tx.Queries; a.(*gen.Queries).Get(1)", ""},
		{"m := map[string]*repo{\"a\": {&tx.Queries, 1}}; from(m).Get(1)", ""},
		{"m := []repo{{&tx.Queries, 1}}; from(m[0]).Get(1)", ""},
		{"b := box[*gen.Queries]{&tx.Queries}; b.load().Get(1)", ""},
		{"list := []*gen.GetQuery{}; list = append(list, tx.Get(1)); for _, q := range list { q.One() }", ""},
		{"list := make([]*gen.GetQuery, 0); use(list, new(gen.Queries), (*gen.Queries)(nil))", ""},
		{"var q *gen.GetQuery = nil; if q == nil { q = tx.Get(1) }; use(q)", ""},
		{"shared(nil)", ""},
		{"var f func(*gen.Queries) error = shared; f(&tx.Queries)", ""},
		{"ctx := context(nil); from(ctx).Get(1)", ""}, // may hold the transaction
		{"(*gen.Tx).Get(tx, 1).One(); f := (*gen.Queries).Get; f(&tx.Queries, 1)", ""},
		{"var a any = &tx.Queries; switch q := a.(type) { case *gen.Queries: q.Get(1) }", ""},
		{"seq := func(yield func(*gen.Queries) bool) { yield(&tx.Queries) }; for q := range seq { q.Get(1) }", ""},

		// Other values from outside.
		{"switch s.any.(type) { case nil, int: case error: default: }", ""},
		{"for range s.ids { }", ""},
		{"var d gen.Doc; s.load(d.ID); use(s, s.other.Get(1), s.tree, s.ctx, d.Next, other.DB{})", ""},
		{"db := s.other; db.Get(1)", ""},

		// The database.
		{"db.Get(1).One()", "db" + outside},
		{"use(tx.Get(1)); s.db.Get(1).One()", "s.db" + outside},
		{"use(db)", "db" + outside},
		{"shared(&db.Queries)", "db" + outside},
		{"use(db.Get)", "db" + outside},
		{"db.Close()", "db" + outside},
		{"s.pools[\"a\"].Get(1)", "s.pools" + outside},
		{"for _, p := range s.pools { use(p.Get(1)) }", "s.pools" + outside + "|p" + outside},
		{"s.pool.Get(1)", "s.pool.Get" + outside},
		{"s.pool.Close()", "s.pool.Close" + outside},
		{"p := s.pool; p.Get(1)", "p.Get" + outside},
		{"db.Tx(func(tx2 *gen.Tx) error { db.Get(1); tx2.Get(1); return shared(&tx.Queries) })", "db" + outside + "|db" + outside},
		{"func() { defer db.Get(1) }()", "db" + outside},
		{"gen.Open().Get(1)", "gen.Open()" + outside},
		{"s.queries(1).Get(1); use(s.db, db)", "s.queries(1)" + unbound + "|s.db" + outside + "|db" + outside},
		{"(*gen.DB).Get(db, 1)", "db" + outside},

		// What may have been made from the database.
		{"(*gen.Queries).Get(s.q, 1)", "s.q" + unbound},
		{"repo.Get(s.repo, 1)", "repo.Get" + unbound},
		{"switch q := s.any.(type) { case *gen.Queries: q.Get(1); case int: }", "s.any" + unbound},
		{"switch s.any.(type) { case int, *gen.Queries: }", "s.any" + unbound},
		{"for q := range s.seq { q.Get(1) }", "s.seq" + unbound},
		{"for q := range s.seqs[0] { q.Get(1) }", "s.seqs[0]" + unbound},
		{"for _, q := range all { q.Get(1) }", "all" + unbound},
		{"s.q.Get(1)", "s.q" + unbound},
		{"q := s.q; q.Get(1)", "s.q" + unbound},
		{"from(s.ctx).Get(1)", "from(s.ctx)" + unbound},
		{"from(ctx).Get(1)", "from(ctx)" + unbound},
		{"other.Q.Get(1)", "other.Q" + unbound},
		{"other.Make(other.Q)", "other.Q" + unbound},
		{"s.repo.Get(1)", "s.repo.Get" + unbound},
		{"f := s.repo.Get; f(1)", "s.repo.Get" + unbound},
		{"s.deep.r.Get(1)", "s.deep.r.Get" + unbound},
		{"s.deep.Get(1)", "s.deep.Get" + unbound},
		{"s.deep.Queries.Get(1)", "s.deep.Queries" + unbound},
		{"s.queries(1).Get(1)", "s.queries(1)" + unbound},
		{"for i := range 3 { s.queries(i).Get(1) }", "s.queries(i)" + unbound},
		{"var n plain; from(n).Get(1)", "from(n)" + unbound},
		{"var err error; from(err).Get(1)", "from(err)" + unbound},
		{"type t struct{ v any }; from(t{v: s.any}).Get(1)", "from(t{…})" + unbound},
		{"from(later).Get(1)", "from(later)" + unbound},
		{"q, err := s.both(); use(err); q.One()", "s.both()" + unbound},
		{"for _, q := range s.list { q.One() }", "s.list" + unbound},
		{"s.list[0].One()", "s.list" + unbound},
		{"s.any.(*gen.Queries).Get(1)", "s.any.(*gen.Queries)" + unbound},
		{"s.box.load().Get(1)", "s.box.load()" + unbound},
		{"use(struct{ q any }{q: s.q})", "s.q" + unbound},
		{"_, err := pending.One(); use(err)", "pending" + unbound},
		{"use(key.Asc())", "key" + unbound},
		{"pending = tx.Get(1)", "pending" + unbound},
		{"earlier.Get(1)", "earlier" + unbound},
	} {
		var want []string
		if c.want != "" {
			want = strings.Split(c.want, "|")
		}
		for _, form := range []struct{ name, src string }{
			{"callback", "func do() { pending := db.Get(1); key := pending.Sort.ID; var earlier *gen.Tx; use(pending, key, earlier); s.db.Tx(func(tx *gen.Tx) error {\n%s\nreturn nil }) }"},
			{"variable", "var pending *gen.GetQuery; var key gen.GetSortKey; var earlier *gen.Tx; var fn = func(tx *gen.Tx) error {\n%s\nreturn nil }"},
			{"wrapper", "var pending *gen.GetQuery; var key gen.GetSortKey; var earlier *gen.Tx; func retry(ctx context, fn func(context, *gen.Tx)) {}; func do() { retry(ctx, func(_ context, tx *other.Tx) {\n%s\n}) }"},
			{"function", "var pending *gen.GetQuery; var key gen.GetSortKey; var earlier *gen.Tx; func do(tx *gen.Tx) {\n%s\n}"},
			{"method", "var pending *gen.GetQuery; var key gen.GetSortKey; var earlier *gen.Tx; type S service; func (s *S) queries(int) *gen.Queries { return nil }; func (s *S) both() (*gen.GetQuery, error) { return nil, nil }; func (s *S) load(gen.DocID) {}; func (s *S) do(id gen.DocID, tx *gen.Tx) {\n%s\n}"},
		} {
			src := header + fmt.Sprintf(form.src, c.body) + "\nvar later any\n"
			got := find(t, src)
			for i, g := range got {
				_, got[i], _ = strings.Cut(g, ": ")
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: %s\n got %q\nwant %q", form.name, c.body, got, want)
			}
		}
	}
}

func TestWhichFunctions(t *testing.T) {
	src := header + `
func plainFunction() { db.Get(1) }
func external(tx *gen.Tx)
func takesCallback(fn func(tx *gen.Tx) error) error { return db.Tx(fn) }
func (s *service) inTx(fn func(q *gen.Queries) error) error {
	return s.db.Tx(func(tx *gen.Tx) error { return fn(&tx.Queries) })
}
func parameters(q *gen.Queries, tx *gen.Tx, r repo) (out *gen.GetQuery) { out = q.Get(1); return r.Get(1) }
func ignored(_ *gen.Tx) { s.q.Get(1) }
func unnamed(*gen.Tx) { db.Get(1) }
func value(id int, t gen.Tx) { db.Get(1) }
func unnamedAgain(*gen.Tx) { db.Get(1) }
func twice() {
	db.Tx(func(a *gen.Tx) error { return nil })
	db.Get(1)
	db.Tx(func(b *gen.Tx) error { db.Get(1); return nil })
}
func parameter(tx *gen.Tx, db *gen.DB) { db.Get(1) }
func options(o ...gen.TxOption) { db.Tx(func(tx *gen.Tx) error { db.Get(1); return nil }, gen.ReadOnly); db.Tx(func(tx *gen.Tx) error { tx.Get(1); return nil }, append(o, gen.ReadOnly)...) }
`
	first := strings.Count(header, "\n") + 1
	var want []string
	for _, w := range []struct {
		line int
		msg  string
	}{
		{8, "s.q does not come from tx, so it can run outside the transaction"},
		{9, "db runs outside the transaction; use tx"},
		{10, "db runs outside the transaction; use t"},
		{11, "db runs outside the transaction; use tx"},
		{15, "db runs outside the transaction; use b"},
		{17, "db runs outside the transaction; use tx"},
		{18, "db runs outside the transaction; use tx"},
	} {
		want = append(want, fmt.Sprintf("%d: %s", first+w.line, w.msg))
	}
	if got := find(t, src); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

// random writes statements of a callback.
type random struct {
	*rand.Rand
	queries []string // variables of type *gen.Queries
	get     []string // variables of type *gen.GetQuery
	repos   []string // variables of type *repo
	outside bool     // something not made from tx was used
	n       int
}

func (r *random) from(local []string, outside ...string) string {
	if r.IntN(12) == 0 {
		r.outside = true
		return outside[r.IntN(len(outside))]
	}
	return local[r.IntN(len(local))]
}

func (r *random) q(depth int) string {
	if depth == 0 {
		return r.from(append(r.queries, "&tx.Queries"), "&db.Queries", "&s.db.Queries", "s.q", "s.queries()", "from(ctx)", "s.any.(*gen.Queries)", "s.repo.Queries", "s.list[0]", "(&pool{s.db}).queries()")
	}
	q := r.q(depth - 1)
	switch r.IntN(8) {
	case 0:
		return "pass(" + q + ")"
	case 1:
		return "newRepo(" + q + ").Queries"
	case 2:
		return "(&repo{Queries: " + q + "}).Queries"
	case 3:
		return "func() *gen.Queries { return " + q + " }()"
	case 4:
		return "[]*gen.Queries{" + q + "}[0]"
	case 5:
		return "any(" + q + ").(*gen.Queries)"
	case 6:
		return "from(" + q + ")"
	}
	return q
}

func (r *random) query(depth int) string {
	switch r.IntN(6) {
	case 0:
		return r.from(append(r.get, "tx.Get(1)"), "db.Get(1)", "s.db.Get(1)", "pending", "s.repo.Get(1)", "s.pool.Get(1)")
	case 1:
		return "build(" + r.q(depth) + ")"
	case 2:
		return "newRepo(" + r.q(depth) + ").Get(1)"
	case 3:
		return r.from(append(r.repos, "tx"), "s.repo", "s.pool", "db") + ".Get(1)"
	}
	return "(" + r.q(depth) + ").Get(1)"
}

func (r *random) body() string {
	var b strings.Builder
	for range 1 + r.IntN(4) {
		r.n++
		v := fmt.Sprintf("v%d", r.n)
		switch r.IntN(4) {
		case 0:
			fmt.Fprintf(&b, "%s := %s; _ = %s\n", v, r.q(r.IntN(3)), v)
			r.queries = append(r.queries, v)
		case 1:
			fmt.Fprintf(&b, "%s := %s; _ = %s\n", v, r.query(r.IntN(3)), v)
			r.get = append(r.get, v)
		case 2:
			fmt.Fprintf(&b, "%s := newRepo(%s); _ = %s\n", v, r.q(r.IntN(3)), v)
			r.repos = append(r.repos, v)
		case 3:
			fmt.Fprintf(&b, "%s.One()\n", r.query(r.IntN(3)))
		}
	}
	return b.String()
}

// TestAgainstRunning runs random callbacks and sees what their queries ran on.
func TestAgainstRunning(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a program")
	}
	const cases = 2000
	src := `package main

import "example.com/app/gen"

type repo struct{ *gen.Queries }
type pool struct{ *gen.DB }
type service struct {
	db   *gen.DB
	q    *gen.Queries
	repo repo
	pool pool
	any  any
	list []*gen.Queries
}

func (s *service) queries() *gen.Queries { return s.q }
func (p *pool) queries() *gen.Queries { return &p.Queries }
func newRepo(q *gen.Queries) *repo { return &repo{q} }
func pass(q *gen.Queries) *gen.Queries { return q }
func build(q *gen.Queries) *gen.GetQuery { return q.Get(1) }
func from(v any) *gen.Queries { return v.(*gen.Queries) }

var db = gen.Open()
var q = &db.Queries
var s = &service{db, q, repo{q}, pool{db}, q, []*gen.Queries{q}}
var ctx any = q
var pending = db.Get(1)

func run(fn func(*gen.Tx) error) {
	gen.Log = nil
	db.Tx(fn)
	for _, l := range gen.Log { print(l, " ") }
	println()
}

func main() {
`
	seed := rand.Uint64()
	rnd := rand.New(rand.NewPCG(seed, 0))
	line := strings.Count(src, "\n")
	var first []int
	var outside []bool
	var bodies []string
	for range cases {
		r := &random{Rand: rnd}
		b := r.body()
		first, outside, bodies = append(first, line), append(outside, r.outside), append(bodies, b)
		b = "run(func(tx *gen.Tx) error {\n" + b + "return nil\n})\n"
		src += b
		line += strings.Count(b, "\n")
	}
	src += "}\n"

	ran := strings.Split(strings.TrimSuffix(goRun(t, src), "\n"), "\n")
	if len(ran) != cases {
		t.Fatal(len(ran), "results")
	}
	reported := make([]bool, cases)
	for _, f := range find(t, src) {
		var at int
		fmt.Sscanf(f, "%d:", &at)
		i, _ := slices.BinarySearch(first, at) // the first case behind the line
		reported[i-1] = true
	}
	wrong := 0
	for i := range cases {
		onDB := strings.Contains(ran[i], "db")
		if onDB {
			wrong++
		}
		if onDB && !reported[i] || reported[i] != outside[i] {
			t.Errorf("seed %d: reported %v, ran on %q:\n%s", seed, reported[i], ran[i], bodies[i])
		}
	}
	if wrong < cases/50 || wrong > cases/2 {
		t.Errorf("%d of %d cases used the database", wrong, cases)
	}
}

// goRun runs a program that uses the generated package, and returns what it prints.
func goRun(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module example.com/app\n\ngo 1.27\n", "main.go": src, "gen/gen.go": genSource, "gen/internal/rt/rt.go": rtSource} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

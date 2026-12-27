// Package property has tests that every database module runs: they make random
// queries, let sqlopt read them, and run them for random selections on a real
// database.
package property

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// DB is a database with a schema and rows.
type DB struct {
	Dialect check.Dialect
	Session check.Session
	// Run returns the rows as text. NULL is "NULL".
	Run func(sql string, args []any) ([][]string, error)
}

// Read parses and checks one query. Its tables need not be connected.
func (d DB) Read(src string, require map[string]string) (*check.Result, error) {
	return d.read(src, check.Options{Classes: schema.Classes{Require: require}, Unconnected: true})
}

func (d DB) read(src string, o check.Options) (*check.Result, error) {
	qs, err := query.Parse("q.sql", "-- name: Q :many\n"+src, query.Options{Lex: d.Dialect.Lex(), Require: o.Classes.Require, Aliases: o.Classes.Aliases, Through: o.Classes.Through, Guarded: o.Classes.Guarded})
	if err != nil {
		return nil, err
	}
	o.Placeholder, o.IDs, o.Sampled = d.Dialect.Placeholder(), schema.IDs{}, []string{"Q"}
	return check.Query(context.Background(), d.Session, "q.sql", qs[0], o)
}

// shape selects random fragments and sort keys.
func shape(r *rand.Rand, q *rt.Query) (on []bool, order []rt.Pick) {
	on = make([]bool, len(q.Frags))
	for i, f := range q.Frags {
		if i > 0 && !f.Sort && r.Intn(2) == 0 {
			for j := i; j != 0; j = q.Frags[j].Parent {
				on[j] = true
			}
		}
	}
	for i, f := range q.Frags {
		if f.Sort && (f.Parent == 0 || on[f.Parent]) && r.Intn(2) == 0 {
			order = append(order, rt.Pick{Frag: i, Desc: r.Intn(2) == 0})
		}
	}
	r.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	return on, order
}

// try renders and runs a query.
func (d DB) try(q *rt.Query, on []bool, order []rt.Pick, values map[string]any) ([][]string, error) {
	sql, params, err := rt.Render(q, on, order)
	if err != nil {
		return nil, err
	}
	var args []any
	for _, p := range params {
		args = append(args, values[q.Params[p]])
	}
	out, err := d.Run(sql, args)
	if err != nil {
		return nil, fmt.Errorf("%w\n%s", err, sql)
	}
	return out, nil
}

// execute is the same for a query that must not fail.
func (d DB) execute(t *testing.T, q *rt.Query, on []bool, order []rt.Pick, values map[string]any) [][]string {
	t.Helper()
	out, err := d.try(q, on, order, values)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// parallel runs a test at the same time as others, but not with -short: the
// mutation tester already runs several copies of the tests, and each database
// takes memory or connections.
func parallel(t *testing.T) {
	if !testing.Short() {
		t.Parallel()
	}
}

// ---- conditions, compared with Go ----

type row struct {
	id      int
	a, b, c bool
	n       int
}

// flags holds every combination of three booleans and n = 0..3. The columns that
// are called like keywords have the value of n too.
func flags() (rows []row, ddl string) {
	ddl = "CREATE TABLE t (id int PRIMARY KEY, a bool NOT NULL, b bool NOT NULL, c bool NOT NULL, n int NOT NULL, \"end\" int, \"offset\" int, \"set\" int, \"values\" int);\n" +
		"CREATE TABLE u (n int NOT NULL, k bool NOT NULL);\nINSERT INTO u VALUES (0, TRUE), (1, FALSE), (2, TRUE);\n"
	for i := range 32 {
		r := row{i + 1, i&1 != 0, i&2 != 0, i&4 != 0, i >> 3}
		rows = append(rows, r)
		ddl += fmt.Sprintf("INSERT INTO t VALUES (%d, %t, %t, %t, %d, %[5]d, %[5]d, %[5]d, %[5]d);\n", r.id, r.a, r.b, r.c, r.n)
	}
	return rows, ddl
}

// cond is a condition whose meaning is known without a database.
type cond struct {
	op   string // "", AND, OR
	kids []*cond
	text string
	eval func(row) bool
	frag string
}

var atoms = []cond{
	{text: "t.a", eval: func(r row) bool { return r.a }},
	{text: "NOT t.b", eval: func(r row) bool { return !r.b }},
	{text: "t.a = t.c", eval: func(r row) bool { return r.a == r.c }},
	{text: "t.n BETWEEN 1 AND 2", eval: func(r row) bool { return r.n >= 1 && r.n <= 2 }},
	{text: "t.n NOT BETWEEN 1 AND 1 + 1", eval: func(r row) bool { return r.n < 1 || r.n > 2 }},
	{text: "CASE WHEN t.a AND t.b OR t.n BETWEEN 0 AND 0 THEN t.c ELSE t.n = 1 END", eval: func(r row) bool {
		if r.a && r.b || r.n == 0 {
			return r.c
		}
		return r.n == 1
	}},
	{text: "' AND (' <> ' OR ''' /* AND ( */", eval: func(row) bool { return true }},
	{text: "(t.a OR t.b AND t.c)", eval: func(r row) bool { return r.a || r.b && r.c }},
	{text: "t.n IN (0, 3)", eval: func(r row) bool { return r.n == 0 || r.n == 3 }},
	{text: "EXISTS (SELECT 1 FROM u WHERE u.n = t.n AND u.k)", eval: func(r row) bool { return r.n == 0 || r.n == 2 }},
	{text: "t.n = :one -- AND ' (", eval: func(r row) bool { return r.n == 1 }},
	{text: "t.n < :two", eval: func(r row) bool { return r.n < 2 }},
	{text: "t.a IS DISTINCT FROM t.b", eval: func(r row) bool { return r.a != r.b }},
	{text: "\"end\" = 1", eval: func(r row) bool { return r.n == 1 }},
	{text: "\"offset\" BETWEEN 1 AND \"values\"", eval: func(r row) bool { return r.n >= 1 }},
	{text: "2 = \"set\"", eval: func(r row) bool { return r.n == 2 }},
}

// onlyPostgres and onlyLite are conditions that the other one cannot read.
var (
	onlyPostgres = []cond{
		{text: "$$ OR $$ = ' OR '", eval: func(row) bool { return true }},
		{text: "set = 1", eval: func(r row) bool { return r.n == 1 }},
		{text: "1 <= values", eval: func(r row) bool { return r.n >= 1 }},
		{text: "t.end = t.offset", eval: func(row) bool { return true }},
	}
	onlyLite = []cond{
		{text: "end = 1", eval: func(r row) bool { return r.n == 1 }},
		{text: "2 > offset", eval: func(r row) bool { return r.n < 2 }},
		{text: "CASE WHEN end = 1 THEN t.a ELSE offset = 0 END", eval: func(r row) bool { return r.n == 1 && r.a || r.n == 0 }},
		{text: "t.n BETWEEN t.n BETWEEN 0 AND 1 AND 2", eval: func(r row) bool { return r.n == 1 || r.n == 2 }},
	}
)

type condGen struct {
	atoms []cond
	r     *rand.Rand
	frags int
}

func (g *condGen) tree(op string, depth int) *cond {
	n := &cond{op: op}
	for range 2 + g.r.Intn(3) {
		var k *cond
		if depth > 0 && g.r.Intn(3) == 0 {
			k = g.tree(map[string]string{"AND": "OR", "OR": "AND"}[op], depth-1)
		} else {
			a := g.atoms[g.r.Intn(len(g.atoms))]
			k = &a
		}
		if g.frags < 6 && g.r.Intn(3) == 0 {
			g.frags++
			k.frag = fmt.Sprintf("F%d", g.frags)
		}
		n.kids = append(n.kids, k)
	}
	return n
}

func (g *condGen) sql(n *cond) string {
	if n.op == "" {
		return n.text
	}
	var b strings.Builder
	for i, k := range n.kids {
		mark, text := "", g.sql(k)
		if k.frag != "" {
			mark = "\n-- @opt " + k.frag + "\n"
		}
		if k.op != "" {
			text = "(" + text + "\n)"
		}
		switch {
		case i == 0:
			b.WriteString(mark + text)
		case g.r.Intn(2) == 0:
			b.WriteString("\n" + mark + n.op + " " + text)
		default:
			b.WriteString("\n" + n.op + " " + mark + text)
		}
	}
	return b.String()
}

func (n *cond) holds(r row, on map[string]bool) bool {
	if n.op == "" {
		return n.eval(r)
	}
	out := n.op == "AND"
	for _, k := range n.kids {
		if k.frag != "" && !on[k.frag] {
			continue
		}
		if v := k.holds(r, on); n.op == "AND" {
			out = out && v
		} else {
			out = out || v
		}
	}
	return out
}

// Conditions runs random conditions for random selections and sort keys. Rows and
// their order must be what a plain Go evaluation gives.
func Conditions(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	rows, ddl := flags()
	d := open(ddl)
	list := slices.Concat(atoms, onlyLite)
	if d.Dialect.Lex().DollarQuotes {
		list = slices.Concat(atoms, onlyPostgres)
	}
	r := rand.New(rand.NewSource(1))
	n, accepted := 600, 0
	if testing.Short() {
		n = 40
	}
	for range n {
		g := &condGen{atoms: list, r: r}
		tree := g.tree([]string{"AND", "AND", "OR"}[r.Intn(3)], 3)
		src := "SELECT t.id FROM t WHERE " + g.sql(tree) + "\nORDER BY\n-- @sort N\nt.n,\n-- @sort A\nt.a,\nt.id"
		res, err := d.Read(src, nil)
		if err != nil {
			if !strings.Contains(err.Error(), "inside an OR") {
				t.Fatalf("%v\n%s", err, src)
			}
			continue // rule G4
		}
		accepted++
		q := res.Template(d.Dialect.Placeholder())
		for range 10 {
			on, order := shape(r, q)
			names := map[string]bool{}
			for i := range on {
				names[q.Frags[i].Name] = on[i]
			}
			var want []string
			var match []row
			for _, x := range rows {
				if tree.holds(x, names) {
					match = append(match, x)
				}
			}
			slices.SortStableFunc(match, func(x, y row) int {
				for _, p := range order {
					c := x.n - y.n
					if q.Frags[p.Frag].Name == "A" {
						c = 0
						if x.a != y.a {
							c = map[bool]int{true: 1, false: -1}[x.a]
						}
					}
					if p.Desc {
						c = -c
					}
					if c != 0 {
						return c
					}
				}
				return x.id - y.id
			})
			for _, x := range match {
				want = append(want, fmt.Sprint(x.id))
			}
			var got []string
			for _, x := range d.execute(t, q, on, order, map[string]any{"one": 1, "two": 2}) {
				got = append(got, x[0])
			}
			if !slices.Equal(got, want) {
				t.Fatalf("select %v, sort %v\ngot  %v\nwant %v\n%s", names, order, got, want, src)
			}
		}
	}
	if accepted < n/4 {
		t.Errorf("only %d of %d accepted", accepted, n)
	}
}

// ---- statements with joins and a tenant ----

func world() string {
	null := func(n int) string { // NULL for 0
		if n == 0 {
			return "NULL"
		}
		return fmt.Sprint(n)
	}
	ddl := "CREATE TABLE docs (id int PRIMARY KEY NOT NULL, org int NOT NULL, owner int NOT NULL, up int);\n" +
		"CREATE TABLE people (id int PRIMARY KEY NOT NULL, boss int, name text NOT NULL);\n" +
		"CREATE TABLE marks (doc int NOT NULL, person int NOT NULL, at int);\n"
	for i := range 16 {
		ddl += fmt.Sprintf("INSERT INTO docs VALUES (%d, %d, %d, %s);\n", i, i%2, i%4, null(i%5))
	}
	for i := 1; i <= 4; i++ {
		ddl += fmt.Sprintf("INSERT INTO people VALUES (%d, %s, 'p%d');\n", i, null(i%3), i%2)
	}
	for i := range 12 {
		ddl += fmt.Sprintf("INSERT INTO marks VALUES (%d, %d, %s);\n", i%7, i%5, null(i%4))
	}
	return ddl
}

var tables = map[string][]string{"docs": {"id", "org", "owner", "up"}, "people": {"id", "boss"}, "marks": {"doc", "person", "at"}}

type stmtGen struct {
	bare    bool // the database allows columns next to aggregates
	r       *rand.Rand
	n       int
	columns []string // that can be selected: always there
	frags   int
}

func (g *stmtGen) pick(list ...string) string { return list[g.r.Intn(len(list))] }

func (g *stmtGen) mark(percent int) string {
	if g.frags < 5 && g.r.Intn(100) < percent {
		g.frags++
		return fmt.Sprintf("\n-- @opt F%d\n", g.frags)
	}
	return "\n"
}

// relation returns a relation and its columns.
func (g *stmtGen) relation(depth int) (sql, alias string, cols []string, tenant bool) {
	g.n++
	alias = fmt.Sprintf("a%d", g.n)
	if depth > 0 && g.r.Intn(4) == 0 {
		in := &stmtGen{bare: g.bare, r: g.r, n: g.n * 10, frags: 9}
		sql, names := in.sel(depth - 1)
		if g.r.Intn(4) == 0 {
			sql += " UNION ALL " + sql
		}
		return "(" + sql + ") " + alias, alias, names, false
	}
	table := g.pick("docs", "people", "marks")
	return table + " " + alias, alias, tables[table], table == "docs"
}

// value returns an item of a select list. all are the columns at hand.
func (g *stmtGen) value(all []string) string {
	n := g.r.Intn(20)
	if n < 2 { // one value from a subquery, which may find no row
		g.n++
		table := g.pick("people", "marks")
		alias, cols := fmt.Sprintf("v%d", g.n), tables[table]
		value := alias + "." + g.pick(cols...)
		if g.r.Intn(3) == 0 { // a column of the query around it
			value = g.pick(all...)
		}
		return "(SELECT " + value + " FROM " + table + " " + alias + " WHERE " + alias + "." + g.pick(cols...) + " = " + g.pick(append(all, "99")...) + " LIMIT 1)"
	}
	if n < 4 && g.bare {
		return g.pick("CAST(max("+g.pick(all...)+") AS INTEGER)", "count(*)", "CAST((SELECT max("+g.pick(all...)+")) AS INTEGER)")
	}
	return g.pick(all...)
}

// sel returns a SELECT and the names of its columns.
func (g *stmtGen) sel(depth int) (sql string, names []string) {
	rel, alias, cols, tenant := g.relation(depth)
	var all, where []string // columns that are always there
	use := func(alias string, cols []string) {
		for _, c := range cols {
			all = append(all, alias+"."+c)
		}
	}
	use(alias, cols)
	from := rel
	if tenant {
		where = append(where, alias+".org = :org")
	}
	for range g.r.Intn(3) {
		rel, alias, cols, tenant := g.relation(depth)
		kind := g.pick("JOIN", "LEFT JOIN", "RIGHT JOIN", "FULL JOIN")
		mark := "\n"
		if kind == "JOIN" || kind == "LEFT JOIN" {
			mark = g.mark(40)
		}
		on := alias + "." + g.pick(cols...) + " = " + g.pick(all...)
		if kind == "FULL JOIN" && tenant {
			continue // cannot be filtered in a way that sqlopt accepts
		}
		if tenant {
			if kind == "RIGHT JOIN" {
				where = append(where, alias+".org = :org")
			} else {
				on += " AND " + alias + ".org = :org"
			}
		}
		from += mark + kind + " " + rel + " ON " + on
		if mark == "\n" {
			use(alias, cols)
		}
	}
	for range g.r.Intn(3) {
		where = append(where, g.mark(50)+g.pick(all...)+g.pick(" = ", " < ", " <> ")+g.pick("1", "2", ":p", g.pick(all...)))
	}
	sql = "SELECT "
	for i := range 1 + g.r.Intn(4) {
		if i > 0 {
			sql += ", "
		}
		name := fmt.Sprintf("c%d", i)
		names = append(names, name)
		sql += g.value(all) + " AS " + name
	}
	sql += " FROM " + from
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	return sql, names
}

// Statements checks that a result column that is said to be never NULL
// is never NULL, whatever is selected. It also runs the comparison with the
// database's own reading, and prepares every combination.
func Statements(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	d := open(world())
	bare := d.Dialect.Lex().BareColumns
	r := rand.New(rand.NewSource(2))
	n, accepted, notNull, nulls := 1500, 0, 0, 0
	if testing.Short() {
		n = 60
	}
	for range n {
		g := &stmtGen{bare: bare, r: r}
		src, _ := g.sel(2)
		res, err := d.Read(src, map[string]string{"docs": "org"})
		if err != nil {
			// Aliases of an optional JOIN used elsewhere, a type that nobody knows, or
			// org compared with :p as well, and nothing else.
			for _, ok := range []string{"comes from the optional JOIN", "needs both", "needs the condition", "cannot tell the type", "about two tenants, :org and :p"} {
				if strings.Contains(err.Error(), ok) {
					err = nil
					break
				}
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, src)
			}
			continue
		}
		accepted++
		q := res.Template(d.Dialect.Placeholder())
		for range 4 {
			on, _ := shape(r, q)
			for _, line := range d.execute(t, q, on, nil, map[string]any{"org": 1, "p": 3}) {
				for i, v := range line {
					switch {
					case v == "NULL" && res.Columns[i].NotNull:
						t.Fatalf("column %d is NULL\n%s", i, src)
					case v == "NULL":
						nulls++
					case res.Columns[i].NotNull:
						notNull++
					}
				}
			}
		}
	}
	if accepted < n/2 || notNull < n || nulls < n {
		t.Errorf("%d of %d accepted, %d values said to be never NULL, %d NULL", accepted, n, notNull, nulls)
	}
}

// Permissions checks P1, P2 and P3 on rows: a required condition holds
// for each of them, without a permission there is none, and forgetting a
// permission never shows more.
func Permissions(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	d := open(world())
	r := rand.New(rand.NewSource(3))
	permissions := []string{
		"d.owner = :me", "d.up IS NULL", "d.id IN (SELECT m.doc FROM marks m WHERE m.person = :me)", "TRUE", "d.up = :me",
		"EXISTS (SELECT 1 FROM docs e WHERE e.org = :org AND e.id = d.up AND (\n-- @opt Deep\ne.owner = :me\n-- @opt Deeper\nOR e.up IS NULL\n))",
	}
	n := 150
	if testing.Short() {
		n = 10
	}
	for range n {
		var group []string
		for i, p := range r.Perm(len(permissions))[:2+r.Intn(4)] {
			group = append(group, fmt.Sprintf("\n-- @opt P%d\n%s", i, permissions[p]))
		}
		src := "SELECT d.id, d.org FROM docs d\n-- @opt J\nJOIN people p ON p.id = d.owner\nWHERE d.org = :org AND (" + strings.Join(group, "\nOR ") + "\n)\n-- @opt F\nAND p.boss IS NOT NULL"
		res, err := d.Read(src, map[string]string{"docs": "org"})
		if err != nil {
			t.Fatalf("%v\n%s", err, src)
		}
		q := res.Template(d.Dialect.Placeholder())
		permission := func(i int) bool { return strings.HasPrefix(q.Frags[i].Name, "P") }
		values := map[string]any{"org": r.Intn(2), "me": r.Intn(5)}
		run := func(on []bool) []string {
			var ids []string
			for _, x := range d.execute(t, q, on, nil, values) {
				if x[1] != fmt.Sprint(values["org"]) {
					t.Fatalf("a row of organization %s for organization %v\n%s", x[1], values["org"], src)
				}
				ids = append(ids, x[0])
			}
			return ids
		}
		on, _ := shape(r, q)
		all := run(on)
		none := slices.Clone(on)
		for i := range on {
			if !on[i] || !permission(i) && !strings.HasPrefix(q.Frags[i].Name, "Deep") {
				continue
			}
			none[i] = false
			less := slices.Clone(on)
			less[i] = false
			for j := range less {
				less[j] = less[j] && (q.Frags[j].Parent == 0 || less[q.Frags[j].Parent])
			}
			for _, id := range run(less) {
				if !slices.Contains(all, id) {
					t.Fatalf("without %s, document %s appears\n%s", q.Frags[i].Name, id, src)
				}
			}
		}
		if got := run(none); len(got) > 0 {
			t.Fatalf("no permission, but documents %v\n%s", got, src)
		}
	}
}

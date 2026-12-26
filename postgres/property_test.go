package postgres

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// These tests make random queries, let sqlopt read them, and run them for
// random selections on a real database.

// read parses and checks one query.
func read(t *testing.T, s check.Session, src string, require map[string]string) (*check.Result, error) {
	t.Helper()
	qs, err := query.Parse("q.sql", "-- name: Q :many\n"+src, query.Options{Lex: Dialect{}.Lex(), Require: require})
	if err != nil {
		return nil, err
	}
	return check.Query(ctx, s, "q.sql", qs[0], check.Options{Placeholder: "$", Require: require, IDs: schema.IDs{}, Sampled: []string{"Q"}})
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

// execute renders and runs a query. NULL is the string "NULL".
func execute(t *testing.T, s *session, q *rt.Query, on []bool, order []rt.Pick, values map[string]any) [][]string {
	t.Helper()
	sql, params, err := rt.Render(q, on, order)
	if err != nil {
		t.Fatal(err)
	}
	args := []any{pgx.QueryExecModeExec}
	for _, p := range params {
		args = append(args, values[q.Params[p]])
	}
	rows, err := s.conn.Query(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]string, error) {
		v, err := row.Values()
		line := make([]string, len(v))
		for i, x := range v {
			if line[i] = fmt.Sprint(x); x == nil {
				line[i] = "NULL"
			}
		}
		return line, err
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return out
}

// ---- conditions, compared with Go ----

type row struct {
	id      int
	a, b, c bool
	n       int
}

// flags holds every combination of three booleans and n = 0..3.
func flags() (rows []row, ddl string) {
	ddl = "CREATE TABLE t (id int PRIMARY KEY, a bool NOT NULL, b bool NOT NULL, c bool NOT NULL, n int NOT NULL);\n" +
		"CREATE TABLE u (n int NOT NULL, k bool NOT NULL);\nINSERT INTO u VALUES (0, TRUE), (1, FALSE), (2, TRUE);\n"
	for i := range 32 {
		r := row{i + 1, i&1 != 0, i&2 != 0, i&4 != 0, i >> 3}
		rows = append(rows, r)
		ddl += fmt.Sprintf("INSERT INTO t VALUES (%d, %t, %t, %t, %d);\n", r.id, r.a, r.b, r.c, r.n)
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
	{text: "$$ OR $$ = ' OR '", eval: func(row) bool { return true }},
	{text: "(t.a OR t.b AND t.c)", eval: func(r row) bool { return r.a || r.b && r.c }},
	{text: "t.n IN (0, 3)", eval: func(r row) bool { return r.n == 0 || r.n == 3 }},
	{text: "EXISTS (SELECT 1 FROM u WHERE u.n = t.n AND u.k)", eval: func(r row) bool { return r.n == 0 || r.n == 2 }},
	{text: "t.n = :one -- AND ' (", eval: func(r row) bool { return r.n == 1 }},
	{text: "t.n < :two", eval: func(r row) bool { return r.n < 2 }},
}

type condGen struct {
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
			a := atoms[g.r.Intn(len(atoms))]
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

func TestConditions(t *testing.T) {
	rows, ddl := flags()
	s := open(t, ddl)
	r := rand.New(rand.NewSource(1))
	n, accepted := 600, 0
	if testing.Short() {
		n = 40
	}
	for range n {
		g := &condGen{r: r}
		tree := g.tree([]string{"AND", "AND", "OR"}[r.Intn(3)], 3)
		src := "SELECT t.id FROM t WHERE " + g.sql(tree) + "\nORDER BY\n-- @sort N\nt.n,\n-- @sort A\nt.a,\nt.id"
		res, err := read(t, s, src, nil)
		if err != nil {
			if !strings.Contains(err.Error(), "inside an OR") {
				t.Fatalf("%v\n%s", err, src)
			}
			continue // rule G4
		}
		accepted++
		q := res.Template("$")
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
			for _, x := range execute(t, s, q, on, order, map[string]any{"one": 1, "two": 2}) {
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

const world = `
CREATE TABLE docs (id int PRIMARY KEY, org int NOT NULL, owner int NOT NULL, up int);
CREATE TABLE people (id int PRIMARY KEY, boss int, name text NOT NULL);
CREATE TABLE marks (doc int NOT NULL, person int NOT NULL, at int);
INSERT INTO docs SELECT i, i % 2, i % 4, nullif(i % 5, 0) FROM generate_series(0, 15) i;
INSERT INTO people SELECT i, nullif(i % 3, 0), 'p' || i % 2 FROM generate_series(1, 4) i;
INSERT INTO marks SELECT i % 7, i % 5, nullif(i % 4, 0) FROM generate_series(0, 11) i;
`

var tables = map[string][]string{"docs": {"id", "org", "owner", "up"}, "people": {"id", "boss"}, "marks": {"doc", "person", "at"}}

type stmtGen struct {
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
		in := &stmtGen{r: g.r, n: g.n * 10, frags: 9}
		sql, names := in.sel(depth - 1)
		if g.r.Intn(4) == 0 {
			sql += " UNION ALL " + sql
		}
		return "(" + sql + ") " + alias, alias, names, false
	}
	table := g.pick("docs", "people", "marks")
	return table + " " + alias, alias, tables[table], table == "docs"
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
		sql += g.pick(all...) + " AS " + name
	}
	sql += " FROM " + from
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	return sql, names
}

// TestStatements checks that a result column that is said to be never NULL
// is never NULL, whatever is selected. It also runs the comparison with the
// database's own reading, and prepares every combination.
func TestStatements(t *testing.T) {
	s := open(t, world)
	r := rand.New(rand.NewSource(2))
	n, accepted, notNull, nulls := 1500, 0, 0, 0
	if testing.Short() {
		n = 60
	}
	for range n {
		g := &stmtGen{r: r}
		src, _ := g.sel(2)
		res, err := read(t, s, src, map[string]string{"docs": "org"})
		if err != nil {
			// Aliases of an optional JOIN used elsewhere, and nothing else.
			for _, ok := range []string{"comes from the optional JOIN", "needs both", "needs the condition"} {
				if strings.Contains(err.Error(), ok) {
					err = nil
				}
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, src)
			}
			continue
		}
		accepted++
		q := res.Template("$")
		for range 4 {
			on, _ := shape(r, q)
			for _, line := range execute(t, s, q, on, nil, map[string]any{"org": 1, "p": 3}) {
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

// TestPermissions checks P1, P2 and P3 on rows: a required condition holds
// for each of them, without a permission there is none, and forgetting a
// permission never shows more.
func TestPermissions(t *testing.T) {
	s := open(t, world)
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
		res, err := read(t, s, src, map[string]string{"docs": "org"})
		if err != nil {
			t.Fatalf("%v\n%s", err, src)
		}
		q := res.Template("$")
		permission := func(i int) bool { return strings.HasPrefix(q.Frags[i].Name, "P") }
		values := map[string]any{"org": r.Intn(2), "me": r.Intn(5)}
		run := func(on []bool) []string {
			var ids []string
			for _, x := range execute(t, s, q, on, nil, values) {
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

func open(t *testing.T, ddl string) *session {
	t.Helper()
	s, err := Dialect{DSN: dsn(t)}.Open(context.Background(), ddl)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s.(*session)
}

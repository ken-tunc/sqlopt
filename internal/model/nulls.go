package model

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
)

// NullTables are the tables of the queries that NewNulls makes. No column is
// ever NULL in them.
var NullTables = []string{"n0", "n1", "n2", "n3", "n4"}

// NullSchema has the tables with a few rows, or none.
func NullSchema(r *rand.Rand) string {
	var b strings.Builder
	for _, t := range NullTables {
		fmt.Fprintf(&b, "CREATE TABLE %s (id int NOT NULL, a int NOT NULL);\n", t)
		for range r.Intn(5) {
			fmt.Fprintf(&b, "INSERT INTO %s VALUES (%d, %d);\n", t, r.Intn(2), r.Intn(2))
		}
	}
	return b.String()
}

// Nulls is a random query with joins in any order and nesting, written twice: as
// SQL and as input for the model of proofs/Nulls.lean.
type Nulls struct {
	SQL  string
	Tree string
	// Comma: there is a comma next to other joins. Databases do not agree on what
	// belongs together then, so sqlopt may be more cautious than the model.
	Comma bool
}

type nullGen struct {
	r     *rand.Rand
	lite  bool // only what SQLite runs too
	outer int  // how many joins are outer joins, in percent
	alias int
	marks int
	ctes  []string // trees, for w1, w2, ...
	comma bool
	quiet int // above 0 where markers are rejected
}

// source is a FROM or a part of it.
type source struct {
	both
	always []string // its aliases without a marker
}

// comma returns s, t. Every other join binds tighter.
func (s source) comma(t source) source {
	if s.sql == "" {
		return t
	}
	return source{both{s.sql + ", " + t.sql, " j - inner" + s.tree + t.tree + " 0"}, slices.Concat(s.always, t.always)}
}

// NewNulls makes a query with two columns. With portable set it runs on every
// database, else on PostgreSQL.
func NewNulls(r *rand.Rand, portable bool) Nulls {
	g := &nullGen{r: r, lite: portable, outer: 10 + r.Intn(60)}
	var bodies []string
	for range r.Intn(3) {
		q := g.query(nil, 1)
		bodies, g.ctes = append(bodies, q.sql), append(g.ctes, q.tree)
	}
	q := g.query(nil, 2)
	with, rest := "", q.sql
	for i := len(bodies) - 1; i >= 0; i-- { // the model does not have those that nobody reads
		if name := fmt.Sprintf("w%d AS ", i+1); strings.Contains(with+rest, name) {
			sep := ""
			if with != "" {
				sep = ", "
			}
			with = name + "(" + bodies[i] + ")" + sep + with
		}
	}
	if with != "" {
		with = "WITH " + with + " "
	}
	return Nulls{SQL: with + rest, Tree: strings.TrimSpace(q.tree), Comma: g.comma}
}

func (g *nullGen) chance(percent int) bool    { return g.r.Intn(100) < percent }
func (g *nullGen) pick(list ...string) string { return list[g.r.Intn(len(list))] }
func (g *nullGen) column(x string) string     { return "x" + x + "." + g.pick("id", "a") }

// query returns a SELECT, or two with UNION or the like.
func (g *nullGen) query(outer []string, depth int) both {
	a := g.sel(outer, depth)
	if !g.chance(8) {
		return a
	}
	b := g.sel(outer, depth-1)
	if !g.lite && g.chance(30) {
		b.sql = "(" + b.sql + ")"
	}
	return both{a.sql + g.pick(" UNION ALL ", " INTERSECT ", " EXCEPT ") + b.sql, " U" + a.tree + b.tree}
}

func (g *nullGen) sel(outer []string, depth int) both {
	from := source{both: both{"", " 1"}}
	if len(outer) == 0 || g.chance(90) { // else SELECT without FROM
		from = g.joins(outer, 1+g.r.Intn(3), depth, true)
		from.sql = " FROM " + from.sql
	}
	all := append(slices.Clone(from.always), outer...)
	wh := both{"", " 0"}
	if g.chance(40) {
		wh = g.cond(all, depth)
		wh.sql = " WHERE " + wh.sql
	}
	if len(from.always) > 0 && g.chance(10) {
		x := g.column(g.pick(from.always...))
		return both{"SELECT CAST(max(" + x + ") AS INTEGER) AS id, CAST(count(*) AS INTEGER) AS a" + from.sql + wh.sql, " S" + from.tree + wh.tree + " 2 x 0 x 0 s"}
	}
	list, tree := "", " 2"
	for _, name := range []string{"id", "a"} {
		if list != "" {
			list += ", "
		}
		if depth > 0 && g.chance(7) {
			q := g.scalar(all, depth-1)
			list, tree = list+"CAST(("+q.sql+") AS INTEGER)", tree+" x 1"+q.tree
		} else {
			x, c := g.pick(all...), g.r.Intn(2)
			list, tree = list+"x"+x+"."+[]string{"id", "a"}[c], tree+fmt.Sprintf(" c %s %d", x, c)
		}
		list += " AS " + name
	}
	head, tail := "SELECT ", ""
	switch g.r.Intn(8) {
	case 0:
		head = "SELECT DISTINCT "
	case 1:
		if !strings.Contains(tree, "x") {
			tail = " GROUP BY 1, 2"
		}
	}
	return both{head + list + from.sql + wh.sql + tail, " S" + from.tree + wh.tree + tree + " e"}
}

// scalar returns a SELECT with one row and one column.
func (g *nullGen) scalar(outer []string, depth int) both {
	g.quiet++
	from := g.joins(outer, 1+g.r.Intn(2), depth, true)
	g.quiet--
	return both{"SELECT " + g.pick("count(*)", "max("+g.column(g.pick(from.always...))+")") + " FROM " + from.sql,
		" S" + from.tree + " 0 1 x 0 s"}
}

// joins returns k relations and the joins between them. outer are the aliases
// that a LATERAL may use. With commas set, there may be some.
func (g *nullGen) joins(outer []string, k, depth int, commas bool) source {
	left := g.operand(outer, k-1, depth, "")
	plain := left.tree[:3] == " r " // one relation
	before := source{}              // what is in front of the last comma, which an ON does not see
	comma, others, marked := false, false, false
	for i := 1; i < k; i++ {
		kind := "inner"
		if g.chance(g.outer) {
			kind = g.pick("left", "right", "full")
		}
		lateral := ""
		inside := outer
		if !g.lite && kind != "right" && kind != "full" && depth > 0 && g.chance(15) {
			inside, lateral = slices.Concat(before.always, left.always, outer), "LATERAL "
		}
		word := map[string]string{"inner": g.pick(" JOIN ", " INNER JOIN "), "left": g.pick(" LEFT JOIN ", " LEFT OUTER JOIN "),
			"right": g.pick(" RIGHT JOIN ", " RIGHT OUTER JOIN "), "full": g.pick(" FULL JOIN ", " FULL OUTER JOIN ")}[kind]
		mark, m := "", " -"
		if g.quiet == 0 && (kind == "inner" || kind == "left") && g.chance(25) {
			g.marks++
			marked = true
			mark, m = fmt.Sprintf("\n-- @opt M%d\n", g.marks), fmt.Sprintf(" %d", g.marks)
		}
		right := g.operand(inside, k-1-i, depth, lateral)
		on := both{"", " 0"}
		x, y := g.pick(left.always...), g.pick(right.always...)
		switch {
		case kind == "inner" && mark == "" && g.chance(25):
			if word = " CROSS JOIN "; commas && !marked && g.chance(50) { // no comma after an optional JOIN
				word = ", "
			}
		case !g.lite && plain && i == 1 && right.tree[:3] == " r " && g.chance(15):
			on.sql = " USING (" + g.pick("id", "a") + ")"
		case kind == "full" || g.chance(50): // PostgreSQL cannot run every condition of a FULL JOIN
			on.sql = " ON " + g.column(x) + " = " + g.column(y)
		default:
			on = g.cond(slices.Concat(left.always, right.always, outer), min(depth, 1))
			on.sql = " ON " + on.sql
		}
		if word == ", " {
			comma = true
			before, left = before.comma(left), right
			continue
		}
		others = true
		left.sql += mark + word + right.sql + on.sql
		left.tree = " j" + m + " " + kind + left.tree + right.tree + on.tree
		if mark == "" {
			left.always = append(left.always, right.always...)
		}
	}
	g.comma = g.comma || comma && others
	return before.comma(left)
}

// operand returns one side of a join: a relation, or up to n more in parentheses.
func (g *nullGen) operand(outer []string, n, depth int, lateral string) source {
	if n > 0 && lateral == "" && g.chance(30) {
		g.quiet++
		s := g.joins(outer, 2+g.r.Intn(2), depth-1, false)
		g.quiet--
		s.sql = "(" + s.sql + ")"
		return s
	}
	g.alias++
	x := fmt.Sprint(g.alias)
	s := source{always: []string{x}}
	if lateral == "" && g.lite {
		outer = nil // SQLite does not see the relations around it in a FROM
	}
	switch {
	case lateral != "" || depth > 0 && g.chance(15):
		q := g.query(outer, depth-1)
		s.both = both{lateral + "(" + q.sql + ") AS x" + x, " q" + q.tree}
	case len(g.ctes) > 0 && g.chance(12):
		i := g.r.Intn(len(g.ctes))
		s.both = both{fmt.Sprintf("w%d AS x%s", i+1, x), " w" + g.ctes[i]}
	case !g.lite && g.chance(5):
		s.both = both{"generate_series(1, 2) WITH ORDINALITY AS x" + x + "(id, a)", " f"}
	default:
		t := g.r.Intn(len(NullTables))
		s.both = both{NullTables[t] + " AS x" + x, fmt.Sprintf(" t %d", t)}
	}
	s.tree = " r " + x + s.tree
	return s
}

func (g *nullGen) cond(all []string, depth int) both {
	x := g.column(g.pick(all...))
	if depth > 0 && g.chance(12) {
		g.quiet++
		q := g.query(all, depth-1)
		g.quiet--
		return both{g.pick("EXISTS (", "NOT EXISTS (", "("+x+", "+x+") IN (") + q.sql + ")", " 1" + q.tree}
	}
	switch g.r.Intn(4) {
	case 0:
		return both{x + " IS NULL", " 0"}
	case 1:
		return both{"(" + x + g.pick(" = ", " < ") + "1 OR " + g.column(g.pick(all...)) + " IS NOT NULL)", " 0"}
	}
	return both{x + g.pick(" = ", " <> ", " >= ") + g.pick("0", "1", g.column(g.pick(all...))), " 0"}
}

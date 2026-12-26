package model

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
)

// Whole is a random query, written twice: as SQL and as input for the model of
// proofs/Query.lean. docs and notes are listed tables with the column org, misc
// is not listed. Each has the columns org and a.
type Whole struct {
	SQL  string
	Tree string
	// Or has the names that mark conditions of an OR, without the N.
	Or []string
	// Limited: a LIMIT may pick other rows if there are more to pick from.
	// Counted: the query itself has an aggregate, or a value in its select list.
	Limited, Counted bool
}

// Listed is the option Require for these queries, and Schema has their tables.
var Listed = map[string]string{"docs": "org", "notes": "org"}

const Schema = `CREATE TABLE docs (org int, a int);
CREATE TABLE notes (org int, a int);
CREATE TABLE misc (org int, a int);
`

var tables = []string{"docs", "notes", "misc"} // the first two are listed

type wholeGen struct {
	r       *rand.Rand
	strict  bool // only SQL that every database runs
	alias   int
	names   int
	or      map[string]bool
	ctes    []string // trees, for w1, w2, ...
	limited bool
	size    int // conditions so far
	quiet   int // above 0 where markers are rejected, so few are written
	inOR    int // the same for markers that are not on conditions of an OR
}

// NewWhole makes a query with one or two columns. With portable set it runs on
// every database.
func NewWhole(r *rand.Rand, portable bool) Whole {
	g := &wholeGen{r: r, strict: portable, or: map[string]bool{}}
	var bodies []string
	var or []map[string]bool // for every body
	for range r.Intn(3) {
		q := g.query(nil, 1, r.Intn(4) == 0)
		bodies, or = append(bodies, q.sql), append(or, g.or)
		g.or = map[string]bool{}
		g.ctes = append(g.ctes, q.tree)
	}
	counted := r.Intn(4) == 0
	q := g.query(nil, 2, counted)
	with, rest := "", q.sql
	for i := len(bodies) - 1; i >= 0; i-- { // the model does not have those that nobody reads
		if name := fmt.Sprintf("w%d AS ", i+1); strings.Contains(with+rest, name) {
			sep := ""
			if with != "" {
				sep = ", "
			}
			with = name + "(" + bodies[i] + ")" + sep + with
			maps.Copy(g.or, or[i])
		}
	}
	if with != "" {
		with = "WITH " + with + " "
	}
	w := Whole{SQL: with + rest, Tree: q.tree, Limited: g.limited, Counted: counted}
	for name := range g.or {
		w.Or = append(w.Or, name)
	}
	slices.Sort(w.Or)
	return w
}

// both is a part of the query in SQL and in the form for the model.
type both struct{ sql, tree string }

func (g *wholeGen) chance(percent int) bool   { return g.r.Intn(100) < percent }
func (g *wholeGen) pick(list []string) string { return list[g.r.Intn(len(list))] }

// mark returns a marker for SQL and for the model.
func (g *wholeGen) mark(percent int, or bool) both {
	if !g.chance(percent) || (g.quiet > 0 || g.inOR > 0 && !or) && !g.chance(1) {
		return both{"", " -"}
	}
	if g.names == 0 || g.chance(97) {
		g.names++
	}
	name := fmt.Sprint(g.names)
	if or {
		g.or[name] = true
	}
	return both{"\n-- @opt N" + name + "\n", " " + name}
}

// quietly runs f where markers are rejected.
func (g *wholeGen) quietly(f func() both) both {
	g.quiet++
	defer func() { g.quiet-- }()
	return f()
}

// query returns a SELECT, or several with UNION and the like. If values is set,
// aggregates and subqueries may be in a select list.
func (g *wholeGen) query(outer []string, depth int, values bool) both {
	if g.chance(80) {
		return g.sel(outer, depth, values, true)
	}
	q := g.sel(outer, depth, values, false)
	k := g.r.Intn(3)
	for range 1 + g.r.Intn(2) {
		arm := func() both { return g.sel(outer, depth-1, values, false) }
		next := both{}
		if k == 2 {
			next = g.quietly(arm)
		} else {
			next = arm()
		}
		op := []string{"union", "inter", "except"}[k]
		word := []string{" UNION ALL ", " INTERSECT ", " EXCEPT "}[k]
		if !g.strict && g.chance(30) {
			next.sql = "(" + next.sql + ")"
		}
		q = both{q.sql + word + next.sql, " U " + op + q.tree + next.tree}
	}
	return q
}

func (g *wholeGen) sel(outer []string, depth int, values, limit bool) both {
	k := 1
	if g.chance(50) {
		k += 1 + g.r.Intn(2)
	}
	var own, always, before []string // aliases; those without a marker; those that a later part may use
	from, joins := "", ""
	scope := func() []string { return append(slices.Clone(before), outer...) }
	for i := range k {
		g.alias++
		x := fmt.Sprint(g.alias)
		if i == 0 && len(outer) > 0 && g.chance(10) {
			x = outer[0]
			outer = slices.DeleteFunc(slices.Clone(outer), func(y string) bool { return y == x }) // x is hidden now
		}
		inside := outer
		lateral := ""
		if !g.strict && i > 0 && g.chance(30) {
			inside, lateral = scope(), "LATERAL "
		}
		kind := []string{"inner", "inner", "inner", "left", "left", "right", "full"}[g.r.Intn(7)]
		if i == 0 {
			kind = "inner"
		}
		if kind != "inner" {
			g.quiet++
		}
		rel := g.relation(inside, depth, lateral)
		rel.sql += " AS x" + x
		own = append(own, x)
		before = append(before, x)
		if i == 0 {
			always = append(always, x)
			from, joins = rel.sql, " - inner "+x+rel.tree+" b"
			continue
		}
		m := both{"", " -"}
		if kind == "inner" || kind == "left" && g.quiet == 1 {
			quiet := g.quiet
			if kind == "left" {
				g.quiet = 0 // the JOIN itself can be optional
			}
			m = g.mark(15, false)
			g.quiet = quiet
		}
		on := both{"", " b"}
		word := map[string]string{"inner": " JOIN ", "left": " LEFT JOIN ", "right": " RIGHT JOIN ", "full": " FULL JOIN "}[kind]
		switch {
		case kind == "full" && g.strict: // PostgreSQL cannot run every condition here
			y := before[0]
			on.sql = fmt.Sprintf(" ON x%s.a = x%s.a", x, y)
		case kind == "inner" && m.sql == "" && g.chance(20):
			word = []string{" CROSS JOIN ", ", "}[g.r.Intn(2)]
			if i+1 < k || strings.Contains(from, "@opt") {
				word = " CROSS JOIN " // a comma ends the scope of an ON
			}
		default:
			on = g.conds([]string{x}, scope(), min(depth, 1), " ON ")
		}
		if kind != "inner" {
			g.quiet--
		}
		from += m.sql + word + rel.sql + on.sql
		joins += m.tree + " " + kind + " " + x + rel.tree + on.tree
		if m.sql == "" {
			always = append(always, x)
		} else {
			before = before[:len(before)-1]
		}
	}
	wh := g.conds(own, append(slices.Clone(always), outer...), depth, " WHERE ")
	all := append(slices.Clone(always), outer...)
	x := g.pick(always)
	cols, post, tail := "x"+x+".org AS org, x"+g.pick(always)+".a AS a", "e", ""
	sub := " 0"
	switch g.r.Intn(6) {
	case 0:
		if values {
			q := g.scalar(all, depth-1)
			cols, sub = fmt.Sprintf("x%s.org AS org, (%s) AS a", x, q.sql), " 1"+q.tree
		}
	case 1:
		if values {
			cols, post = "x"+x+".org AS org, count(*) AS a", "a"
			tail = " GROUP BY x" + x + ".org"
		}
	case 2:
		if values {
			cols, post = "max(x"+x+".org) AS org, count(*) AS a", "a"
		}
	case 3:
		if limit && g.chance(30) {
			g.limited = true
			tail = " LIMIT 1"
		}
	case 4:
		cols = "DISTINCT " + cols
	}
	return both{"SELECT " + cols + " FROM " + from + wh.sql + tail,
		fmt.Sprintf(" S %d%s%s%s %s", k, joins, wh.tree, sub, post)}
}

// scalar returns a SELECT with one row and one column.
func (g *wholeGen) scalar(outer []string, depth int) both {
	g.alias++
	x := fmt.Sprint(g.alias)
	rel := g.relation(outer, depth, "")
	wh := g.conds([]string{x}, append([]string{x}, outer...), depth, " WHERE ")
	return both{fmt.Sprintf("SELECT %s FROM %s AS x%s%s", g.pick([]string{"count(*)", "max(x" + x + ".a)"}), rel.sql, x, wh.sql),
		" S 1 - inner " + x + rel.tree + " b" + wh.tree + " 0 a"}
}

func (g *wholeGen) relation(outer []string, depth int, lateral string) both {
	switch {
	case depth > 0 && g.chance(20):
		q := g.query(outer, depth-1, g.chance(25))
		return both{lateral + "(" + q.sql + ")", " q" + q.tree}
	case len(g.ctes) > 0 && g.chance(25):
		i := g.r.Intn(len(g.ctes))
		return both{fmt.Sprintf("w%d", i+1), " q" + g.ctes[i]}
	}
	t := g.r.Intn(len(tables))
	return both{tables[t], fmt.Sprintf(" t %d", t)}
}

// conds returns the condition after WHERE or ON. Those in filter get a
// condition on their tenant, most of the time.
func (g *wholeGen) conds(filter, all []string, depth int, head string) both {
	var l []both
	add := func(m, c both) { l = append(l, both{m.sql + "%s" + c.sql, m.tree + c.tree}) }
	op, more := " AND ", g.r.Intn(3)
	if more > 1 && g.chance(12) {
		op = " OR "
	}
	for _, x := range filter {
		if g.chance(85) {
			c := both{"x" + x + ".org = :org", " o " + x}
			if y := g.pick(all); y != x && g.chance(25) {
				c = both{fmt.Sprintf("x%s.org = x%s.org", x, y), " s " + x + " " + y}
			}
			if g.chance(20) {
				a, b, _ := strings.Cut(c.sql, " = ")
				c.sql = b + " = " + a
				if f := strings.Fields(c.tree); f[0] == "s" {
					c.tree = " s " + f[2] + " " + f[1]
				}
			}
			add(g.mark(3, op == " OR "), c)
		}
	}
	for range more {
		add(g.mark(15, op == " OR "), g.cond(all, depth, op == " OR "))
	}
	if len(l) == 0 {
		add(both{"", " -"}, g.cond(all, 0, false))
	}
	g.r.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
	return g.join(l, op, head)
}

// join writes the parts with AND or OR between them.
func (g *wholeGen) join(l []both, op, head string) both {
	out := both{head, fmt.Sprintf(" L %s %d", strings.ToLower(strings.TrimSpace(op)), len(l))}
	for i, c := range l {
		sep := ""
		if i > 0 {
			sep = op
		}
		marker, cond, _ := strings.Cut(c.sql, "%s")
		out.sql += marker + sep + cond
		out.tree += c.tree
	}
	return out
}

func (g *wholeGen) cond(all []string, depth int, inOR bool) both {
	x, y := g.pick(all), g.pick(all)
	n := g.r.Intn(14)
	if g.size++; g.size > 30 { // large enough
		n = 10 + g.r.Intn(4)
	}
	switch {
	case n < 3: // a permission
		g.inOR++
		defer func() { g.inOR-- }()
		var l []both
		for range 2 + g.r.Intn(2) {
			m, c := g.mark(80, true), g.cond(all, depth-1, true)
			l = append(l, both{m.sql + "%s" + c.sql, m.tree + c.tree})
		}
		q := g.join(l, " OR ", "(")
		return both{q.sql + ")", q.tree}
	case n < 4 && !inOR:
		l := []both{}
		for range 2 {
			m, c := g.mark(10, false), g.cond(all, depth-1, false)
			l = append(l, both{m.sql + "%s" + c.sql, m.tree + c.tree})
		}
		q := g.join(l, " AND ", "(")
		return both{q.sql + ")", q.tree}
	case n < 6 && depth > 0:
		q := g.query(all, depth-1, g.chance(25))
		return both{"EXISTS (" + q.sql + ")", " e" + q.tree}
	case n < 7 && depth > 0:
		q := g.query(all, depth-1, g.chance(25))
		return both{fmt.Sprintf("(x%s.org, x%s.a) IN (%s)", x, y, q.sql), " e" + q.tree}
	case n < 8 && depth > 0:
		q := g.quietly(func() both { return g.query(all, depth-1, g.chance(25)) })
		return both{g.pick([]string{"NOT EXISTS (", fmt.Sprintf("(x%s.org, x%s.a) NOT IN (", x, y)}) + q.sql + ")", " f 0 1" + q.tree}
	case n < 9 && depth > 0:
		q := g.quietly(func() both { return g.scalar(all, depth-1) })
		return both{fmt.Sprintf("x%s.a >= (%s)", x, q.sql), " f 0 1" + q.tree}
	case n == 9:
		c := g.quietly(func() both { return g.cond(all, depth-1, true) })
		return both{"NOT (" + c.sql + ")", " f 1 -" + c.tree + " 0"}
	case n == 10:
		return both{"x" + x + ".org = :org", " o " + x}
	case n == 11:
		return both{fmt.Sprintf("x%s.a = x%s.a", x, y), " b"}
	}
	return both{fmt.Sprintf("x%s.a %s %d", x, g.pick([]string{"=", "<>", "<", ">="}), g.r.Intn(4)), " b"}
}

// Rows fills the tables of Schema. Without others, the listed ones have only rows of
// tenant 1; the rest is the same.
func Rows(r *rand.Rand) (all, without string) {
	var a, b strings.Builder
	value := func() string {
		if n := r.Intn(5); n < 4 {
			return fmt.Sprint(n)
		}
		return "NULL"
	}
	for _, t := range tables {
		for range 2 + r.Intn(5) {
			org := []string{"1", "1", "2", "NULL"}[r.Intn(4)]
			row := fmt.Sprintf("INSERT INTO %s VALUES (%s, %s);\n", t, org, value())
			a.WriteString(row)
			if org == "1" || t == "misc" {
				b.WriteString(row)
			}
		}
	}
	return Schema + a.String(), Schema + b.String()
}

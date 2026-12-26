package query

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/model"
	"github.com/ken-tunc/sqlopt/internal/rt"
)

// This file sorts after query_test.go: the fast tables run first, which matters
// to the mutation tests.

// ---- reading, then rendering, agrees with the proved model ----

// whereGen writes one random condition three times: as SQL for Parse, as
// input for the Lean model, and as facts from which the rules are decided
// without looking at the parser.
type whereGen struct {
	r      *rand.Rand
	names  int
	sql    strings.Builder
	tpl    strings.Builder
	within map[int]map[int]bool // name -> names around its fragments
	or     map[int]bool
	and    map[int]bool
	broken bool // G4, or a shape that is rejected
}

func (g *whereGen) list(depth int, top, inOR bool, path []int) {
	k := 1 + g.r.Intn(4)
	op := []string{"and", "or"}[g.r.Intn(2)]
	if k == 1 {
		op = "and" // one condition has no operator to read
	}
	fmt.Fprintf(&g.tpl, " L %s %d", op, k)
	for i := 0; i < k; i++ {
		id := 0
		switch {
		case g.names > 0 && g.r.Intn(12) == 0:
			id = 1 + g.r.Intn(g.names)
		case g.names < 8 && g.r.Intn(3) == 0 && !(op == "and" && inOR && g.r.Intn(8) > 0) && !(k == 1 && !top && g.r.Intn(8) > 0):
			g.names++
			id = g.names
		}
		before := g.r.Intn(2) == 0 // the marker may stand on either side of AND
		mark := func() {
			if id != 0 {
				fmt.Fprintf(&g.sql, "\n-- @opt N%d\n", id)
			}
		}
		if i > 0 {
			if before {
				mark()
			}
			g.sql.WriteString(" " + []string{op, strings.ToUpper(op)}[g.r.Intn(2)] + " ")
		}
		if i == 0 || !before {
			mark()
		}
		sub := path
		if id == 0 {
			g.tpl.WriteString(" -")
		} else {
			fmt.Fprintf(&g.tpl, " %d", id)
			if g.within[id] == nil {
				g.within[id] = map[int]bool{}
			}
			for _, p := range path {
				g.within[id][p] = true
			}
			g.or[id] = g.or[id] || op == "or"
			g.and[id] = g.and[id] || op == "and"
			g.broken = g.broken || op == "and" && inOR || k == 1 && !top
			sub = append(path[:len(path):len(path)], id)
		}
		if depth > 0 && g.r.Intn(3) == 0 {
			g.sql.WriteString("(")
			g.list(depth-1, false, inOR || op == "or", sub)
			g.sql.WriteString(")")
		} else {
			n := g.r.Intn(40)
			fmt.Fprintf(&g.tpl, " A %d", n)
			fmt.Fprintf(&g.sql, "a%d", n)
			if n%2 == 1 {
				fmt.Fprintf(&g.sql, " :p%d", n%7)
			}
		}
	}
}

// valid decides from the facts whether the rules allow the condition: names
// may not contain themselves, and what a name needs must form one chain.
func (g *whereGen) valid() bool {
	for changed := true; changed; {
		changed = false
		for _, up := range g.within {
			for p := range up {
				for q := range g.within[p] {
					if !up[q] {
						up[q], changed = true, true
					}
				}
			}
		}
	}
	for id, up := range g.within {
		if up[id] || g.or[id] && g.and[id] {
			return false
		}
		for p := range up {
			for q := range up {
				if p != q && !g.within[p][q] && !g.within[q][p] {
					return false
				}
			}
		}
	}
	return !g.broken
}

var spaces = strings.NewReplacer("(", " ( ", ")", " ) ", " and ", " AND ", " or ", " OR ")

func norm(s string) string { return strings.Join(strings.Fields(spaces.Replace(s)), " ") }

func genWhere(t *testing.T, r *rand.Rand) (g *whereGen, q *Query) {
	g = &whereGen{r: r, within: map[int]map[int]bool{}, or: map[int]bool{}, and: map[int]bool{}}
	g.list(3, true, false, nil)
	q, err := parse("SELECT 1 FROM t WHERE " + g.sql.String())
	if (err == nil) != g.valid() {
		t.Fatalf("%s\nvalid %v, Parse says %v", g.sql.String(), g.valid(), err)
	}
	return g, q
}

// selection turns random names on, always together with their parents.
func selection(r *rand.Rand, q *Query) []bool {
	on := make([]bool, len(q.Frags))
	for i := range on {
		if i > 0 && !q.Frags[i].Sort && r.Intn(2) == 0 {
			for j := i; j != 0; j = q.Frags[j].Parent {
				on[j] = true
			}
		}
	}
	return on
}

func TestAgainstModel(t *testing.T) {
	model.Compare(t, 100000, func(r *rand.Rand) (line, got string, ok bool) {
		g, q := genWhere(t, r)
		if q == nil {
			return "", "", false
		}
		on := selection(r, q)
		var sel, args []string
		for i := range on {
			if on[i] {
				sel = append(sel, q.Frags[i].Name[1:])
			}
		}
		text, params, err := rt.Render(q.Template("$"), on, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range params {
			args = append(args, q.Params[p][1:])
		}
		text = norm(strings.TrimPrefix(text, "SELECT 1 FROM t "))
		return strings.Join(sel, " ") + "|" + strings.TrimSpace(g.tpl.String()) + "|||", text + "||" + strings.Join(args, " "), true
	})
}

// TestRulesOnConditions needs no model: it checks what is accepted.
func TestRulesOnConditions(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	accepted := 0
	const n = 5000
	for i := 0; i < n; i++ {
		if _, q := genWhere(t, r); q != nil {
			accepted++
		}
	}
	if accepted < n/5 || accepted > n*9/10 {
		t.Errorf("%d of %d accepted: the generator tests one side only", accepted, n)
	}
}

// ---- whole statements ----

// piece is SQL text, or a fragment, or a list. The test keeps this tree to
// know what a selection should produce.
type piece struct {
	text  string
	name  string // optional when set
	items []piece
	list  string // separator: " AND ", " OR ", ", "; "" for a plain sequence
	head  string // printed before a list that is not empty
	empty string
}

func (p piece) source(b *strings.Builder) {
	b.WriteString(p.head)
	b.WriteString(p.text)
	for i, it := range p.items {
		if i > 0 {
			b.WriteString(p.list)
		}
		if it.name != "" {
			b.WriteString("\n-- @opt " + it.name + "\n")
		}
		it.source(b)
	}
}

func (p piece) expect(b *strings.Builder, on map[string]bool) {
	b.WriteString(p.text)
	n := 0
	for _, it := range p.items {
		if it.name != "" && !on[it.name] {
			continue
		}
		if n++; n == 1 {
			b.WriteString(p.head)
		} else {
			b.WriteString(p.list)
		}
		it.expect(b, on)
	}
	if n == 0 {
		b.WriteString(p.empty)
	}
}

type stmtGen struct {
	r     *rand.Rand
	alias int
	name  int
}

func (g *stmtGen) opt(p piece, percent int) piece {
	if g.r.Intn(100) < percent {
		if g.name == 0 || g.r.Intn(15) > 0 {
			g.name++
			p.name = fmt.Sprintf("N%d", g.name)
		} else {
			p.name = fmt.Sprintf("N%d", 1+g.r.Intn(g.name))
		}
	}
	return p
}

func seq(ps ...piece) piece         { return piece{items: ps} }
func text(f string, a ...any) piece { return piece{text: fmt.Sprintf(f, a...)} }

func (g *stmtGen) pick(scope []string) string { return scope[g.r.Intn(len(scope))] }

// cond returns one condition. own are the aliases of this SELECT.
func (g *stmtGen) cond(own, outer []string, depth int) piece {
	all := append(own[:len(own):len(own)], outer...)
	switch n := g.r.Intn(16); {
	case n < 4:
		return text("%s.org_id = :org", g.pick(own))
	case n < 6:
		return text("%s.org_id = %s.org_id", g.pick(all), g.pick(all))
	case n == 6 && depth > 0:
		return seq(text("EXISTS ("), g.sel(all, depth-1), text(")"))
	case n == 7 && depth > 0:
		return seq(text("%s.id IN (", g.pick(all)), g.sel(all, depth-1), text(")"))
	case n == 8 && depth > 0:
		return seq(text("NOT EXISTS ("), g.sel(all, depth-1), text(")"))
	case n < 12 && depth > 0:
		return seq(text("("), g.conds(own, outer, depth-1, 2, ""), text(")"))
	default:
		return text("%s.x = :p%d", g.pick(all), g.r.Intn(4))
	}
}

func (g *stmtGen) conds(own, outer []string, depth, min int, head string) piece {
	l := piece{list: " AND ", head: head, empty: head + "TRUE"}
	k := min + g.r.Intn(3)
	if k > 1 && g.r.Intn(4) == 0 {
		l.list, l.empty = " OR ", head+"FALSE"
	}
	for i := 0; i < k; i++ {
		l.items = append(l.items, g.opt(g.cond(own, outer, depth), 25))
	}
	return l
}

func (g *stmtGen) relation() (piece, string) {
	g.alias++
	a := fmt.Sprintf("a%d", g.alias)
	return text("%s %s", []string{"t", "docs"}[g.r.Intn(2)], a), a
}

func (g *stmtGen) sel(outer []string, depth int) piece {
	rel, a := g.relation()
	own := []string{a}
	out := []piece{text("SELECT 1 FROM "), rel}
	for i := g.r.Intn(3); i > 0; i-- {
		rel, a := g.relation()
		own = append(own, a)
		kind := []string{" JOIN ", " LEFT JOIN "}[g.r.Intn(2)]
		j := seq(text("%s", kind), rel, g.conds(own, outer, 0, 1, " ON "))
		out = append(out, piece{items: []piece{g.opt(j, 40)}})
	}
	out = append(out, g.conds(own, outer, depth, 1, " WHERE "))
	if g.r.Intn(2) == 0 {
		o := piece{list: ", ", head: " ORDER BY "}
		for i := 1 + g.r.Intn(3); i > 0; i-- {
			o.items = append(o.items, g.opt(text("%s.k", g.pick(own)), 50))
		}
		out = append(out, o)
	}
	return seq(out...)
}

func (g *stmtGen) statement() piece {
	switch g.r.Intn(6) {
	case 0:
		s := piece{list: ", ", head: " SET "}
		for i := 1 + g.r.Intn(3); i > 0; i-- {
			s.items = append(s.items, g.opt(text("c%d = :c%d", i, i), 50))
		}
		return seq(text("UPDATE docs a0"), s, g.conds([]string{"a0"}, nil, 1, 1, " WHERE "))
	case 1:
		return seq(text("DELETE FROM docs a0"), g.conds([]string{"a0"}, nil, 1, 1, " WHERE "))
	case 2:
		return seq(text("WITH w AS ("), g.sel(nil, 1), text(") SELECT 1 FROM w UNION "), g.sel(nil, 1))
	}
	return g.sel(nil, 2)
}

// TestStatements reads random statements and checks for random selections:
//   - the SQL is the file with the unselected fragments removed;
//   - it passes every check again. Whatever is selected, no table under
//     require loses its condition and no UPDATE or DELETE loses its filter.
func TestStatements(t *testing.T) {
	n := 20000
	if testing.Short() {
		n = 4000
	}
	r := rand.New(rand.NewSource(2))
	accepted, selections := 0, 0
	for i := 0; i < n; i++ {
		g := &stmtGen{r: r}
		tree := g.statement()
		var src strings.Builder
		tree.source(&src)
		q, err := parse(src.String())
		if err != nil {
			continue
		}
		accepted++
		for k := 0; k < 4; k++ {
			on := selection(r, q)
			names := map[string]bool{}
			for i := range on {
				if on[i] {
					names[q.Frags[i].Name] = true
				}
			}
			got, _, err := rt.Render(q.Template(":p"), on, nil)
			if err != nil {
				if strings.Contains(err.Error(), "at least one value to set") {
					continue
				}
				t.Fatalf("%s\n%v", src.String(), err)
			}
			selections++
			var want strings.Builder
			tree.expect(&want, names)
			if a, b := norm(reParam.ReplaceAllString(got, ":")), norm(reParam.ReplaceAllString(want.String(), ":")); a != b {
				t.Fatalf("%s\nselect %v\ngot  %s\nwant %s", src.String(), names, a, b)
			}
			again, err := parse(got)
			if err != nil {
				t.Fatalf("%s\nselect %v gives SQL that breaks a rule: %v\n%s", src.String(), names, err, got)
			}
			if len(again.Frags) != 1 {
				t.Fatalf("a marker survived: %s", got)
			}
		}
	}
	if accepted < n/20 || selections < n/10 {
		t.Errorf("only %d of %d statements accepted, %d selections", accepted, n, selections)
	}
	t.Logf("%d of %d statements accepted, %d selections", accepted, n, selections)
}

package property

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
)

// filterGen writes queries in which every filter is false and every other
// condition is true. So a SELECT has rows exactly if nothing filters it.
type filterGen struct {
	r            *rand.Rand
	alias, names int
	ctes         []string // name and body of each
}

func (g *filterGen) chance(percent int) bool { return g.r.Intn(100) < percent }

func (g *filterGen) mark(name string) string {
	g.names++
	return fmt.Sprintf("\n-- @opt %s%d\n", name, g.names)
}

// always returns a condition that is there without a marker.
func (g *filterGen) always(x string, depth int) string {
	switch n := g.r.Intn(13); {
	case n < 2:
		return "coalesce(" + x + ".k, 1) = 1"
	case n < 3:
		return "TRUE"
	case n < 4 && g.names < 6: // a permission
		return "(" + g.mark("P") + "coalesce(" + x + ".k, 1) = 1" + g.mark("P") + "OR 1 = 1)"
	case n < 6 && g.names < 6:
		return "(1 = 1 AND " + g.filter(x) + ")"
	case n < 8 && depth > 0:
		sub := g.sel(depth-1, false)
		if g.chance(50) {
			return "EXISTS (" + sub + ")"
		}
		return "1 IN (SELECT 1 FROM (" + sub + ") s)"
	case n == 8 && g.chance(50):
		return x + ".k = CAST(:none AS INTEGER)"
	case n == 9 && g.chance(50):
		return "(" + x + ".k = CAST(:none AS INTEGER) OR " + x + ".k < 0)"
	}
	return "(1 = 1 OR " + x + ".k < 0)"
}

func (g *filterGen) filter(x string) string {
	return g.mark("F") + x + ".k " + []string{"= CAST(:none AS INTEGER)", "< 0"}[g.r.Intn(2)]
}

func (g *filterGen) conds(x string, depth int) string {
	list := []string{g.always(x, depth)}
	for g.names < 6 && g.chance(45) {
		list = append(list, g.filter(x))
	}
	if g.chance(30) {
		list = append(list, g.always(x, depth))
	}
	g.r.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	return strings.Join(list, " AND ")
}

// relation returns a relation, its alias, the expression that tells which side
// of a UNION in it a row is from, and whether it needs a tenant.
func (g *filterGen) relation(depth int, union bool) (sql, x, tag string, tenant bool) {
	g.alias++
	x = fmt.Sprintf("x%d", g.alias)
	switch n := g.r.Intn(10); {
	case n < 3 && depth > 0:
		return "(" + g.sel(depth-1, union) + ") " + x, x, x + ".tag", false
	case n < 5 && len(g.ctes) > 0 && union:
		return fmt.Sprintf("w%d %s", 1+g.r.Intn(len(g.ctes)), x), x, x + ".tag", false
	case n < 7:
		return "docs " + x, x, "", true
	}
	return "misc " + x, x, "", false
}

// sel returns a query with the columns k and tag.
func (g *filterGen) sel(depth int, union bool) string {
	sql := g.arm(depth, union, "a")
	if union && g.chance(35) {
		sql += " UNION ALL " + g.arm(depth, union, "b")
	}
	return sql
}

func (g *filterGen) arm(depth int, union bool, name string) string {
	outer := g.chance(30) // with a RIGHT or FULL JOIN
	union = union && !outer
	from, x, tag, tenant := g.relation(depth, union)
	for tenant && outer { // the condition would hide rows of the other side
		from, x, tag, tenant = g.relation(depth, union)
	}
	where := g.conds(x, depth)
	if tenant {
		where = x + ".org = :org AND " + where
	}
	tags := "'" + name + "'"
	add := func(tag string) {
		if union && tag != "" {
			tags += " || " + tag
		}
	}
	add(tag)
	for i := range g.r.Intn(3) {
		kind := []string{"JOIN", "JOIN", "LEFT JOIN"}[g.r.Intn(3)]
		if outer && i == 0 {
			kind = []string{"RIGHT JOIN", "FULL JOIN"}[g.r.Intn(2)]
		}
		mark, both := "", kind == "RIGHT JOIN" || kind == "FULL JOIN"
		if !both && g.names < 6 && g.chance(35) {
			mark = g.mark("J")
		}
		plain := union && kind == "JOIN" && mark == ""
		rel, y, tag, tenant := g.relation(depth, plain)
		for tenant && both {
			rel, y, tag, tenant = g.relation(depth, plain)
		}
		if kind == "FULL JOIN" && !strings.HasPrefix(from, "misc ") {
			// If both sides are filtered there are no rows, but a filter is asked for.
			rel = "misc " + y
		}
		if plain {
			add(tag)
		}
		on := g.conds(y, 0)
		if tenant {
			on = y + ".org = :org AND " + on
		}
		if kind == "FULL JOIN" { // PostgreSQL cannot run every condition here
			on = y + ".k = " + x + ".k"
		}
		from += mark + " " + kind + " " + rel + " ON " + on
	}
	return "SELECT CAST(1 AS INTEGER) AS k, CAST(" + tags + " AS TEXT) AS tag FROM " + from + " WHERE " + where
}

// Filters checks when a query asks for a filter. The filters of random queries let no
// row through, and everything else lets all of them through. So forgetting the filters
// matters if a side of a UNION has rows, but none once all names are selected.
func Filters(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	d := open("CREATE TABLE docs (org int, k int);\nCREATE TABLE misc (k int);\n" +
		"INSERT INTO docs VALUES (1, 1);\nINSERT INTO misc VALUES (1);\n")
	r := rand.New(rand.NewSource(8))
	n, accepted, refused, fine := 3000, 0, 0, 0
	if testing.Short() {
		n = 100
	}
	for range n {
		g := &filterGen{r: r}
		for i := range r.Intn(3) {
			g.ctes = append(g.ctes, fmt.Sprintf("w%d AS (%s)", i+1, g.sel(1, true)))
		}
		src := g.sel(2, true)
		if len(g.ctes) > 0 {
			src = "WITH " + strings.Join(g.ctes, ", ") + " " + src
		}
		// Without package check, which would prepare every combination.
		qs, err := query.Parse("q.sql", "-- name: Q :many\n"+src, query.Options{Lex: d.Dialect.Lex(), Require: map[string]string{"docs": "org"}})
		if err != nil {
			if !strings.Contains(err.Error(), "outer join") {
				t.Fatalf("%v\n%s", err, src)
			}
			continue // G3
		}
		accepted++
		q := qs[0].Template(d.Dialect.Placeholder())
		rows := func(on []bool) map[string]bool {
			out := map[string]bool{}
			for _, line := range d.execute(t, q, on, nil, map[string]any{"org": 1, "none": 99}) {
				out[line[1]] = true
			}
			return out
		}
		all := make([]bool, len(q.Frags))
		for i := range all {
			all[i] = i > 0
		}
		filtered := rows(all)
		for range 4 {
			on, _ := shape(r, q)
			for i, f := range q.Frags {
				if f.Name != "" && f.Name[0] == 'P' && (f.Parent == 0 || on[f.Parent]) {
					on[i] = true
				}
			}
			forgotten := false
			for tag := range rows(on) {
				forgotten = forgotten || !filtered[tag]
			}
			s := rt.New(nil, q)
			for i := range on {
				if on[i] {
					s.Select(i)
				}
			}
			_, _, err := s.SQL()
			if (err != nil) != forgotten {
				t.Fatalf("select %v of %v: forgotten %v, but the error is %v\n%s", on, q.Frags, forgotten, err, src)
			}
			if forgotten {
				refused++
			} else {
				fine++
			}
			s.Everything()
			if _, _, err := s.SQL(); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("%d of %d accepted; %d selections refused, %d fine", accepted, n, refused, fine)
	if accepted < n/3 || refused < accepted/4 || fine < accepted {
		t.Error("the queries show too little")
	}
}

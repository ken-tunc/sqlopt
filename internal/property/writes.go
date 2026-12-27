package property

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// write returns a statement that changes a table in which k is unique, and
// returns k and the tenant of every row that it wrote. alone tells that rows
// cannot stand in each other's way, and computed that k is a new value, which may
// depend on permissions.
func (g *smallGen) write() (src string, alone, computed bool) {
	target := g.pick("docs", "docs", "notes", "misc")
	returning := func(k, org string) string {
		return " RETURNING " + g.item(k, "k", true) + ", " + g.item(org, "org", true)
	}
	or := ""
	if g.lite && g.chance(25) {
		or = g.pick("OR IGNORE ", "OR REPLACE ")
	}
	if g.chance(60) {
		rest, computed := g.insert(target)
		return "INSERT " + or + "INTO " + target + rest + returning(g.alone(g.k), g.alone(g.org)), false, computed
	}

	x := g.next()
	back := returning(x+"."+g.k, x+"."+g.org)
	if g.lite { // it knows no alias there, and no other table
		back = returning(g.alone(g.k), g.alone(g.org))
	}
	scope, from := []string{x}, ""
	remove := g.chance(40)
	conds := []string{g.tenant(x, scope), x + "." + g.a + " < :many"}
	if g.chance(30) && !(g.lite && remove) {
		rel, y, listed := g.relation(nil, 1, g.next())
		scope, from = append(scope, y), rel
		if listed {
			conds = append(conds, g.tenant(y, scope))
		}
	}
	for range g.some(2) {
		conds = append(conds, g.cond(scope, 1))
	}
	if g.chance(g.focus) {
		conds = append(conds, g.permission(func() string { return g.compare(scope) }))
	}
	g.r.Shuffle(len(conds), func(i, j int) { conds[i], conds[j] = conds[j], conds[i] })
	where := " WHERE " + strings.ReplaceAll(strings.Join(conds, " AND "), " AND \n", "\nAND \n") + back
	if remove {
		if from != "" {
			from = " USING " + from
		}
		return "DELETE FROM " + target + " AS " + x + from + where, true, false
	}
	if from != "" {
		from = " FROM " + from
	}
	column := g.a
	if g.chance(3) {
		column = g.org // to another tenant
	}
	if or != "" { // the new key is the same for every row, or their order would matter
		column = g.k
	}
	return "UPDATE " + or + target + " AS " + x + " SET " + g.alone(column) + " = " + g.pick("1", "2", g.scalar(nil, 1)) + from + where, or == "", or != ""
}

// insert returns the rest of an INSERT after the name of the table.
func (g *smallGen) insert(target string) (rest string, computed bool) {
	k, a, from := g.pick("0", "1", "2", "3"), g.scalar(nil, 1), ""
	org := g.pick("CAST(:org AS int)", "CAST(:org AS int)", "CAST(:org AS int)", ":org", "2", "CAST(:org + 1 AS int)", "CAST(:many AS int)")
	if g.chance(75) {
		tables, where, own := g.from(nil, 1)
		if where == "" {
			where = " WHERE TRUE" // else SQLite reads ON CONFLICT as the ON of a join
		}
		k, a = g.values(own)
		one := g.pick(own...) + "." + g.org
		from = " FROM " + tables + where
		switch g.r.Intn(7) {
		case 0:
			a = g.scalar(own, 0)
			org = one
		case 5:
			org = one
		case 1:
			k, a = "1", g.count(own)
			from += g.having(own, "", false)
		case 2:
			k, a = a, g.count(own)
			from += " GROUP BY " + k + g.having(own, k, false)
		case 3, 4: // windows see what HAVING leaves
			k, a = a, "count(*) OVER ()"
			from += " GROUP BY " + k + g.having(own, k, true)
		}
	}
	if g.chance(15) {
		k, a, computed = a, k, true
	}
	names, values := []string{g.alone(g.org), g.alone(g.k), g.alone(g.a)}, []string{org, k, a}
	g.r.Shuffle(3, func(i, j int) {
		names[i], names[j] = names[j], names[i]
		values[i], values[j] = values[j], values[i]
	})
	s := " (" + strings.Join(names, ", ") + ") "
	if from == "" && g.chance(50) {
		s += "VALUES (" + strings.Join(values, ", ") + ")"
	} else {
		s += "SELECT " + strings.Join(values, ", ") + from
	}
	switch g.r.Intn(6) {
	case 0:
		return s, computed
	case 1:
		return s + " ON CONFLICT DO NOTHING", computed
	case 2:
		return s + " ON CONFLICT (" + g.alone(g.k) + ") DO NOTHING", computed
	}
	s += " ON CONFLICT (" + g.alone(g.k) + ") DO UPDATE SET " + g.alone(g.a) + " = " + g.pick("7", "excluded."+g.a)
	guard := g.tenant(target, []string{target})
	if g.chance(30) {
		guard = target + "." + g.org + " = excluded." + g.org
	}
	switch g.r.Intn(12) {
	case 0:
		return s, computed
	case 1, 2, 3, 4:
		return s + " WHERE " + guard + " AND " + g.pick(target+"."+g.a+g.pick(" < ", " > ", " <> ")+"excluded."+g.a, "excluded."+g.a+g.pick(" > 0", " IS NULL")), computed
	}
	return s + " WHERE " + guard, computed
}

// Writes runs random INSERT, UPDATE and DELETE statements. They must not touch
// or return a row of another tenant, nor depend on one unless it has the key that
// they want. Forgetting a permission must not write a row more.
func Writes(t *testing.T, open func(t *testing.T) func(ddl string) DB) {
	parallel(t)
	groups, size, n := 3*scale(t), 6, 3000
	if testing.Short() {
		groups, size, n = 1, 2, 500
	}
	accepted, written, spared, gone := 0, 0, 0, 0
	for i := range groups {
		t.Run(fmt.Sprint(i), func(t *testing.T) { // closes its databases at the end
			r := rand.New(rand.NewSource(int64(i)))
			p := r.Perm(len(names))
			cols := smallGen{r: r, org: quoted(names[p[0]]), k: quoted(names[p[1]]), a: quoted(names[p[2]])}
			var worlds []pair
			for range size {
				worlds = append(worlds, cols.pair(open(t), true))
			}
			lite := worlds[0].all.Dialect.Lex().BareColumns
			if !lite && !testing.Short() {
				n, worlds = 1000, worlds[:3] // a server takes longer
			}
			others := "SELECT * FROM docs WHERE " + cols.org + " <> 1 UNION ALL SELECT * FROM notes WHERE " + cols.org + " <> 1 ORDER BY 1, 2, 3"
			for range n {
				g := newSmall(r, lite, p)
				src, alone, computed := g.write()
				q, or := g.read(t, worlds[0].all, src, names[p[0]])
				if q == nil {
					continue
				}
				accepted++
				listed := !strings.Contains(strings.SplitN(src, "(", 2)[0], "misc")
				// run returns nil if the statement fails, as one that writes a key twice does.
				run := func(d DB, on []bool) (keys []string) {
					do := func(sql string) [][]string {
						rows, err := d.Run(sql, nil)
						if err != nil {
							t.Fatalf("%v\n%s", err, sql)
						}
						return rows
					}
					before := do(others)
					do("BEGIN")
					rows, err := d.try(q, on, nil, map[string]any{"org": 1, "many": 9})
					if err == nil && fmt.Sprint(before) != fmt.Sprint(do(others)) {
						t.Fatalf("rows of others change: %v, then %v\n%s", before, do(others), src)
					}
					do("ROLLBACK")
					if err != nil {
						return nil
					}
					keys = []string{}
					for _, row := range rows {
						if listed && row[1] != "1" {
							t.Fatalf("a row of tenant %s\n%s", row[1], src)
						}
						keys = append(keys, row[0])
					}
					spared += len(before)
					written += len(keys)
					slices.Sort(keys)
					return keys
				}
				full := make([]bool, len(q.Frags))
				for i := range full {
					full[i] = i > 0
				}
				some, _ := shape(r, q)
				for _, w := range worlds {
					for _, on := range [][]bool{full, some} {
						keys := run(w.all, on)
						if own := run(w.own, on); alone && keys != nil && !slices.Equal(own, keys) {
							t.Fatalf("rows of others matter: %v with them, %v without\n%s\n%s", keys, own, src, w.ddl)
						}
						for i := range on {
							if keys == nil || !on[i] || !or[q.Frags[i].Name] {
								continue
							}
							fewer := run(w.all, without(q, on, i))
							gone += len(keys) - len(fewer)
							for _, k := range fewer {
								if computed && len(fewer) <= len(keys) {
									break
								}
								if computed || !slices.Contains(keys, k) {
									t.Fatalf("without %s, the row %s is written\n%s\n%s", q.Frags[i].Name, k, src, w.ddl)
								}
							}
						}
					}
				}
			}
		})
	}
	if t.Failed() {
		return
	}
	t.Logf("%d accepted, %d rows written, %d rows of others spared; %d rows gone", accepted, written, spared, gone)
	if accepted < groups*n/50 || written < accepted || spared == 0 || gone == 0 {
		t.Error("the statements show too little")
	}
}

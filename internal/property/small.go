package property

import (
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

// The queries of package model are large, and a marker is rarely where it could
// do harm. Those below are small and put permissions, which are groups like
//
//	(
//	-- @opt F1
//	x.a = 1
//	-- @opt F2
//	OR x.k = 2)
//
// everywhere: below NOT, in outer joins, in subqueries that are counted, behind
// aliases, in LIMIT. sqlopt has to reject what is dangerous. If a rule is
// missing, a query gets through that shows it, and one of the small databases
// has the rows for that.

// names are what the columns are called. Some are keywords, which every
// database reads as names after a dot, and between quotes.
var names = []string{"org", "k", "a", "set", "values", "end", "offset", "do", "over", "filter", "conflict", "excluded",
	"count", "by", "key", "limit", "Big", "two words", "it's", "a.b", "-- @opt", "naïve"}

func quoted(name string) string { return `"` + name + `"` }

// written returns a name with or without quotes. It is for a place after a dot or AS.
func (g *smallGen) written(name string) string {
	for _, r := range name {
		if (r < 'a' || r > 'z') && r < 128 {
			return quoted(name)
		}
	}
	if g.chance(30) || g.lite && slices.Contains([]string{"set", "values", "limit"}, name) {
		return quoted(name)
	}
	return name
}

// alone returns a column as it is written without its table, where fewer names
// can do without quotes.
func (g *smallGen) alone(column string) string {
	if !strings.HasPrefix(column, `"`) && (g.lite || !slices.Contains([]string{"do", "end", "offset", "limit"}, column)) {
		return column
	}
	return quoted(strings.Trim(column, `"`))
}

// smallGen makes queries on docs and notes, which are listed, and misc, which is not.
// Each has the columns org, k and a, under other names.
type smallGen struct {
	r         *rand.Rand
	lite      bool // SQLite, else PostgreSQL
	org, k, a string
	alias     int
	names     int
	ctes      []string
	limited   bool // another row may take the place of one that is missing
	noise     int  // how much there is that has nothing to do with the permissions, in percent
	focus     int  // how many subqueries have a permission, in percent
	sets      int  // how many are a UNION or the like, in percent
	named     int  // how many relations are a CTE, if there is one, in percent
}

// newSmall returns a generator for tables whose columns are names[p[0]] to names[p[2]].
func newSmall(r *rand.Rand, lite bool, p []int) *smallGen {
	g := &smallGen{r: r, lite: lite, noise: 10 + r.Intn(50), focus: r.Intn(80), sets: r.Intn(3) * 30, named: r.Intn(3) * 45}
	g.org, g.k, g.a = g.written(names[p[0]]), g.written(names[p[1]]), g.written(names[p[2]])
	return g
}

func (g *smallGen) chance(percent int) bool    { return g.r.Intn(100) < percent }
func (g *smallGen) pick(list ...string) string { return list[g.r.Intn(len(list))] }

func (g *smallGen) next() string {
	g.alias++
	return fmt.Sprintf("x%d", g.alias)
}

// some returns a number up to n, often 0 if there is little noise.
func (g *smallGen) some(n int) (k int) {
	for range n {
		if g.chance(g.noise) {
			k++
		}
	}
	return k
}

func (g *smallGen) mark() string {
	if g.names == 0 || !g.chance(6) { // else a name that is there already
		g.names++
	}
	name := fmt.Sprintf("F%d", g.names)
	return "\n-- @opt " + name + "\n"
}

// column returns a column with a small number. It is written without its table if
// alone says that there is one table only.
func (g *smallGen) column(x string) string { return x + "." + g.pick(g.k, g.a) }

func (g *smallGen) compare(scope []string) string {
	x := g.column(g.pick(scope...))
	if g.chance(30) {
		return x + " = " + g.column(g.pick(scope...))
	}
	return x + g.pick(" = ", " = ", " <> ", " < ", " >= ") + g.pick("0", "1", "2")
}

// orMark finds the names on conditions of an OR, as permission writes them.
// P is the start of those that cond puts on an AND inside an OR.
var orMark = regexp.MustCompile(`\(\n-- @opt (\w+)\n|-- @opt (\w+)\nOR |-- @opt (P\w+)`)

func inOR(src string) map[string]bool {
	or := map[string]bool{}
	for _, m := range orMark.FindAllStringSubmatch(src, -1) {
		or[m[1]+m[2]+m[3]] = true
	}
	return or
}

// permission is an OR with markers. leaf makes its conditions.
func (g *smallGen) permission(leaf func() string) string {
	s := "("
	for i := range 2 + g.r.Intn(2) {
		or := ""
		if i > 0 {
			or = "OR "
		}
		if g.chance(85) {
			s += g.mark()
		} else {
			s += "\n"
		}
		s += or + leaf()
	}
	return s + ")"
}

// tenant returns the condition that a listed table needs, or something that is
// not enough.
func (g *smallGen) tenant(x string, scope []string) string {
	c := x + "." + g.org + " = :org"
	switch n := g.r.Intn(40); {
	case n < 6:
		return ":org = " + x + "." + g.org
	case n < 10:
		return c + " AND " + g.compare(scope)
	case n < 14: // enough if the other one has its condition
		return x + "." + g.org + " = " + g.pick(scope...) + "." + g.org
	case n == 14:
		return g.compare(scope)
	case n == 15:
		return g.mark() + c
	case n == 16:
		return "(" + c + " OR " + g.compare(scope) + ")"
	case n == 17:
		return g.pick("", "NOT ") + "EXISTS (SELECT 1 FROM misc m WHERE " + c + g.pick("", " AND "+g.compare(append(scope, "m"))) + ")"
	case n == 18:
		return g.pick("NOT ("+c+")", c+" IS NOT NULL", x+"."+g.org+" >= :org", x+"."+g.org+" IN (:org, 2)")
	case n == 19:
		return c + " OR " + g.compare(scope)
	}
	return c
}

func (g *smallGen) cond(scope []string, depth int) string {
	n := g.r.Intn(24)
	if depth <= 0 && n >= 13 {
		n = g.r.Intn(13)
	}
	leaf := func() string { return g.compare(scope) }
	if len(g.ctes) > 0 && g.chance(g.named/2) {
		from := " FROM " + g.pick(g.ctes...) + " z"
		k := g.column(g.pick(scope...))
		return g.pick("EXISTS (SELECT 1"+from+")", "NOT EXISTS (SELECT 1"+from+" WHERE z.k = "+k+")", k+" NOT IN (SELECT z.k"+from+")")
	}
	switch {
	case n < 5:
		return leaf()
	case n < 9:
		return g.permission(leaf)
	case n == 9:
		p := g.permission(leaf)
		return g.pick("NOT "+p, p+" IS NOT TRUE", "CASE WHEN "+p+" THEN "+leaf()+" ELSE "+leaf()+" END")
	case n == 10: // an optional condition inside an OR
		c := "(" + leaf() + strings.Replace(g.mark(), "@opt F", "@opt P", 1) + "AND " + leaf() + ")"
		if g.chance(50) {
			return "(" + c + " OR " + leaf() + ")"
		}
		return "(" + leaf() + " OR " + c + ")"
	case n == 11:
		return g.pick("NOT ", "") + "(" + leaf() + g.pick(" OR ", " AND ") + leaf() + ")"
	case n == 12:
		return g.column(g.pick(scope...)) + " IS " + g.pick("", "NOT ") + "NULL"
	case n < 16:
		return "EXISTS (" + g.rows(scope, depth-1, false) + ")"
	case n < 18:
		return "NOT EXISTS (" + g.rows(scope, depth-1, false) + ")"
	case n < 22:
		z := g.next()
		return g.column(g.pick(scope...)) + g.pick(" IN ", " IN ", " NOT IN ") + "(SELECT " + z + "." + g.pick("k", "v") + " FROM (" + g.rows(scope, depth-1, false) + ") " + z + ")"
	}
	return g.scalar(scope, depth-1) + g.pick(" = ", " < ", " >= ") + g.pick("0", "1", "2")
}

// scalar returns a subquery that counts, or looks up a value.
func (g *smallGen) scalar(scope []string, depth int) string {
	from, where, own := g.from(scope, depth)
	switch g.r.Intn(10) {
	case 0:
		return "(SELECT max(" + g.column(own[0]) + ") FROM " + from + where + ")"
	case 1, 2, 3:
		return "(SELECT " + g.column(own[0]) + " FROM " + from + where + " ORDER BY 1 LIMIT 1)"
	}
	return "(SELECT " + g.count(own) + " FROM " + from + where + ")"
}

func (g *smallGen) count(own []string) string {
	x := g.pick(own...)
	list := []string{"count(*)", "count(*)", "count(" + x + "." + g.k + ")", "count(*) FILTER (WHERE " + x + "." + g.a + " < 2)"}
	return g.pick(list...)
}

// relation returns a table, a subquery or a CTE, and whether it is listed.
func (g *smallGen) relation(outer []string, depth int, x string) (sql, _ string, listed bool) {
	n := g.r.Intn(20)
	if len(g.ctes) > 0 && g.chance(g.named) {
		n = 7
	}
	switch {
	case n < 5 && depth > 0:
		return "(SELECT 2 AS " + g.org + ", z.k AS " + g.k + ", z.v AS " + g.a + " FROM (" + g.rows(outer, depth-1, false) + ") z) AS " + x, x, false
	case n < 8 && len(g.ctes) > 0:
		c := g.pick(g.ctes...)
		return "(SELECT 2 AS " + g.org + ", z.k AS " + g.k + ", z.v AS " + g.a + " FROM " + c + " z) AS " + x, x, false
	case n == 8 && depth > 0: // an argument of a function
		if g.lite {
			return "(SELECT 2 AS " + g.org + ", j.value AS " + g.k + ", j.value AS " + g.a + " FROM json_each(CASE WHEN " + g.scalar(outer, 0) + " < 2 THEN '[0, 1]' ELSE '[2]' END) j) AS " + x, x, false
		}
		return "(SELECT 2 AS " + g.org + ", j AS " + g.k + ", j AS " + g.a + " FROM generate_series(" + g.scalar(outer, 0) + ", 2) j) AS " + x, x, false
	case n < 12:
		return "misc AS " + x, x, false
	}
	return g.pick("docs", "notes") + " AS " + x, x, true
}

// from returns what follows FROM, the WHERE, and the aliases.
func (g *smallGen) from(outer []string, depth int) (from, where string, own []string) {
	var conds []string
	x := g.next()
	if len(outer) > 0 && g.chance(8) {
		x = g.pick(outer...) // hides the one further out
	}
	from, x, listed := g.relation(outer, depth, x)
	own = []string{x}
	scope := func() []string { return append(slices.Clone(own), outer...) }
	if listed {
		conds = append(conds, g.tenant(x, scope()))
	}
	for range g.some(2) {
		rel, x, listed := g.relation(outer, depth, g.next())
		kind := g.pick("JOIN", "JOIN", "LEFT JOIN", "LEFT JOIN", "RIGHT JOIN", "FULL JOIN")
		if g.lite && kind == "FULL JOIN" && g.chance(50) {
			kind = "CROSS JOIN"
		}
		on := x + "." + g.k + " = " + g.pick(own...) + "." + g.k
		own = append(own, x)
		var all []string
		if listed {
			switch {
			case kind == "FULL JOIN" || kind == "CROSS JOIN" || kind == "RIGHT JOIN" && g.chance(70) || g.chance(10):
				conds = append(conds, g.tenant(x, scope()))
			default:
				all = append(all, g.tenant(x, scope()))
			}
		}
		if g.chance(8) { // it says nothing about the tables before, if the JOIN is an outer one
			all = append(all, g.tenant(own[0], scope()))
		}
		if kind != "FULL JOIN" || g.lite { // PostgreSQL cannot run every FULL JOIN
			if g.chance(40) {
				all = append(all, g.cond(scope(), depth-1))
			}
			if g.chance(40) || len(all) == 0 {
				all = append(all, on)
			}
		} else {
			all = []string{on}
		}
		on = " ON " + strings.Join(all, " AND ")
		switch {
		case kind == "CROSS JOIN":
			on = ""
		case kind == "JOIN" && g.chance(25) && !strings.Contains(from, "@opt"):
			from, kind, on = "("+from, "JOIN", on+")"
		}
		from += " " + kind + " " + rel + on
	}
	if g.chance(g.focus) {
		conds = append(conds, g.permission(func() string { return g.compare(scope()) }))
	}
	for range g.some(2) {
		c := g.cond(scope(), depth)
		if g.chance(10) {
			c = g.mark() + c
		}
		conds = append(conds, c)
	}
	g.r.Shuffle(len(conds), func(i, j int) { conds[i], conds[j] = conds[j], conds[i] })
	if len(conds) > 0 {
		where = " WHERE " + strings.ReplaceAll(strings.Join(conds, " AND "), " AND \n", "\nAND \n")
	}
	return from, where, own
}

// having returns a HAVING. key is what the query groups by, or "".
func (g *smallGen) having(own []string, key string, all bool) string {
	count := func() string { return g.count(own) + g.pick(" = ", " < ", " > ") + g.pick("0", "1", "2") }
	leaf := count
	if key != "" {
		leaf = func() string {
			if g.chance(50) {
				return count()
			}
			return key + g.pick(" = ", " <> ", " < ") + g.pick("0", "1", "2")
		}
	}
	if !all && !g.chance(50) {
		return ""
	}
	if g.chance(35) {
		return " HAVING " + g.permission(leaf)
	}
	return " HAVING " + leaf()
}

// item writes an item of a select list. In the result, SQLite needs a CAST to tell
// the type of most values.
func (g *smallGen) item(value, name string, result bool) string {
	if g.lite && result {
		value = "CAST(" + value + " AS INTEGER)"
	}
	return value + " AS " + name
}

// rows returns a query with the columns k and v. It is used where the rows
// themselves matter, not only as a result.
func (g *smallGen) rows(outer []string, depth int, result bool) string {
	if !g.chance(g.sets) {
		return g.arm(outer, depth, result)
	}
	op := g.pick(" UNION ALL ", " UNION ", " INTERSECT ", " INTERSECT ", " EXCEPT ", " EXCEPT ")
	if g.chance(30) {
		return g.arm(outer, depth, result) + op + g.arm(outer, depth, result)
	}
	// Two arms that can have the same rows.
	keys := func() string {
		if len(g.ctes) > 0 && g.chance(g.named) {
			return "SELECT " + g.item("z.k", "k", result) + ", " + g.item("0", "v", result) + " FROM " + g.pick(g.ctes...) + " z"
		}
		from, where, own := g.from(outer, depth)
		return "SELECT " + g.item(g.pick(own...)+"."+g.k, "k", result) + ", " + g.item("0", "v", result) + " FROM " + from + where
	}
	if g.chance(60) {
		named, focus := g.named, g.focus
		g.named, g.focus = 0, 0 // many rows here, and permissions on the other side
		first := keys()
		g.named, g.focus = named, focus
		return first + op + keys()
	}
	from, where, own := g.from(outer, depth)
	one := "SELECT " + g.item("1", "k", result) + ", "
	a, b := one+g.item(g.count(own), "v", result)+" FROM "+from+where, one+g.item(g.pick("0", "1", "2"), "v", result)
	if g.chance(50) {
		a, b = b, a
	}
	return a + op + b
}

// values returns the columns k and a of one of the relations, which are those of a
// SELECT.
func (g *smallGen) values(own []string) (k, a string) {
	if len(own) == 1 && g.chance(30) {
		return g.alone(g.k), g.alone(g.a)
	}
	x := g.pick(own...)
	return x + "." + g.k, x + "." + g.a
}

func (g *smallGen) arm(outer []string, depth int, result bool) string {
	from, where, own := g.from(outer, depth)
	k, a := g.values(own)
	rest := " FROM " + from + where
	sel := func(key, value, rest string) string {
		return "SELECT " + g.item(key, "k", result) + ", " + g.item(value, "v", result) + rest
	}
	switch g.r.Intn(10) {
	case 0, 1:
		return sel("1", g.count(own), rest+g.having(own, "", false))
	case 2:
		return sel(a, g.count(own), rest+" GROUP BY "+a+g.having(own, a, false))
	case 3:
		return sel(k, "row_number() OVER (ORDER BY "+k+")", rest)
	case 4: // the aggregate is one of the query around it
		return sel("1", "(SELECT count("+k+"))", rest)
	case 5, 8:
		return sel(k, g.scalar(append(own, outer...), depth-1), rest)
	case 6:
		if !g.lite {
			return sel("1", g.pick(own...)+".count", rest) // count(x), unless there is such a column
		}
	case 7: // windows see what HAVING leaves
		return sel(a, "count(*) OVER ()", rest+" GROUP BY "+a+g.having(own, a, true))
	}
	return sel(k, a, rest)
}

// query returns the whole query. Column k tells which row it is. s may depend on
// what the permissions show, and is not compared.
func (g *smallGen) query() string {
	with := ""
	for range max(0, g.r.Intn(4)-1) {
		noise, focus := g.noise, g.focus
		g.noise, g.focus = noise/2, 90
		body, sep := g.rows(nil, 1, false), "WITH "
		g.noise, g.focus = noise, focus
		if with != "" {
			sep = ", "
		}
		name := fmt.Sprintf("w%d", len(g.ctes)+1)
		with += sep + name + " AS (" + body + ")"
		g.ctes = append(g.ctes, name)
	}
	if with != "" {
		with += " "
	}
	s := with + g.top()
	switch {
	case g.chance(g.sets):
		s = with + g.rows(nil, 2, true)
	case g.chance(12):
		g.limited = true
		s += " ORDER BY 1, 2 LIMIT " + g.pick("1", "2", "coalesce("+g.scalar(nil, 0)+", 0)")
	}
	return s
}

func (g *smallGen) top() string {
	if g.chance(50) {
		return g.arm(nil, 2, true)
	}
	from, where, own := g.from(nil, 2)
	key, a := g.values(own)
	alias := g.pick("s", "s", `"else"`, `"select"`, "naïf") // no column has these names
	sel := func(key, value, from string) string {
		return "SELECT " + g.item(key, "k", true) + ", " + g.item(value, alias, true) + " FROM " + from
	}
	if g.chance(30) {
		key = a
		return sel(key, g.count(own), from+where+" GROUP BY "+key+g.reread(alias, g.having(own, key, false), " HAVING "))
	}
	value := g.scalar(own, g.r.Intn(2))
	if g.chance(40) { // GROUP BY the value
		return sel("1", value, from+where+" GROUP BY "+g.pick("2", alias)+g.having(own, "", true))
	}
	return strings.Replace(sel(key, value, from), "SELECT ", g.pick("SELECT ", "SELECT DISTINCT "), 1) + g.reread(alias, where, " WHERE ")
}

// reread lets a condition read a value of the select list, as SQLite can.
func (g *smallGen) reread(alias, conds, head string) string {
	if !g.lite || !g.chance(40) {
		return conds
	}
	c := alias + g.pick(" = ", " < ", " >= ") + g.pick("0", "1")
	if conds == "" {
		return head + c
	}
	return strings.Replace(conds, head, head+c+" AND ", 1)
}

// pair is a small database, and the same without the rows of other tenants in
// listed tables.
type pair struct {
	all, own DB
	ddl      string
}

// pair opens databases with random rows in the columns org, k and a. If unique
// is set, no two rows of a table have the same k.
func (g *smallGen) pair(open func(ddl string) DB, unique bool) pair {
	all, own := "", ""
	for _, t := range []string{"docs", "notes", "misc"} {
		index := ""
		if unique {
			index = fmt.Sprintf(", UNIQUE (%s)", g.k)
		}
		ddl := fmt.Sprintf("CREATE TABLE %s (%s int, %s int, %s int%s);\n", t, g.org, g.k, g.a, index)
		all, own = all+ddl, own+ddl
		keys := g.r.Perm(4)
		for i := range g.r.Intn(5) {
			org, k := g.pick("1", "1", "2"), g.pick("0", "1", "2", "2", "NULL")
			if unique {
				k = fmt.Sprint(keys[i])
			}
			if i == 0 && t == "docs" {
				org = "2" // there is something to protect
			}
			row := fmt.Sprintf("INSERT INTO %s VALUES (%s, %s, %s);\n", t, org, k, g.pick("0", "1", "2"))
			all += row
			if org == "1" || t == "misc" {
				own += row
			}
		}
	}
	return pair{open(all), open(own), all}
}

// read returns the template of a query and the names that mark conditions of an OR.
// It returns nil if sqlopt rejects the query, or if it has many combinations.
func (g *smallGen) read(t *testing.T, d DB, src, org string) (*rt.Query, map[string]bool) {
	t.Helper()
	if strings.Count(src, "@opt") > 5 {
		return nil, nil
	}
	res, err := d.Read(src, map[string]string{"docs": org, "notes": org})
	if err != nil {
		if strings.Contains(err.Error(), "the database") || strings.Contains(err.Error(), "invalid with") {
			t.Fatalf("%v\n%s", err, src)
		}
		return nil, nil
	}
	if p := res.Tenant(); p >= 0 && res.Params[p] != "org" {
		return nil, nil // the tests give only :org the number of a tenant
	}
	return res.Template(d.Dialect.Placeholder()), inOR(src)
}

// scale is how many times longer than usual the tests on small queries run.
func scale(t *testing.T) int {
	s := os.Getenv("SQLOPT_SCALE")
	if s == "" {
		return 1
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Small checks the same as Whole on small queries: rows of other tenants do not
// matter, and forgetting a permission adds no row.
func Small(t *testing.T, open func(t *testing.T) func(ddl string) DB) {
	parallel(t)
	groups, size, n := 3*scale(t), 6, 12000
	if testing.Short() {
		groups, size, n = 1, 2, 500
	}
	accepted, compared, others, forgotten, gone := 0, 0, 0, 0, 0
	for i := range groups {
		t.Run(fmt.Sprint(i), func(t *testing.T) { // closes its databases at the end
			r := rand.New(rand.NewSource(int64(i)))
			p := r.Perm(len(names))
			cols := smallGen{r: r, org: quoted(names[p[0]]), k: quoted(names[p[1]]), a: quoted(names[p[2]])}
			var worlds []pair
			for range size {
				worlds = append(worlds, cols.pair(open(t), false))
			}
			lite := worlds[0].all.Dialect.Lex().BareColumns
			if !lite && !testing.Short() {
				n = 4000 // a server takes longer
			}
			for range n {
				g := newSmall(r, lite, p)
				src := g.query()
				q, or := g.read(t, worlds[0].all, src, names[p[0]])
				if q == nil {
					continue
				}
				accepted++
				run := func(d DB, on []bool) (lines, keys []string) {
					for _, line := range d.execute(t, q, on, nil, map[string]any{"org": 1}) {
						lines, keys = append(lines, strings.Join(line, " ")), append(keys, line[0])
					}
					slices.Sort(lines)
					return lines, keys
				}
				full := make([]bool, len(q.Frags))
				for i := range full {
					full[i] = i > 0
				}
				some, _ := shape(r, q)
				in := worlds
				if len(or) == 0 {
					in = worlds[:2] // nothing to forget
				}
				for _, w := range in {
					for _, on := range [][]bool{full, some} {
						lines, keys := run(w.all, on)
						compared++
						others += len(lines)
						if got, _ := run(w.own, on); !slices.Equal(got, lines) {
							t.Fatalf("rows of others matter: %q with them, %q without\n%s\n%s", lines, got, src, w.ddl)
						}
						for i := range on {
							if !on[i] || !or[q.Frags[i].Name] {
								continue
							}
							forgotten++
							_, fewer := run(w.all, without(q, on, i))
							gone += len(keys) - len(fewer)
							for _, k := range fewer {
								if g.limited && len(fewer) <= len(keys) {
									break // a LIMIT makes room for other rows, but not for more
								}
								if g.limited || !slices.Contains(keys, k) {
									t.Fatalf("without %s, the row %s appears\n%s\n%s", q.Frags[i].Name, k, src, w.ddl)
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
	t.Logf("%d accepted, run %d times, %d rows; %d names forgotten, %d rows gone", accepted, compared, others, forgotten, gone)
	if accepted < groups*n/50 || others < compared/4 || forgotten < compared/20 || gone == 0 {
		t.Error("the queries show too little")
	}
}

// without returns the selection without fragment i and those inside it.
func without(q *rt.Query, on []bool, i int) []bool {
	less := slices.Clone(on)
	less[i] = false
	for j := range less { // parents come first
		less[j] = less[j] && (q.Frags[j].Parent == 0 || less[q.Frags[j].Parent])
	}
	return less
}

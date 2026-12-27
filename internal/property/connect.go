package property

import (
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/rt"
)

// sharing has five documents of one tenant. One of them is shared with user 7.
const sharing = `CREATE TABLE users (id int PRIMARY KEY, name text NOT NULL);
CREATE TABLE documents (id int PRIMARY KEY, org_id int NOT NULL, owner_id int NOT NULL, title text NOT NULL);
CREATE TABLE shares (document_id int NOT NULL, user_id int NOT NULL);
CREATE TABLE comments (id int PRIMARY KEY, org_id int NOT NULL, document_id int NOT NULL, body text NOT NULL);
INSERT INTO users VALUES (6, 'admin'), (7, 'bob');
INSERT INTO documents VALUES (1, 1, 6, 'a'), (2, 1, 6, 'b'), (3, 1, 6, 'c'), (4, 1, 6, 'd'), (5, 1, 6, 'e');
INSERT INTO shares VALUES (2, 7);
INSERT INTO comments VALUES (1, 1, 1, 'x'), (2, 1, 2, 'x'), (3, 1, 3, 'x'), (4, 1, 4, 'x'), (5, 1, 5, 'x');
`

// Unconnected runs queries with a connection missing. The database accepts them
// and gives too many rows; sqlopt must not. The query after each is the right one.
func Unconnected(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	d := open(sharing)
	const doc = "SELECT d.id FROM documents d WHERE d.org_id = :org AND "
	const change = "UPDATE comments SET body = 'y' FROM documents d WHERE d.org_id = :org AND d.id = :doc AND comments.org_id = :org"
	const remove = "DELETE FROM documents WHERE org_id = :org AND documents.id IN (SELECT "
	for _, c := range []struct {
		sql  string
		rows int
		want string // "" for a query that is right
	}{
		{doc + "d.id IN (SELECT id FROM shares WHERE user_id = :viewer)", 5, "id can be a column of d"},
		{doc + "d.id IN (SELECT document_id FROM shares WHERE user_id = :viewer)", 1, ""},
		{doc + "EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :viewer)", 5, "nothing connects this subquery"},
		{doc + "EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :viewer AND s.document_id = d.id)", 1, ""},
		{"SELECT d.id FROM documents d JOIN shares s ON s.user_id = :viewer WHERE d.org_id = :org", 5, "nothing connects s"},
		{"SELECT d.id FROM documents d JOIN shares s ON s.document_id = s.document_id AND s.user_id = :viewer WHERE d.org_id = :org", 5, "nothing connects s"},
		{"SELECT d.id FROM documents d JOIN shares s ON s.document_id = d.id AND s.user_id = :viewer WHERE d.org_id = :org", 1, ""},
		{"SELECT d.id FROM documents d, shares s WHERE d.org_id = :org AND (d.owner_id = :viewer OR s.user_id = :viewer)", 5, "nothing connects s"},
		{"SELECT d.id FROM documents d LEFT JOIN shares s ON s.document_id = d.id WHERE d.org_id = :org AND (d.owner_id = :viewer OR s.user_id = :viewer)", 1, ""},
		{"SELECT d.id FROM documents d JOIN (SELECT document_id FROM shares WHERE user_id = :viewer) s ON true WHERE d.org_id = :org", 5, "nothing connects s"},
		{"SELECT d.id FROM documents d JOIN (SELECT document_id FROM shares WHERE user_id = :viewer) s ON s.document_id = d.id WHERE d.org_id = :org", 1, ""},
		{"WITH s AS (SELECT document_id FROM shares WHERE user_id = :viewer) SELECT d.id FROM documents d, s WHERE d.org_id = :org", 5, "nothing connects s"},
		{"WITH s AS (SELECT document_id FROM shares WHERE user_id = :viewer) SELECT d.id FROM documents d, s WHERE d.org_id = :org AND d.id = s.document_id", 1, ""},
		{"SELECT d.id FROM documents d JOIN shares s ON s.user_id = :viewer WHERE d.org_id = :org\n-- @opt Fix\nAND s.document_id = d.id", 5, "nothing connects s"},
		{change + " RETURNING comments.id", 5, "nothing connects d"},
		{change + " AND comments.document_id = d.id RETURNING comments.id", 1, ""},
		{remove + "id FROM shares WHERE user_id = :viewer) RETURNING id", 5, "id can be a column of documents"},
		{remove + "document_id FROM shares WHERE user_id = :viewer) RETURNING id", 1, ""},
		// Meant for every row.
		{"SELECT d.id FROM documents d CROSS JOIN shares s WHERE d.org_id = :org AND s.user_id = :viewer", 5, ""},
		{doc + "CAST(:admin AS int) IN (SELECT u.id FROM users u WHERE u.name = 'admin')", 5, ""},
		{doc + "CAST(:viewer AS int) IN (SELECT u.id FROM users u WHERE u.name = 'admin')", 0, ""},
	} {
		if strings.Contains(c.sql, "@opt") {
			c.sql += "\n-- @opt Title\nAND d.title <> 'z'" // a query needs a filter, and Fix is the one that is forgotten
		}
		loose, err := d.Read(c.sql, nil)
		if err != nil {
			t.Errorf("%v\n%s", err, c.sql)
			continue
		}
		q := loose.Template(d.Dialect.Placeholder())
		on := make([]bool, len(q.Frags))
		if _, err := d.Run("BEGIN", nil); err != nil {
			t.Fatal(err)
		}
		if rows := d.execute(t, q, on, nil, map[string]any{"org": 1, "viewer": 7, "admin": 6, "doc": 2}); len(rows) != c.rows {
			t.Errorf("%d rows, want %d\n%s", len(rows), c.rows, c.sql)
		}
		if _, err := d.Run("ROLLBACK", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := d.read(c.sql, check.Options{}); c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("got %v, want %q\n%s", err, c.want, c.sql)
		}
	}
}

// connectGen writes queries that link every relation to an earlier one by the
// column k, and sometimes forgets that. The database can tell, because the tables
// m1 to m3 hold every k and the table sN, which is used in one subquery at most, holds
// all but N. If nothing is forgotten, all k of a row are the same, and none is N.
type connectGen struct {
	r                  *rand.Rand
	lite               bool
	alias, names, subs int
	ctes               []string
	outer              bool // a name is one of a table outside, without saying so
}

const lastKey = 6

func (g *connectGen) chance(percent int) bool    { return g.r.Intn(100) < percent }
func (g *connectGen) pick(list ...string) string { return list[g.r.Intn(len(list))] }

func (g *connectGen) next() string {
	g.alias++
	return fmt.Sprintf("x%d", g.alias)
}

func (g *connectGen) mark(kind string) string {
	g.names++
	return fmt.Sprintf("\n-- @opt %s%d\n", kind, g.names)
}

// links returns a condition that makes the k of two relations equal.
func (g *connectGen) links(x, y string) string {
	a, b := x+".k", y+".k"
	if g.chance(50) {
		a, b = b, a
	}
	z := g.next()
	list := []string{a + " = " + b, a + " = " + b, a + " - " + b + " = 0", "NOT " + a + " <> " + b, "NOT (" + a + " <> " + b + " OR " + x + ".v = 8)",
		"(" + a + " = " + b + " AND " + y + ".v = 7)", a + " BETWEEN " + b + " AND " + b, a + " IN (0, " + b + ")",
		"(" + a + " = " + b + " OR " + x + ".v = 8)", "CASE WHEN " + a + " = " + b + " THEN " + x + ".v = 7 ELSE 1 = 0 END",
		a + " IN (SELECT " + z + ".k FROM m1 " + z + " WHERE " + z + ".k = " + b + ")",
		a + " = (SELECT max(m1k) FROM m1 " + z + " WHERE " + z + ".k = " + b + ")",
		"EXISTS (SELECT 1 FROM m2 " + z + " WHERE " + z + ".k = " + a + " AND " + z + ".k = " + b + ")",
		"0 < (SELECT count(*) FROM m2 " + z + " WHERE " + z + ".k = " + a + " AND m2k = " + b + ")"}
	if g.names < 4 && g.chance(10) {
		return "(" + g.mark("P") + a + " = " + b + g.mark("P") + "OR " + b + " = " + a + ")"
	}
	return g.pick(list...)
}

// noise returns a condition that is true and links nothing.
func (g *connectGen) noise(x, y string) string {
	if g.names < 4 && g.chance(8) {
		return "(" + g.mark("P") + x + ".k = " + y + ".k" + g.mark("P") + "OR " + x + ".v = 7)"
	}
	return g.pick(x+".v = 7", x+".k = "+x+".k", x+".k > 0", "1 = 1", "("+x+".v = 7 OR "+y+".v = 7)",
		"("+x+".v = 7 AND "+y+".v = 7)", "NOT ("+x+".v = 8 OR "+y+".v = 8)",
		"EXISTS (SELECT 1 FROM m1 z WHERE z.k = "+x+".k AND "+y+".v = 7)")
}

// link is one of the two.
func (g *connectGen) link(x, y string) string {
	if g.chance(12) {
		return g.noise(x, y)
	}
	return g.links(x, y)
}

// relation returns a relation on table. It is linked by itself if it could use y.
func (g *connectGen) relation(table, x, y string) (sql string, linked bool) {
	z := g.next()
	switch g.r.Intn(9) {
	case 0:
		return "(SELECT " + z + ".k, " + z + ".v FROM " + table + " " + z + ") " + x, false
	case 1:
		return "(SELECT * FROM " + table + ") " + x, false
	case 2:
		name := fmt.Sprintf("w%d_%s", len(g.ctes)+1, table)
		g.ctes = append(g.ctes, g.pick(name+" AS (SELECT * FROM "+table+")", name+" (k, v) AS (SELECT "+table+"k, v FROM "+table+")"))
		return name + " " + x, false
	case 3, 4:
		if y != "" && !g.lite {
			return "LATERAL (SELECT " + z + ".k, " + z + ".v FROM " + table + " " + z + " WHERE " + g.link(z, y) + ") " + x, true
		}
	}
	return table + " " + x, false
}

// from returns relations and conditions. Without tables, it takes those with every
// k. The relations of a subquery after EXISTS are linked to outside as well.
func (g *connectGen) from(tables []string, outside string, depth int) (from string, conds, own []string) {
	top := tables == nil
	if top {
		for range 1 + g.r.Intn(3) {
			tables = append(tables, g.pick("m1", "m2", "m3"))
		}
	}
	x := g.next()
	from, _ = g.relation(tables[0], x, "")
	own = []string{x}
	commas := ""
	joined := own // those that an ON can use
	for i, table := range tables[1:] {
		x, y := g.next(), g.pick(own...)
		own = append(own, x)
		switch kind := g.r.Intn(6); {
		case kind == 0:
			rel, _ := g.relation(table, x, "")
			commas += ", " + rel
			conds = append(conds, g.link(x, y))
			continue
		case kind == 1 && i == 0: // later the names would be ambiguous
			from += g.pick(" NATURAL JOIN "+table+" "+x, " JOIN "+table+" "+x+" USING (k)")
			joined = append(joined, x)
			continue
		}
		y = g.pick(joined...)
		joined = append(joined, x)
		rel, linked := g.relation(table, x, y)
		on := "1 = 1"
		if !linked {
			on = g.link(x, y)
		}
		if top && g.names < 4 && g.chance(20) {
			m := g.mark("J")
			from += m
			if g.chance(30) { // the condition has the same name
				conds = append(conds, m+on)
				on = x + ".v = 7"
			}
		} else if g.chance(30) {
			conds = append(conds, on)
			on = x + ".v = 7"
		}
		kind := " JOIN "
		if top && g.chance(30) { // in a subquery, what it does not find makes no difference
			kind = " LEFT JOIN "
		}
		from += kind + rel + " ON " + on
	}
	from += commas
	if outside != "" {
		conds = append(conds, g.link(g.pick(own...), outside))
	}
	for depth > 0 && g.subs < 3 && g.chance(40) {
		c := g.sub(g.pick(own...), depth-1)
		if g.names < 4 && g.chance(20) {
			c = g.mark("S") + c
		}
		conds = append(conds, c)
	}
	g.r.Shuffle(len(conds), func(i, j int) { conds[i], conds[j] = conds[j], conds[i] })
	return from, conds, own
}

// sub returns a condition with a subquery on tables that have a k less.
func (g *connectGen) sub(x string, depth int) string {
	var tables []string
	for range 1 + g.r.Intn(2) {
		g.subs++
		tables = append(tables, fmt.Sprintf("s%d", g.subs))
	}
	exists, outside := g.chance(60), x
	if !exists {
		outside = ""
	}
	from, conds, own := g.from(tables, outside, depth)
	y := g.pick(own...)
	if g.chance(5) { // ok is a column of the table outside
		g.outer = true
		return g.pick("EXISTS (SELECT 1 FROM "+from+where(append(conds, y+".k = ok"))+")", x+".k IN (SELECT ok FROM "+from+where(conds)+")")
	}
	if exists {
		return "EXISTS (SELECT " + g.pick("1", "*", y+".k") + " FROM " + from + where(conds) + ")"
	}
	return x + ".k IN (SELECT " + y + ".k FROM " + from + where(conds) + ")"
}

func where(conds []string) string {
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.ReplaceAll(strings.Join(conds, " AND "), " AND \n", "\nAND \n")
}

func (g *connectGen) query() string {
	from, conds, own := g.from(nil, "", 2)
	if g.outer {
		from += ", o"
		conds = append(conds, "o.k = "+own[0]+".k")
	}
	list := []string{}
	for i, x := range own {
		list = append(list, fmt.Sprintf("CAST(%s.k AS int) AS k%d", x, i))
	}
	with := ""
	if len(g.ctes) > 0 {
		with = "WITH " + strings.Join(g.ctes, ", ") + " "
	}
	return with + "SELECT " + strings.Join(list, ", ") + " FROM " + from + where(conds)
}

// Connections forgets connections at random, and compares what sqlopt finds with
// the rows that the database returns for every selection.
func Connections(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	ddl := ""
	for _, name := range []string{"m1", "m2", "m3", "o", "s1", "s2", "s3", "s4"} {
		own := name + "k"
		ddl += "CREATE TABLE " + name + " (k int, v int, " + own + " int);\n"
		for k := 1; k <= lastKey; k++ {
			if name != fmt.Sprintf("s%d", k) {
				ddl += fmt.Sprintf("INSERT INTO %s VALUES (%d, 7, %[2]d);\n", name, k)
			}
		}
	}
	d := open(ddl)
	lite := d.Dialect.Lex().BareColumns
	n, accepted, rejected, outer := 3000*scale(t), 0, 0, 0
	switch {
	case testing.Short():
		n = 300
	case !lite:
		n /= 3 // a server takes longer
	}
	r := rand.New(rand.NewSource(29))
	for range n {
		g := &connectGen{r: r, lite: lite}
		src := g.query()
		loose, err := d.Read(src, nil)
		if err != nil {
			if strings.Contains(err.Error(), "the database") || strings.Contains(err.Error(), "invalid with") {
				t.Fatalf("%v\n%s", err, src)
			}
			continue // the rules for markers
		}
		q := loose.Template(d.Dialect.Placeholder())
		wrong := ""
		for bits := range 1 << (len(q.Frags) - 1) {
			on := make([]bool, len(q.Frags))
			for i := range on {
				on[i] = i > 0 && bits>>(i-1)&1 != 0
			}
			if slices.ContainsFunc(q.Frags, func(f rt.Frag) bool { return f.Parent != 0 && on[slices.Index(q.Frags, f)] && !on[f.Parent] }) {
				continue
			}
			text, _, err := rt.Render(q, on, nil)
			if err != nil {
				t.Fatal(err)
			}
			text = text[strings.Index(text, "SELECT CAST("):] // without the common table expressions
			for _, row := range d.execute(t, q, on, nil, nil) {
				keys := slices.Compact(slices.Sorted(slices.Values(row)))
				keys = slices.DeleteFunc(keys, func(k string) bool { return k == "NULL" })
				if len(keys) > 1 || len(keys) == 1 && regexp.MustCompile("[ _]s"+keys[0]+`\b`).MatchString(text) {
					wrong = fmt.Sprintf("row %v of %s", row, text)
				}
			}
		}
		_, err = d.read(src, check.Options{})
		if (err != nil) != (wrong != "" || g.outer) {
			t.Fatalf("sqlopt says %v, but the database %q\n%s", err, wrong, src)
		}
		switch {
		case err == nil:
			accepted++
		case !strings.Contains(err.Error(), "nothing connects") && !strings.Contains(err.Error(), "ok can be a column of o"):
			t.Fatalf("%v\n%s", err, src)
		case wrong == "":
			outer++
		default:
			rejected++
		}
	}
	t.Logf("%d accepted, %d rejected with wrong rows, %d with a name of a table outside only", accepted, rejected, outer)
	if accepted < n/4 || rejected < n/10 || outer == 0 {
		t.Error("the queries show too little")
	}
}

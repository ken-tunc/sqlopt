package property

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// Family has the tables of the tests about parents and children. Every row
// belongs to a tenant, but only docs has a column for it.
const Family = `CREATE TABLE people (id int PRIMARY KEY NOT NULL);
CREATE TABLE docs (id int PRIMARY KEY NOT NULL, org int NOT NULL);
CREATE TABLE files (id int PRIMARY KEY NOT NULL, doc int NOT NULL REFERENCES docs, v int NOT NULL);
CREATE TABLE pages (id int PRIMARY KEY NOT NULL, file int NOT NULL REFERENCES files, v int NOT NULL);
CREATE TABLE notes (doc int PRIMARY KEY NOT NULL REFERENCES docs, v int NOT NULL);
CREATE TABLE lines (id int PRIMARY KEY NOT NULL, note int REFERENCES notes, v int NOT NULL);
`

// familyRows returns the rows of two tenants, and those of tenant 1 alone. Ids of
// all tables are the same few numbers, so that a wrong comparison finds something.
func familyRows(r *rand.Rand) (all, own string) {
	parents := map[string][]int{} // table -> tenant of each id
	add := func(table string, org int, sql string) {
		sql = fmt.Sprintf("INSERT INTO %s VALUES (%s);\n", table, sql)
		all += sql
		if org != 2 {
			own += sql
		}
		parents[table] = append(parents[table], org)
	}
	for id := range 6 {
		add("people", 0, fmt.Sprint(id))
		org := 1 + r.Intn(2)
		add("docs", org, fmt.Sprintf("%d, %d", id, org))
	}
	docs := parents["docs"]
	for id := range 9 {
		doc := r.Intn(6)
		add("files", docs[doc], fmt.Sprintf("%d, %d, %d", id, doc, r.Intn(3)))
	}
	for id := range 9 {
		file := r.Intn(9)
		add("pages", parents["files"][file], fmt.Sprintf("%d, %d, %d", id, file, r.Intn(3)))
	}
	for doc := range 6 {
		add("notes", docs[doc], fmt.Sprintf("%d, %d", doc, r.Intn(3)))
	}
	for id := range 6 {
		note := r.Intn(6)
		add("lines", docs[note], fmt.Sprintf("%d, %d, %d", id, note, r.Intn(3)))
	}
	return all, own
}

// familyClasses are the settings. In a guarded database, docs is left to it.
func familyClasses(guarded bool) schema.Classes {
	link := func(column, parent, ref, key string) schema.Link {
		return schema.Link{Column: column, Parent: parent, Ref: ref, Key: key, Refuses: true}
	}
	out := schema.Classes{
		Require: map[string]string{"docs": "org"},
		Through: map[string]schema.Link{
			"files": link("doc", "docs", "id", "docs.id"), "pages": link("file", "files", "id", "files.id"),
			"notes": link("doc", "docs", "id", "docs.id"), "lines": link("note", "notes", "doc", "docs.id"),
		},
	}
	note := out.Through["lines"]
	note.Refuses = false
	out.Through["lines"] = note
	if guarded {
		out.Require, out.Guarded = nil, map[string]bool{"docs": true}
	}
	return out
}

// familyKeys has the columns with ids, and what they identify.
var familyKeys = map[string][][2]string{
	"people": {{"id", "person"}}, "docs": {{"id", "doc"}}, "files": {{"id", "file"}, {"doc", "doc"}},
	"pages": {{"id", "page"}, {"file", "file"}}, "notes": {{"doc", "doc"}}, "lines": {{"id", "line"}, {"note", "doc"}},
}

type familyGen struct {
	r       *rand.Rand
	n, opts int
	guarded bool
}

func (g *familyGen) chance(percent int) bool    { return g.r.Intn(100) < percent }
func (g *familyGen) pick(list ...string) string { return list[g.r.Intn(len(list))] }

func (g *familyGen) relation() (table, alias string) {
	g.n++
	return g.pick("docs", "docs", "docs", "files", "files", "pages", "notes", "lines", "people"), fmt.Sprintf("t%d", g.n)
}

func (g *familyGen) mark(percent int) string {
	if g.opts < 3 && g.chance(percent) {
		g.opts++
		return fmt.Sprintf("\n-- @opt F%d\n", g.opts)
	}
	return " "
}

// equal compares ids of two relations, mostly of the same kind.
func (g *familyGen) equal(table, alias string, others [][2]string) string {
	type pair struct{ a, b string }
	var right, wrong []pair
	for _, o := range others {
		for _, x := range familyKeys[table] {
			for _, y := range familyKeys[o[0]] {
				p := pair{alias + "." + x[0], o[1] + "." + y[0]}
				if x[1] == y[1] {
					right = append(right, p)
				} else {
					wrong = append(wrong, p)
				}
			}
		}
	}
	if len(right) == 0 || len(wrong) > 0 && g.chance(10) {
		right = wrong
	}
	p := right[g.r.Intn(len(right))]
	if g.chance(50) {
		p.a, p.b = p.b, p.a
	}
	return p.a + g.pick(" = ", " = ", " = ", " = ", " = ", " = ", " <= ") + p.b
}

// inside compares an id with those of a subquery.
func (g *familyGen) inside(table, alias string) string {
	keys := familyKeys[table]
	key := keys[len(keys)-1]
	other, y := g.relation()
	for range 5 { // look for one with the same kind of id
		if slices.ContainsFunc(familyKeys[other], func(k [2]string) bool { return k[1] == key[1] }) {
			break
		}
		other, _ = g.relation()
	}
	column := familyKeys[other][0]
	for _, k := range familyKeys[other] {
		if k[1] == key[1] {
			column = k
		}
	}
	from, where := g.from([][2]string{{other, y}}, 1)
	sql := "SELECT " + y + "." + column[0] + " FROM " + from + where
	if g.chance(5) {
		sql += " UNION SELECT x.doc FROM files x"
	}
	return alias + "." + key[0] + g.pick(" IN ", " IN ", " IN ", " IN ", " IN ", " NOT IN ") + "(" + sql + ")"
}

// from joins relations to the first one, which is compared with those outside.
func (g *familyGen) from(first [][2]string, more int, outside ...[2]string) (from, where string) {
	table, alias := first[0][0], first[0][1]
	from = table + " " + alias
	refs := [][2]string{{table, alias}}
	var conds []string
	tenant := func(alias string) string { return alias + ".org = :org" }
	needs := func(table string) bool { return table == "docs" && !g.guarded && !g.chance(4) }
	if needs(table) {
		conds = append(conds, tenant(alias))
	}
	if len(outside) > 0 {
		conds = append(conds, g.equal(table, alias, outside))
	}
	for range g.r.Intn(more + 1) {
		table, alias := g.relation()
		on := g.equal(table, alias, refs)
		if g.chance(15) {
			on += g.pick(" AND ", " AND ", " OR ") + alias + "." + familyKeys[table][0][0] + " > 1"
		}
		kind := g.pick("JOIN", "JOIN", "JOIN", "JOIN", "LEFT JOIN", "RIGHT JOIN", ",")
		if strings.Contains(from, ", ") {
			kind = "," // an ON cannot see what is before the comma
		} else if kind == "," && strings.Contains(from, "JOIN") {
			kind = "JOIN"
		}
		if needs(table) {
			if kind != "," && kind != "RIGHT JOIN" && g.chance(50) {
				on += " AND " + tenant(alias)
			} else {
				conds = append(conds, tenant(alias))
			}
		}
		if kind == "," {
			from += ", " + table + " " + alias
			conds = append(conds, on)
		} else {
			mark := " "
			if kind == "JOIN" && len(outside) == 0 {
				mark = g.mark(8)
			}
			from += mark + kind + " " + table + " " + alias + " ON " + on
		}
		refs = append(refs, [2]string{table, alias})
	}
	for _, x := range refs {
		if g.chance(12) && x[0] != "people" && x[0] != "docs" && more > 1 {
			conds = append(conds, g.inside(x[0], x[1]))
		}
	}
	if more > 1 && g.chance(25) {
		sub, y := g.relation()
		f, w := g.from([][2]string{{sub, y}}, 1, refs...)
		conds = append(conds, g.pick("EXISTS", "NOT EXISTS")+" (SELECT 1 FROM "+f+w+")")
	}
	for i := range conds {
		if g.chance(4) {
			conds[i] = "(" + conds[i] + " OR 1 = 0)"
		}
		if len(outside) == 0 && more > 1 && i > 0 {
			conds[i] = g.mark(5) + conds[i]
		}
	}
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	return from, where
}

// Children runs random queries on two databases that differ only in rows of
// another tenant. If sqlopt accepts a query, its rows are the same.
func Children(t *testing.T, open func(ddl string) DB, guarded bool) {
	parallel(t)
	r := rand.New(rand.NewSource(7))
	worlds, n := 4, 1500
	if testing.Short() {
		worlds, n = 1, 300
	}
	accepted, children, rows := 0, 0, 0
	for range worlds {
		all, own := familyRows(r)
		d, alone := open(Family+all), open(Family+own)
		for range n {
			g := &familyGen{r: r, guarded: guarded}
			table, alias := g.relation()
			from, where := g.from([][2]string{{table, alias}}, 2)
			sql := "SELECT " + alias + "." + familyKeys[table][0][0] + " AS id, CAST(count(*) AS int) AS n FROM " + from + where + " GROUP BY " + alias + "." + familyKeys[table][0][0]
			res, err := d.read(sql, check.Options{Classes: familyClasses(guarded), Unconnected: true})
			if err != nil {
				if strings.Contains(err.Error(), "the database") {
					t.Fatalf("%v\n%s", err, sql)
				}
				continue
			}
			accepted++
			if slices.ContainsFunc([]string{" files ", " pages ", " notes ", " lines "}, func(table string) bool { return strings.Contains(sql, table) }) {
				children++
			}
			q := res.Template(d.Dialect.Placeholder())
			on, _ := shape(r, q)
			run := func(d DB) (out []string) {
				for _, line := range d.execute(t, q, on, nil, map[string]any{"org": 1}) {
					out = append(out, strings.Join(line, " "))
				}
				slices.Sort(out)
				return out
			}
			full := run(d)
			rows += len(full)
			if got := run(alone); !slices.Equal(got, full) {
				t.Fatalf("rows of others matter: %v with them, %v without\n%s\n%s", full, got, sql, all)
			}
		}
	}
	t.Logf("%d of %d accepted, %d with children, %d rows", accepted, worlds*n, children, rows)
	if children < worlds*n/10 || rows < accepted {
		t.Error("the queries show too little")
	}
}

// ChildWrites runs random changes of children for one tenant. If sqlopt accepts
// one, the rows of the other tenant are the same afterwards, and it has no new ones.
func ChildWrites(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	r := rand.New(rand.NewSource(8))
	worlds, n := 3, 700
	if testing.Short() {
		worlds, n = 1, 250
	}
	accepted, changed, refused := 0, 0, 0
	for range worlds {
		all, _ := familyRows(r)
		d := open(Family + all)
		others := func() string {
			out := ""
			for _, sql := range []string{
				"SELECT f.id, f.doc, f.v FROM files f JOIN docs d ON d.id = f.doc WHERE d.org = 2 ORDER BY 1",
				"SELECT p.id, p.file, p.v FROM pages p JOIN files f ON f.id = p.file JOIN docs d ON d.id = f.doc WHERE d.org = 2 ORDER BY 1",
				"SELECT n.doc, n.v FROM notes n JOIN docs d ON d.id = n.doc WHERE d.org = 2 ORDER BY 1",
				"SELECT l.id, l.note, l.v FROM lines l LEFT JOIN docs d ON d.id = l.note WHERE d.org = 2 OR d.org IS NULL ORDER BY 1",
			} {
				rows, err := d.Run(sql, nil)
				if err != nil {
					t.Fatal(err)
				}
				out += fmt.Sprintln(rows)
			}
			return out
		}
		before := others()
		for range n {
			g := &familyGen{r: r, n: 10}
			sql := g.write()
			res, err := d.read(sql, check.Options{Classes: familyClasses(false), Unconnected: true})
			if err != nil {
				if strings.Contains(err.Error(), "the database") {
					t.Fatalf("%v\n%s", err, sql)
				}
				continue
			}
			accepted++
			q := res.Template(d.Dialect.Placeholder())
			if _, err := d.Run("BEGIN", nil); err != nil {
				t.Fatal(err)
			}
			got, err := d.try(q, make([]bool, len(q.Frags)), nil, map[string]any{"org": 1, "key": r.Intn(9), "id": r.Intn(12), "new": 20, "v": 7})
			if err != nil {
				refused++ // NOT NULL or a key that is there already
			} else if changed += len(got); others() != before {
				t.Fatalf("rows of the other tenant changed\n%s\n%s", sql, all)
			}
			if _, err := d.Run("ROLLBACK", nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("%d of %d accepted, %d rows changed, %d refused", accepted, worlds*n, changed, refused)
	if accepted < worlds*n/8 || changed < accepted/8 {
		t.Error("the changes show too little")
	}
}

// parents returns a subquery for the key of a parent of table.
func (g *familyGen) parents(table string) string {
	and := func() string {
		if g.chance(6) {
			return ""
		}
		return " AND d.org = :org"
	}
	key := "d.id = :key"
	switch {
	case table == "pages":
		return "SELECT " + g.pick("f.id", "f.id", "f.id", "d.id", "f.doc") + " FROM files f JOIN docs d ON d.id = f.doc WHERE f.id = :key" + and()
	case table == "lines":
		return "SELECT n.doc FROM notes n JOIN docs d ON d.id = n.doc WHERE " + key + and()
	}
	return "SELECT " + g.pick("d.id", "d.id", "d.id", "d.id", "d.id", "d.org") + " FROM docs d WHERE " + key + and()
}

func (g *familyGen) write() string {
	table := g.pick("files", "files", "pages", "notes", "lines")
	keys := familyKeys[table]
	link := keys[len(keys)-1][0]
	id := keys[0][0]
	mine := link + " IN (" + strings.Replace(strings.Replace(g.parents(table), "f.id = :key", "f.id >= 0", 1), "d.id = :key", "d.id >= 0", 1) + ")"
	if g.chance(8) {
		mine = link + " = :key"
	}
	switch g.r.Intn(6) {
	case 0:
		set := g.pick("v = :v", "v = :v", "v = :v", link+" = :key", "v = :v, "+link+" = "+link+" + 1")
		return "UPDATE " + table + " SET " + set + " WHERE " + id + " = :id AND " + mine + " RETURNING " + id
	case 1:
		return "DELETE FROM " + table + " WHERE v = :v - 6 AND " + mine + " RETURNING " + id
	case 2:
		return "UPDATE " + table + " SET v = :v FROM docs d WHERE d.org = :org AND " + table + "." + g.pick(link, link, id) + " = d.id RETURNING " + table + "." + id
	}
	value := "(" + g.parents(table) + ")"
	if g.chance(10) {
		value = ":key"
	}
	end := ""
	if g.chance(40) {
		end = " ON CONFLICT (" + id + ") DO " + g.pick("NOTHING", "UPDATE SET v = :v", "UPDATE SET v = :v WHERE "+table+"."+link+" = excluded."+link,
			"UPDATE SET v = :v WHERE "+table+"."+link+" = excluded."+link, "UPDATE SET v = :v WHERE "+table+"."+link+" = :key", "UPDATE SET "+link+" = excluded."+link+" WHERE "+table+"."+link+" = excluded."+link)
	}
	number := g.pick(":new", ":id")
	columns, row := "id, "+link+", v", number+", "+value+", 5"
	if table == "notes" {
		columns, row = "doc, v", value+", 5"
	}
	if g.chance(35) { // the same as a SELECT
		sub := g.parents(table)
		item, rest, _ := strings.Cut(strings.TrimPrefix(sub, "SELECT "), " FROM ")
		list := "CAST(" + number + " AS int), " + item + ", 5"
		if table == "notes" {
			list = item + ", 5"
		}
		return "INSERT INTO " + table + " (" + columns + ") SELECT " + list + " FROM " + rest + end + " RETURNING " + id
	}
	if g.chance(20) {
		row += "), (" + strings.Replace(row, number, number+" + 1", 1)
	}
	return "INSERT INTO " + table + " (" + columns + ") VALUES (" + row + ")" + end + " RETURNING " + id
}

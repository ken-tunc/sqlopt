package query

import "slices"

// SQL accepts a table that has nothing to do with the rest of the query. A
// permission check is true for every row then:
//
//	d.id IN (SELECT id FROM shares WHERE user_id = :v)    -- shares has no id, so this is d.id
//	EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :v)  -- s.document_id = d.id is missing
//
// The code here finds both. Conditions are links between relations, and all
// relations of a SELECT, UPDATE or DELETE must hang together. It is cautious: a
// name whose relation it cannot tell links nothing.

// link says that a condition uses both relations. It is there if the fragment
// name is selected.
type link struct {
	a, b *tableRef
	name int
	// If either is not empty, one of these lists is there instead of a and b, and
	// nobody knows which. The links in them have the names.
	either [][]link
}

// joinAlias is an alias for several relations: (a JOIN b ON ...) AS j, or
// a JOIN b USING (id) AS j.
type joinAlias struct {
	alias string
	refs  []*tableRef
}

// joint is a join that says without ON what belongs together.
type joint struct {
	pos            int
	left, right    []*tableRef
	cross, natural bool
	using          []string
}

// result has the names of the columns of a relation. all tells that there are no
// others.
type result struct {
	names []string
	all   bool
}

type connector struct {
	*compiler
	table func(name string) []string
	known map[int]result // of the statement that starts at a token
	own   map[*arm][]link
}

// Connected rejects names that a subquery takes from a table outside it without
// saying so, and tables that nothing connects with the others. table returns the
// columns of a table or view, or nil if there is none.
func (q *Query) Connected(table func(name string) []string) error {
	g := &connector{q.c, table, map[int]result{}, map[*arm][]link{}}
	for i := range g.toks {
		if err := g.outerName(i); err != nil {
			return err
		}
	}
	for _, a := range g.arms {
		g.own[a] = g.links(a)
	}
	for _, a := range g.arms {
		if err := g.connected(a); err != nil {
			return err
		}
	}
	return nil
}

// ---- which names there are ----

// around returns the arm whose rows a can read, apart from its own, and the token
// of it where a stands. A subquery in FROM cannot read its neighbours unless it is
// LATERAL, and a common table expression not the query that reads it.
func (c *compiler) around(a *arm) (*arm, int) {
	b, at := a.parent, a.stmt
	for b != nil && (c.derived[at-1] && !c.word(at-2, "lateral") || c.placeOf(b, at) == inWith) {
		b, at = b.parent, b.stmt
	}
	return b, at
}

// readable returns the relations of a that token at can read.
func (c *compiler) readable(a *arm, at int) []*tableRef {
	if len(a.written) > 0 && (len(a.conflicts) > 0 && at > a.conflicts[0].lo || c.clauseAt(a, at).kw == "returning") {
		return a.written
	}
	return a.refs
}

// definition returns the common table expression that r reads, or nil.
func (c *compiler) definition(r *tableRef) (def *cte) {
	for _, w := range c.ctes {
		if c.reads(r, w) {
			def = w // the last one is the innermost, which hides the others
		}
	}
	return def
}

func (g *connector) columns(r *tableRef) result {
	var out result
	w := g.definition(r)
	switch {
	case w != nil:
		out = g.returned(g.inside(w))
		if g.punct(w.lo+1, "(") {
			out = out.renamed(g.firstWords(w.lo + 1))
		}
	case g.derived[r.rel.lo]:
		out = g.returned(r.rel.lo + 1)
	case r.table == "": // a function with one column has the alias as its name
		out.names = []string{r.alias}
	default:
		out.names = g.table(r.table)
		out.all = out.names != nil
	}
	return out.renamed(r.columns)
}

// renamed gives new names to the first columns.
func (x result) renamed(names []string) result {
	rest := x.names[min(len(names), len(x.names)):]
	return result{slices.Concat(names, rest), x.all}
}

// returned is about the statement that starts at token stmt.
func (g *connector) returned(stmt int) result {
	if x, ok := g.known[stmt]; ok {
		return x
	}
	g.known[stmt] = result{} // where a recursive one reads itself
	for _, a := range g.arms {
		if a.stmt == stmt { // the first side of a UNION has the names
			g.known[stmt] = g.listed(a)
			break
		}
	}
	return g.known[stmt]
}

// listed returns the names in the select list or RETURNING of a.
func (g *connector) listed(a *arm) (out result) {
	list := a.list
	for _, cl := range g.clauses(a.lo, a.hi) {
		if cl.kw == "returning" {
			list = span{cl.body, cl.hi}
		}
	}
	if list.hi == 0 {
		return out
	}
	lo := list.lo
	for g.word(lo, "distinct") || g.word(lo, "all") {
		lo++
		if g.word(lo, "on") {
			lo = g.match[lo+1] + 1
		}
	}
	out.all = true
	for _, it := range g.splitComma(lo, list.hi) {
		if it.lo >= it.hi { // PostgreSQL: SELECT FROM docs
			continue
		}
		if g.punct(it.hi-1, "*") {
			found := false
			for _, r := range g.readable(a, it.lo) {
				if it.hi-it.lo == 1 || r.alias == g.id(it.hi-3) {
					x := g.columns(r)
					found = true
					out.names, out.all = append(out.names, x.names...), out.all && x.all
				}
			}
			out.all = out.all && found
			continue
		}
		name := g.itemName(it.span)
		out.names, out.all = append(out.names, name), out.all && name != ""
	}
	return out
}

// itemName returns the name of an item of a select list, or "" if it is not in the
// text.
func (c *compiler) itemName(s span) string {
	name, end := c.dotted(s.lo)
	last := s.hi - 1
	switch {
	case end == s.hi:
		return name
	case !c.startsOperand(last) && !c.punct(last-1, "."): // a AS b, a b
		return c.id(last)
	}
	return ""
}

// beforeColumn are more words than startsOperand knows. FROM is that of
// substring(a FROM b), because the names of tables are known.
var beforeColumn = set("all", "ilike", "to", "from", "for", "placing", "zone", "symmetric", "variadic")

// noColumn are words that are no column, unless they are in quotes, and columns
// that every table has.
var noColumn = set("null", "true", "false", "default", "case", "not", "exists", "array", "row", "interval", "select", "with", "values",
	"distinct", "all", "current_date", "current_time", "current_timestamp", "localtime", "localtimestamp", "current_user", "session_user",
	"user", "current_role", "current_catalog", "current_schema", "where", // FILTER (WHERE a)
	"rowid", "_rowid_", "oid", "ctid", "tableoid", "xmin", "xmax", "cmin", "cmax")

// reservedNames are more of them, but SQLite allows these as names.
var reservedNames = set("symmetric", "asymmetric", "both", "leading", "trailing", "only")

// syntax reports whether the word at i belongs to an expression and is no name,
// although a name could be there.
func (c *compiler) syntax(i int) bool {
	if c.punct(i-1, "(") && c.word(i-2, "over") { // OVER (w ROWS ...), OVER (PARTITION BY a)
		return true
	}
	if c.word(i-1, "zone") && !c.word(i-3, "at") { // a::timestamp with time zone AND b
		return true
	}
	switch c.keyword(i) {
	case "update", "share", "no", "key": // SELECT ... FOR UPDATE
		return c.word(i-1, "for")
	case "partition", "order": // WINDOW w AS (PARTITION BY a)
		return c.word(i+1, "by")
	case "unbounded": // ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW
		return c.word(i+1, "preceding") || c.word(i+1, "following")
	case "current":
		return c.word(i+1, "row")
	}
	// In PostgreSQL only such words follow IS: a IS NOT UNKNOWN.
	return !c.bare && (reservedNames[c.keyword(i)] || c.word(i-1, "is") || c.word(i-1, "not") && c.word(i-2, "is"))
}

// bareColumn reports whether token i is, or could be, a column without its table.
func (c *compiler) bareColumn(i int) bool {
	switch {
	case i == 0 || c.id(i) == "" || c.read[i] || noColumn[c.keyword(i)] || c.syntax(i),
		c.punct(i-1, "::"),
		c.punct(i+1, "."), c.punct(i+1, "("), c.punct(i+1, "=>"), c.punct(i+1, ":="),
		c.word(i+1, "from") && c.punct(i-1, "("),                    // extract(year FROM d)
		!c.bare && i+1 < len(c.toks) && c.toks[i+1].kind == tString: // date '2026-01-01'
		return false
	case c.punct(i-1, ")"): // DISTINCT ON (a) b
		return c.word(c.match[i-1]-1, "on")
	}
	return c.startsOperand(i) || beforeColumn[c.keyword(i-1)] || c.punct(i-1, "[")
}

// outerName fails if token i is a column of a table outside the subquery, but does
// not say so. In a subquery without FROM it can be nothing else.
func (g *connector) outerName(i int) error {
	if !g.bareColumn(i) {
		return nil
	}
	name := g.id(i)
	own := g.armOf(i)
	a, at := own, i
	for a != nil && len(g.readable(a, at)) == 0 {
		a, at = g.around(a)
	}
	if a == nil || g.outputName(own, i) {
		return nil
	}
	all := true
	for _, r := range g.readable(a, at) {
		x := g.columns(r)
		if slices.Contains(x.names, name) {
			return nil
		}
		all = all && x.all && r.alias != name // else it can be the whole row: count(s)
	}
	for a, at = g.around(a); a != nil; a, at = g.around(a) {
		for _, r := range g.readable(a, at) {
			if x := g.columns(r); slices.Contains(x.names, name) || all && !x.all {
				return g.fail(i, "%s can be a column of %s, which is outside this subquery; write %s.%[1]s if you mean that, or else the name of the right table before it", g.toks[i].text, r.alias, r.alias)
			}
		}
	}
	return nil
}

// outputName reports whether token i can be a name of the select list of a: in a key
// of ORDER BY and GROUP BY, and in SQLite nearly everywhere.
func (g *connector) outputName(a *arm, i int) bool {
	cl := g.clauseAt(a, i)
	here := g.bare && cl.kw != "select"
	if cl.kw == "order" || cl.kw == "group" {
		for _, it := range g.splitComma(cl.body, cl.hi) {
			here = here || it.lo == i && (it.hi == i+1 || g.word(i+1, "asc") || g.word(i+1, "desc") || g.word(i+1, "nulls"))
		}
	}
	return here && (slices.Contains(g.listed(a).names, g.id(i)) || slices.Contains(g.returned(a.stmt).names, g.id(i)))
}

// having returns the relation that has a column, or nil if that is not clear.
func (g *connector) having(rs []*tableRef, column string) (found *tableRef) {
	unknown := 0
	for _, r := range rs {
		x := g.columns(r)
		if slices.Contains(x.names, column) {
			return r
		}
		if !x.all {
			found = r
			unknown++
		}
	}
	if unknown > 1 {
		return nil
	}
	return found
}

// relationAt returns the relation whose column token i starts, or nil.
func (g *connector) relationAt(i int) *tableRef {
	name, whole := g.id(i), g.punct(i+1, ".")
	if name == "" || !whole && !g.bareColumn(i) {
		return nil
	}
	for a, at := g.armOf(i), i; a != nil; a, at = g.around(a) {
		rs := g.readable(a, at)
		if !whole {
			if r := g.having(rs, name); r != nil {
				return r
			}
		}
		for _, r := range rs { // d.id, the end of public.docs.id, and count(d) in PostgreSQL
			if r.alias == name {
				return r
			}
		}
		for _, j := range a.joined {
			if whole && j.alias == name {
				return g.having(j.refs, g.id(i+2))
			}
		}
	}
	return nil
}

// ---- links ----

// mentioned returns the relations whose columns stand in s.
func (g *connector) mentioned(s span) (out []*tableRef) {
	for i := s.lo; i < s.hi; i++ {
		if r := g.relationAt(i); r != nil {
			out = append(out, r)
		}
	}
	return out
}

// answer returns the relations that the values of a subquery come from.
func (g *connector) answer(stmt int) (out []*tableRef) {
	for _, a := range g.arms {
		if a.stmt == stmt {
			rs := g.mentioned(a.list)
			if len(rs) == 0 { // SELECT *, SELECT count(*)
				rs = a.refs
			}
			out = append(out, rs...)
		}
		if a.parent != nil && a.parent.stmt == stmt && g.placeOf(a.parent, a.stmt) == inSide { // ((SELECT ...) UNION ...)
			out = append(out, g.answer(a.stmt)...)
		}
	}
	return out
}

// chain links all relations of the list with each other.
func chain(name int, rs ...*tableRef) (out []link) {
	for _, r := range rs {
		out = append(out, link{a: rs[0], b: r, name: name})
	}
	return out
}

// links returns what the conditions and joins of a link.
func (g *connector) links(a *arm) (out []link) {
	for _, s := range a.conds {
		out = append(out, g.condLinks(s, g.owner[s.lo-1])...)
	}
	for _, j := range a.joints {
		name := g.owner[j.pos]
		if j.cross {
			out = append(out, link{a: j.left[len(j.left)-1], b: j.right[0], name: name})
		}
		shared := j.using
		if j.natural { // without a common column it is a CROSS JOIN
			for _, r := range j.left {
				for _, n := range g.columns(r).names {
					if slices.ContainsFunc(j.right, func(r *tableRef) bool { return slices.Contains(g.columns(r).names, n) }) {
						shared = append(shared, n)
					}
				}
			}
		}
		for _, n := range shared {
			if l, r := g.having(j.left, n), g.having(j.right, n); l != nil && r != nil {
				out = append(out, link{a: l, b: r, name: name})
			}
		}
	}
	for _, r := range a.refs {
		rs := []*tableRef{r}
		if w := g.definition(r); w != nil { // in a subquery, it can read what is outside
			for _, o := range g.mentioned(span{g.inside(w), w.hi}) {
				if o.pos < w.lo || o.pos >= w.hi {
					rs = append(rs, o)
				}
			}
		} else if g.derived[r.rel.lo] {
			rs = append(rs, g.answer(r.rel.lo+1)...)
		} else {
			rs = append(rs, g.mentioned(r.rel)...)
		}
		out = append(out, chain(g.owner[r.pos], rs...)...)
	}
	return out
}

// condLinks is about a condition that belongs to name.
func (g *connector) condLinks(s span, name int) (out []link) {
	items, op := g.splitBool(s.lo, s.hi)
	if op == "or" {
		return g.orLinks(items, name)
	}
	for _, it := range items {
		in := name
		if g.itemMark(it) != 0 {
			in = g.owner[it.lo]
		}
		out = append(out, g.partLinks(it.span, in)...)
	}
	return out
}

// orLinks is about an OR. If all its conditions have markers, it is false when none
// is selected, and each can be the only one, so each has to link by itself.
func (g *connector) orLinks(items []boolItem, name int) (out []link) {
	var marked [][]link
	for _, it := range items {
		ls := g.partLinks(it.span, name)
		if g.itemMark(it) == 0 {
			out = append(out, ls...)
		} else {
			marked = append(marked, ls)
		}
	}
	if len(marked) < len(items) {
		return out // these can be the only ones
	}
	return []link{{either: marked}}
}

// partLinks is about one condition between ANDs and ORs.
func (g *connector) partLinks(s span, name int) []link {
	switch {
	case s.lo >= s.hi: // no SQL, but the text got here
		return nil
	case g.keyword(s.lo) == "not":
		return g.condLinks(span{s.lo + 1, s.hi}, name)
	case g.match[s.lo] == s.hi-1 && !g.isStatement(s.lo):
		return g.condLinks(span{s.lo + 1, s.hi - 1}, name)
	}
	var rs []*tableRef
	for i := s.lo; i < s.hi; i++ {
		if g.isStatement(i) {
			if !g.word(i-1, "exists") {
				rs = append(rs, g.answer(i+1)...)
			}
			i = g.match[i]
		} else if r := g.relationAt(i); r != nil {
			rs = append(rs, r)
		}
	}
	return chain(name, rs...)
}

// used returns the relations in ls.
func used(ls []link) (out []*tableRef) {
	for _, l := range ls {
		if len(l.either) == 0 {
			out = append(out, l.a, l.b)
		}
		for _, x := range l.either {
			out = append(out, used(x)...)
		}
	}
	return out
}

// groups returns a function that tells the group of a relation, after the links
// whose name is selected. node can make several relations the same.
func groups(ls []link, selected func(name int) bool, node func(*tableRef) *tableRef) func(*tableRef) *tableRef {
	up := map[*tableRef]*tableRef{}
	root := func(r *tableRef) *tableRef {
		r = node(r)
		for up[r] != nil {
			r = up[r]
		}
		return r
	}
	join := func(a, b *tableRef) bool {
		a, b = root(a), root(b)
		if a != b {
			up[a] = b
		}
		return a != b
	}
	for _, l := range ls {
		if len(l.either) == 0 && selected(l.name) {
			join(l.a, l.b)
		}
	}
	// Two relations hang together if they do with each list. What one link connects
	// can help another one.
	for again := true; again; {
		again = false
		for _, l := range ls {
			if len(l.either) == 0 {
				continue
			}
			var roots []func(*tableRef) *tableRef
			for _, x := range l.either {
				roots = append(roots, groups(x, selected, root))
			}
			var pairs [][2]*tableRef // roots read the groups, so change these later
			rs := used(l.either[0])
			for i, a := range rs {
				for _, b := range rs[:i] {
					if !slices.ContainsFunc(roots, func(root func(*tableRef) *tableRef) bool { return root(a) != root(b) }) {
						pairs = append(pairs, [2]*tableRef{a, b})
					}
				}
			}
			for _, p := range pairs {
				again = join(p[0], p[1]) || again
			}
		}
	}
	return root
}

// ---- the rule ----

// exists reports whether a is a side of a subquery after EXISTS, with rows around it.
func (g *connector) exists(a *arm) bool {
	for s := a; !g.word(s.stmt-2, "exists"); s = s.parent { // EXISTS ((SELECT ...) UNION ...)
		if s.parent == nil || g.placeOf(s.parent, s.stmt) != inSide {
			return false
		}
	}
	for b, at := g.around(a); b != nil; b, at = g.around(b) {
		if len(g.readable(b, at)) > 0 {
			return true
		}
	}
	return false
}

// decides reports whether b is a, or a subquery whose conditions decide about the
// rows of a. One in the select list does not.
func (g *connector) decides(b, a *arm) bool {
	for ; b != a; b = b.parent {
		if b.parent == nil {
			return false
		}
		if p := g.placeOf(b.parent, b.stmt); p != inRows && p != inHaving && p != inSide {
			return false
		}
	}
	return true
}

func (g *connector) connected(a *arm) error {
	exists := g.exists(a)
	var ls []link
	for _, b := range g.arms {
		if g.decides(b, a) {
			ls = append(ls, g.own[b]...)
		}
	}
	// For a subquery, the rows outside are given, so they count as one relation.
	outside := &tableRef{}
	node := func(r *tableRef) *tableRef {
		if r.pos < a.lo || r.pos >= a.hi {
			return outside
		}
		return r
	}
	// It is enough to look at the smallest selection with each relation: a larger one
	// is made of these, and all have the first relation, which has no marker.
	for _, last := range a.refs {
		on := g.ancestors(g.owner[last.pos])
		selected := func(name int) bool { return name == 0 || on[name] }
		root := groups(ls, selected, node)
		first, alone := a.refs[0], exists
		if exists {
			first = outside
		}
		var loose *tableRef
		for _, r := range a.refs {
			if !selected(g.owner[r.pos]) {
				continue
			}
			if root(r) == root(first) {
				alone = false
			} else if loose == nil {
				loose = r
			}
		}
		switch {
		case loose == nil:
		case alone:
			return g.fail(a.lo, "nothing connects this subquery after EXISTS with the row outside, so it is the same for every row; compare a column with one of a table outside, in a condition that is always there, or write :value IN (SELECT ...) if that is what you mean")
		default:
			return g.fail(loose.pos, "nothing connects %s with the other tables, so every row is combined with every other; compare a column with one of theirs, in a condition that is always there, or write CROSS JOIN if that is what you mean", loose.alias)
		}
	}
	return nil
}

// firstWords returns the first word of every item of the parentheses at token i.
func (c *compiler) firstWords(i int) (out []string) {
	for _, it := range c.splitComma(i+1, c.match[i]) {
		out = append(out, c.id(it.lo))
	}
	return out
}

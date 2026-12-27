package query

import (
	"slices"
	"strings"
)

// The rules of SPEC.md that need the whole query. The others are enforced
// while the template is built.

// checkNames rejects a name on both an OR condition and something else.
func (c *compiler) checkNames() error {
	for _, f := range c.frags[1:] {
		if f.or && f.other {
			return c.fail(f.tok, "%s marks an OR condition and something else: forgetting it could show more rows; use two names", f.name)
		}
	}
	return nil
}

// checkCTEs keeps a common table expression with markers out of conditions.
// There it could stand under NOT or OR, where a missing part widens the result.
// One with OR conditions that are marked cannot be in an outer join either.
func (c *compiler) checkCTEs() error {
	for _, w := range c.ctes {
		for i := w.lo; i < w.hi; i++ {
			w.or = w.or || c.frags[c.owner[i]].or
		}
	}
	find := func(name string) (marked, or bool) {
		for _, w := range c.ctes {
			if strings.EqualFold(w.name, name) { // SQLite ignores the case of "V" too
				marked, or = marked || w.marked, or || w.or
			}
		}
		return marked, or
	}
	for changed := true; changed; { // what reads a marked one counts as marked
		changed = false
		for _, a := range c.arms {
			for _, r := range a.refs {
				marked, or := find(r.table)
				for _, w := range c.ctes {
					if w.lo <= r.pos && r.pos < w.hi && (marked && !w.marked || or && !w.or) {
						w.marked, w.or, changed = true, or, true
					}
				}
			}
		}
	}
	if err := c.overlooked(func(name string) bool { marked, _ := find(name); return marked }); err != nil {
		return err
	}
	for _, a := range c.arms {
		for _, r := range a.refs {
			marked, or := find(r.table)
			if !marked {
				continue
			}
			if or {
				c.ors = append(c.ors, r.pos)
			}
			if or && c.inOuter(r.pos) {
				return c.fail(r.pos, "%s contains markers on OR conditions and cannot be used in an outer join", r.table)
			}
			for in := a; in != nil; in = in.parent {
				if in.except {
					return c.fail(r.pos, "%s contains markers and cannot be used after EXCEPT", r.table)
				}
				if in.condition {
					return c.fail(r.pos, "%s contains markers and cannot be used inside a condition; join it instead", r.table)
				}
				if !or && in.parent != nil && c.noRelation(in.parent, in.stmt) { // Aggregates rejects the others
					return c.fail(r.pos, "%s contains markers and cannot be used in LIMIT or in an argument of a function in FROM; join it instead", r.table)
				}
			}
		}
	}
	return nil
}

// noRelation reports whether the subquery at token at of a is in a place where
// statement and tables reject markers: LIMIT, or FROM without being a relation.
func (c *compiler) noRelation(a *arm, at int) bool {
	switch c.clauseAt(a, at).kw {
	case "limit", "offset", "fetch", "from", "using":
		return c.placeOf(a, at) == inOther
	}
	return false
}

// Aggregates checks the rest of G3, for which the database has to name its
// aggregate and window functions: a marker on an OR condition must not reach a
// value that decides which rows appear. In JOIN (SELECT count(*) AS n FROM u
// WHERE (...)) x ON x.n = 0, forgetting a condition would show more rows. has
// reports whether a table has a column.
func (q *Query) Aggregates(names map[string]bool, has func(table, column string) bool) error {
	c := q.c
	for _, tok := range c.ors {
		for a, at := c.armOf(tok), tok; a != nil; a, at = a.parent, a.stmt {
			p := c.placeOf(a, at)
			if p == inWith { // the uses of a CTE are in c.ors too
				break
			}
			shown := c.shown(a)
			if p == inOther || p == inValue && !shown {
				return c.fail(at, "a subquery with markers on OR conditions gives a value here, which can decide which rows appear; without a marker more rows could; use such a subquery in EXISTS, IN or FROM, or in the select list of the query itself")
			}
			if p == inValue {
				if a.group.hi != 0 { // GROUP BY 1, GROUP BY k: there are many ways to group by the value
					return c.fail(a.group.lo, "GROUP BY cannot be next to a subquery with markers on OR conditions in the select list: it could group by that value, and without a marker more rows could appear; group in a subquery in FROM")
				}
				if err := c.reused(a, at, true, has); err != nil {
					return err
				}
				continue
			}
			// Of the values that are shown, HAVING changes only those of window functions.
			windows := p == inHaving && shown
			for _, cl := range c.clauses(a.lo, a.hi) {
				if setOps[cl.kw] && cl.lo > a.lo {
					break // the rest belongs to the next arm
				}
				if cl.kw != "having" && cl.kw != "select" && (shown || cl.kw != "order" && cl.kw != "window") {
					continue
				}
				for i := cl.body; i < cl.hi; i++ {
					if names[functionName(c.id(i))] && c.calls(i, has) && c.belongs(i, a) && (!windows || c.windowed(i)) {
						if shown && cl.kw == "select" { // fine, unless something else reads the value
							if err := c.reused(a, i, false, has); err != nil {
								return err
							}
							continue
						}
						return c.fail(i, "%s(...) is computed from rows that markers on OR conditions decide on, and can decide which rows appear; without a marker more rows could; move it to the select list of the query itself, or remove the markers", c.toks[i].id)
					}
				}
			}
		}
	}
	return nil
}

// functionName returns id as schema.Catalog.Aggregates has it. PostgreSQL cuts
// names after 63 bytes, but not inside a character. SQLite has none that long.
func functionName(id string) string {
	return strings.ToLower(strings.ToValidUTF8(id[:min(len(id), 63)], ""))
}

const reusedMsg = "this reads a value of the result that is computed from rows that markers on OR conditions decide on, and can decide which rows appear; without a marker more rows could; if this is a column, write its table before it"

const conflictMsg = "a value that is computed from rows that markers on OR conditions decide on can decide here which row the statement conflicts with; without a marker it could change or return another row; write the columns after INTO, and ON CONFLICT (...) with other columns"

// reused fails if something makes the value at token at decide about rows,
// although the value belongs to the result of the query itself. at is in
// a select list or a VALUES list of a. single tells that a subquery gives the
// value; else an aggregate function does, which only HAVING can read again.
func (c *compiler) reused(a *arm, at int, single bool, has func(table, column string) bool) error {
	cl := c.clauseAt(a, at)
	for i := range c.top(cl.body, at) {
		if c.keyword(i) == "values" && c.punct(i+1, "(") { // else a column
			rows := c.splitComma(i+1, at)
			return c.excluded(a, len(c.splitComma(rows[len(rows)-1].lo+1, at))-1)
		}
	}
	if cl.kw == "set" && a.skips != 0 { // UPDATE OR IGNORE t SET n = (...)
		return c.fail(a.skips, conflictMsg)
	}
	if cl.kw != "select" {
		return nil
	}
	before := c.splitComma(cl.body, at)
	k := len(before) - 1
	end := c.splitComma(cl.body, cl.hi)[k].hi - 1
	// Without an alias this is the end of the value, which does no harm.
	alias := c.id(end)
	if t := c.toks[end]; t.kind == tString { // SQLite reads a name in AS 'k'
		alias = strings.ToLower(strings.ReplaceAll(t.text[1:len(t.text)-1], "''", "'"))
	}
	if slices.ContainsFunc(before[:k], func(it boolItem) bool { return c.toks[it.hi-1].text == "*" }) {
		k = -1 // cannot tell
	}
	var named []span // where the name of the value can stand for it
	if c.bare && single {
		named = append(append(named, a.conds...), a.arguments...)
	} else if c.bare {
		named = append(named, a.having)
	}
	for _, s := range named {
		for i := s.lo; i < s.hi; i++ {
			if alias == "" || c.id(i) != alias || c.read[i] || !c.startsOperand(i) && !c.word(i-1, "all") || c.punct(i+1, ".") || c.punct(i+1, "(") {
				continue
			}
			if table, _ := c.column(i, i+1, has); table == "" { // else a column, which comes first
				return c.fail(i, reusedMsg)
			}
		}
	}
	return c.excluded(a, k)
}

// excluded fails if column k of the rows that a gives to an INSERT decides with
// which row they conflict, or if the WHERE of a DO UPDATE reads it. k is negative
// if it is not known.
func (c *compiler) excluded(a *arm, k int) error {
	for a.parent != nil && c.placeOf(a.parent, a.stmt) == inSide { // INSERT INTO t (SELECT ...)
		a = a.parent
	}
	reads := func(column string) bool {
		n := slices.Index(a.columns, column)
		return k < 0 || n < 0 || n == k
	}
	for _, b := range c.arms {
		if b.stmt != a.stmt {
			continue
		}
		for _, w := range b.updates {
			for i := w.lo; i < w.hi; i++ {
				if c.id(i) != "excluded" {
					continue
				}
				if reads(c.id(i + 2)) {
					return c.fail(i, reusedMsg)
				}
			}
		}
		if b.skips != 0 { // any key can be the one
			return c.fail(b.skips, conflictMsg)
		}
		for _, s := range b.conflicts {
			if b.target == "" { // the ON of a join
				continue
			}
			if !c.word(s.lo, "conflict") { // the WHERE of the target, which has other words too
				for i := s.lo; i < s.hi; i++ {
					if slices.Index(a.columns, c.id(i)) == k {
						return c.fail(i, conflictMsg)
					}
				}
				continue
			}
			if !c.punct(s.lo+1, "(") { // the same, or ON CONSTRAINT
				return c.fail(s.lo, conflictMsg)
			}
			for i := s.lo + 2; i < c.match[s.lo+1]; i++ {
				if c.id(i) == "" || c.punct(i+1, "(") || c.word(i, "collate") || c.word(i-1, "collate") {
					continue
				}
				if reads(c.id(i)) {
					return c.fail(i, conflictMsg)
				}
			}
		}
	}
	return nil
}

// calls reports whether the name at i is that of a function, or could be:
// PostgreSQL reads x.count as count(x) if x has no such column.
func (c *compiler) calls(i int, has func(table, column string) bool) bool {
	if c.punct(i+1, "(") { // in SQLite, max(a, b) is the larger one of two values
		return !c.bare || !largest[c.id(i)] || len(c.splitComma(i+2, c.match[i+1])) == 1
	}
	if c.bare || !c.punct(i-1, ".") || c.punct(i+1, ".") { // SQLite has no such notation
		return false
	}
	for a := c.armOf(i); a != nil; a = a.parent {
		for _, r := range a.refs {
			if r.alias == c.id(i-2) { // it hides those further out
				return r.renamed || c.readsCTE(r) || !has(r.table, c.id(i))
			}
		}
	}
	return true
}

var largest = set("max", "min")

// role says what the rows of a subquery, or the rows that a condition keeps,
// are for the SELECT around it.
type role int

const (
	inRows   role = iota // they become rows, or a condition looks for one
	inHaving             // the same, after the aggregates
	inValue              // they become a value in every row
	inWith               // they have a name
	inSide               // they are one side of a UNION
	inOther              // they decide something else, such as the LIMIT
)

// placeOf returns the role of what starts at token at in a: a relation, a
// condition, or the statement in a subquery.
func (c *compiler) placeOf(a *arm, at int) role {
	cl := c.clauseAt(a, at)
	switch cl.kw {
	case "where":
		return inRows
	case "having":
		return inHaving
	case "from", "using":
		if !c.isStatement(at-1) || c.derived[at-1] || slices.ContainsFunc(a.conds, func(s span) bool { return s.lo <= at && at < s.hi }) {
			return inRows
		}
	case "select", "order", "window", "returning", "set":
		return inValue
	case "with", "", "union", "intersect", "insert": // (SELECT ...) UNION (SELECT ...), INSERT INTO t (SELECT ...); G3 rejects markers after EXCEPT
		if c.word(at-2, "as") || c.word(at-2, "materialized") { // else WITH ... VALUES or WITH ... (SELECT ...)
			return inWith
		}
		for i := range c.top(cl.body, at) {
			if c.keyword(i) == "values" {
				return inValue
			}
		}
		return inSide
	}
	return inOther
}

// clauseAt returns the clause of a that token at is in.
func (c *compiler) clauseAt(a *arm, at int) (cl clause) {
	for _, x := range c.clauses(a.lo, a.hi) {
		if x.lo <= at {
			cl = x
		}
	}
	return cl
}

// shown reports whether the values of a go into the result and nowhere else:
// they cannot decide which rows appear.
func (c *compiler) shown(a *arm) bool {
	for _, b := range c.arms {
		if b.stmt == a.stmt && (c.word(b.lo, "intersect") || c.word(b.lo, "except")) {
			return false
		}
	}
	if a.parent == nil {
		return true
	}
	p := c.placeOf(a.parent, a.stmt)
	return (p == inValue || p == inSide) && c.shown(a.parent)
}

// overlooked fails when a name follows FROM, JOIN, UPDATE or INTO but was not
// read as a table. The checks of the names in listed would not see that use. It
// is a second line of defense: SQL that ends up here is read wrongly elsewhere.
func (c *compiler) overlooked(listed func(name string) bool) error {
	for i := range c.toks {
		switch {
		case c.word(i, "from"), c.word(i, "join"), c.word(i, "update"), c.word(i, "into"):
		default:
			continue
		}
		for i++; c.word(i, "only") || c.word(i, "lateral") || c.punct(i, "("); {
			i++
		}
		if c.read[i] {
			continue
		}
		name, end := c.dotted(i)
		column := end > i+1 && slices.ContainsFunc(c.arms, func(a *arm) bool { // IS DISTINCT FROM d.docs
			if a.target != "" && (c.id(i) == a.as || c.word(i, "excluded")) { // DO UPDATE reads these
				return true
			}
			return slices.ContainsFunc(a.refs, func(r *tableRef) bool { return r.alias == c.id(i) })
		})
		if listed(name) && !column {
			return c.fail(i, "cannot tell how the table %s is used here; if this is a column, write its table before it", name)
		}
	}
	return nil
}

// required checks that every use of a listed table is filtered by the listed
// column, or tied to a parent that is, by a condition that no @opt can remove.
func (c *compiler) required(l listed) error {
	req := l.require
	if err := c.overlooked(l.has); err != nil {
		return err
	}
	ok := map[*tableRef]bool{}
	type edge struct{ from, to *tableRef } // from filtered => to filtered
	var edges []edge
	find := func(a *arm, alias string) *tableRef {
		for ; a != nil; a = a.parent {
			for _, r := range a.refs {
				if r.alias == alias {
					return r
				}
			}
		}
		return nil
	}
	compare := func(r *tableRef, s span) {
		if c.value(s.lo, s.hi) {
			ok[r], c.tenant[c.toks[s.lo].id] = true, true
		}
	}
	for _, a := range c.arms {
		for _, r := range a.refs {
			if l.guarded[strings.ToLower(r.table)] { // identity knows if something else has the name
				ok[r] = true
			}
		}
	}
	for _, a := range c.arms {
		column := func(lo, hi int) (*tableRef, string) { // alias.column
			switch {
			case hi-lo == 3 && c.toks[lo+1].punct("."):
				return find(a, c.id(lo)), c.id(lo + 2)
			case hi-lo == 1 && len(a.refs) == 1 && a.parent == nil:
				return a.refs[0], c.id(lo)
			}
			return nil, ""
		}
		col := func(lo, hi int) *tableRef { // the same, of a listed table
			r, name := column(lo, hi)
			if r == nil || name == "" || req[strings.ToLower(r.table)] != name {
				return nil
			}
			return r
		}
		// scan reads one condition. An ON filters only the relation it joins.
		scan := func(s span, only *tableRef) {
			// A condition filters only the relations of its own SELECT. In
			// NOT EXISTS (... d.org_id = :org) it says nothing about an outer d.
			filters := func(r *tableRef) bool {
				return slices.Contains(a.refs, r) && (only == nil || only == r)
			}
			items, op := c.splitBool(s.lo, s.hi)
			if op == "or" || op == "mixed" {
				return
			}
			for _, it := range items {
				if c.itemMark(it) != 0 {
					continue
				}
				left, right := c.sides(it)
				l, r := col(left.lo, left.hi), col(right.lo, right.hi)
				if filters(l) {
					compare(l, right)
					edges = append(edges, edge{r, l})
				}
				if filters(r) {
					compare(r, left)
					edges = append(edges, edge{l, r})
				}
			}
		}
		// tie reads one condition for the links of children. An equal key of a
		// parent, or of another child of it, is enough.
		tie := func(s span, only *tableRef) {
			items, op := c.splitBool(s.lo, s.hi)
			if op == "or" || op == "mixed" {
				return
			}
			for _, it := range items {
				if c.itemMark(it) != 0 {
					continue
				}
				add := func(lo, hi int, from func(key string) *tableRef) {
					r, name := column(lo, hi)
					key, child := c.identity(l, r, name)
					if !child || !slices.Contains(a.refs, r) || only != nil && only != r {
						return
					}
					edges = append(edges, edge{from(key), r})
				}
				same := func(s span) func(string) *tableRef {
					return func(key string) *tableRef {
						r, name := column(s.lo, s.hi)
						if got, _ := c.identity(l, r, name); got != key {
							return nil
						}
						return r
					}
				}
				left, right := c.sides(it)
				add(left.lo, left.hi, same(right))
				add(right.lo, right.hi, same(left))
				for i := range c.top(it.lo, it.hi) {
					if c.word(i, "in") {
						add(it.lo, i, func(key string) *tableRef { return c.subquery(l, i+1, it.hi, key) })
					}
				}
			}
		}
		scan(a.where, nil)
		tie(a.where, nil)
		for _, r := range a.refs {
			if r.outer {
				continue
			}
			scan(r.on, r)
			if r.inner && c.owner[r.pos] == 0 {
				tie(r.on, nil) // it is always there, so it filters everything before it too
			} else {
				tie(r.on, r)
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, e := range edges {
			if ok[e.from] && !ok[e.to] {
				ok[e.to], changed = true, true
			}
		}
	}
	for _, a := range c.arms {
		for _, r := range a.refs {
			if req[strings.ToLower(r.table)] != "" && r.renamed {
				return c.fail(r.pos, "%s is listed under require, so its columns cannot be renamed", r.table)
			}
			if col := req[strings.ToLower(r.table)]; col != "" && !ok[r] {
				return c.fail(r.pos, "%s needs the condition %s.%s = :param without @opt (it is listed under require)", r.table, r.alias, col)
			}
			if link := l.through[strings.ToLower(r.table)]; link.Column != "" {
				if r.renamed {
					return c.fail(r.pos, "%s is listed under through, so its columns cannot be renamed", r.table)
				}
				if !ok[r] {
					return c.fail(r.pos, "%s must be tied to its parent %s without @opt: join it ON %s.%s = %s.%s, or write %s.%s IN (SELECT p.%s FROM %s p WHERE ...) (it is listed under through)", r.table, link.Parent, link.Parent, link.Ref, r.alias, link.Column, r.alias, link.Column, link.Ref, link.Parent)
				}
			}
		}
	}
	return nil
}

// sides returns what is left and right of the last "=", if there is one.
func (c *compiler) sides(it boolItem) (left, right span) {
	for i := it.lo; i < it.hi; i++ {
		if c.toks[i].text == "=" {
			left, right = span{it.lo, i}, span{i + 1, it.hi}
		}
	}
	return left, right
}

// value reports whether [lo,hi) is one :param.
func (c *compiler) value(lo, hi int) bool { return hi-lo == 1 && c.toks[lo].kind == tParam }

// upserts checks that ON CONFLICT DO UPDATE on a listed table cannot change a
// row of another tenant, which the conflicting key may well belong to.
func (c *compiler) upserts(l listed) error {
	for _, a := range c.arms {
		col, setting := l.column(a.target)
		if col == "" {
			continue
		}
		if a.replace {
			return c.fail(a.lo, "OR REPLACE on %s can delete rows of others (it is listed under %s); use ON CONFLICT DO UPDATE", a.target, setting)
		}
		for i := range c.top(a.lo, a.hi) {
			if c.word(i, "do") && c.word(i+1, "select") { // PostgreSQL 19
				return c.fail(i, "ON CONFLICT DO SELECT on %s can return a row of others (it is listed under %s); use DO NOTHING and a query of its own", a.target, setting)
			}
		}
		column := func(lo, hi int, table string) bool {
			return hi-lo == 3 && c.id(lo) == table && c.punct(lo+1, ".") && c.id(lo+2) == col
		}
		value := func(lo, hi int) bool {
			if setting == "require" && c.value(lo, hi) {
				c.tenant[c.toks[lo].id] = true
				return true
			}
			return column(lo, hi, "excluded")
		}
		for _, w := range a.updates {
			fine := false
			items, op := c.splitBool(w.lo, w.hi)
			for _, it := range items {
				if c.itemMark(it) != 0 || op == "or" || op == "mixed" {
					continue
				}
				l, r := c.sides(it)
				fine = fine || column(l.lo, l.hi, a.as) && value(r.lo, r.hi) || column(r.lo, r.hi, a.as) && value(l.lo, l.hi)
			}
			if !fine {
				if setting == "through" {
					return c.fail(a.lo, "ON CONFLICT DO UPDATE on %s needs WHERE %s.%s = excluded.%s, without @opt (it is listed under through)", a.target, a.as, col, col)
				}
				return c.fail(a.lo, "ON CONFLICT DO UPDATE on %s needs WHERE %s.%s = excluded.%s or a :param, without @opt (it is listed under require)", a.target, a.as, col, col)
			}
		}
	}
	return nil
}

// guardWrites rejects UPDATE and DELETE that can touch every row.
func (c *compiler) guardWrites() error {
	for _, a := range c.arms {
		if a.kind != "update" && a.kind != "delete" {
			continue
		}
		fine := false
		if _, op := c.splitBool(a.where.lo, a.where.hi); op != "or" && op != "mixed" {
			for i := a.where.lo; i < a.where.hi; i++ {
				fine = fine || c.toks[i].kind == tParam && c.owner[i] == 0
			}
		}
		if !fine {
			return c.fail(a.lo, "UPDATE and DELETE need at least one WHERE condition with a :param and without @opt")
		}
	}
	return nil
}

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
			}
		}
	}
	return nil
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
// column, by a condition that no @opt can remove.
func (c *compiler) required(req map[string]string) error {
	if err := c.overlooked(func(name string) bool { return req[strings.ToLower(name)] != "" }); err != nil {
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
	for _, a := range c.arms {
		col := func(lo, hi int) *tableRef { // alias.column of a listed table
			var r *tableRef
			var name string
			switch {
			case hi-lo == 3 && c.toks[lo+1].punct("."):
				r, name = find(a, c.id(lo)), c.id(lo+2)
			case hi-lo == 1 && len(a.refs) == 1 && a.parent == nil:
				r, name = a.refs[0], c.id(lo)
			}
			if r == nil || req[strings.ToLower(r.table)] != name {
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
					ok[l] = ok[l] || c.value(right.lo, right.hi)
					edges = append(edges, edge{r, l})
				}
				if filters(r) {
					ok[r] = ok[r] || c.value(left.lo, left.hi)
					edges = append(edges, edge{l, r})
				}
			}
		}
		scan(a.where, nil)
		for _, r := range a.refs {
			if !r.outer {
				scan(r.on, r)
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
func (c *compiler) upserts(req map[string]string) error {
	for _, a := range c.arms {
		col := req[strings.ToLower(a.target)]
		if col == "" {
			continue
		}
		if a.replace {
			return c.fail(a.lo, "OR REPLACE on %s can delete rows of others (it is listed under require); use ON CONFLICT DO UPDATE", a.target)
		}
		column := func(lo, hi int, table string) bool {
			return hi-lo == 3 && c.id(lo) == table && c.punct(lo+1, ".") && c.id(lo+2) == col
		}
		value := func(lo, hi int) bool { return c.value(lo, hi) || column(lo, hi, "excluded") }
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

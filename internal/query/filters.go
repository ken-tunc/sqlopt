package query

import "slices"

// A query whose filters are all optional shows everything if Go code forgets
// them. The code here finds out which names to choose from. A filter is
//   - a condition that uses a value, but not one that only compares with the
//     tenant;
//   - a condition with a marker on an AND, with or without a value.
//
// Both count only where they decide which rows appear: not in the ON of a LEFT
// JOIN, for example. An OR with markers is a permission and does not count.

// choices says when rows are filtered: at least one name of each list must be
// selected. Without lists they always are, and an empty list means never.
type choices [][]int

func never() choices { return choices{{}} }

// maxChoices limits the lists that joined UNIONs multiply to.
const maxChoices = 256

// both returns when two sets of rows are filtered, each on its own.
func (x choices) both(y choices) choices {
	out := slices.Clone(x)
	for _, l := range y {
		if !slices.ContainsFunc(out, func(k []int) bool { return slices.Equal(k, l) }) {
			out = append(out, l)
		}
	}
	return out
}

// either returns when at least one of two filters is there.
func (c *compiler) either(x, y choices) choices {
	if len(x)*len(y) > maxChoices {
		c.crowded = true
		return never()
	}
	var out choices
	for _, k := range x {
		for _, l := range y {
			all := slices.Concat(k, l)
			slices.Sort(all)
			all = slices.Compact(all)
			// A name that needs another one of the list adds nothing.
			var list []int
			for _, id := range all {
				up := c.ancestors(c.frags[id].parent)
				if !slices.ContainsFunc(all, func(other int) bool { return up[other] }) {
					list = append(list, id)
				}
			}
			out = out.both(choices{list})
		}
	}
	return out
}

// findFilters sets c.filters. It needs the values that required has found.
func (c *compiler) findFilters() error {
	c.known = map[*cte]choices{}
	for _, a := range c.arms {
		// What a WITH writes counts, whether its rows are read or not.
		if a.parent != nil && a.kind == "" && a.target == "" {
			continue
		}
		for _, l := range c.armFilters(a, c.owner[a.lo]) {
			if len(l) > 0 { // else there is nothing to forget
				c.filters = c.filters.both(choices{l})
			}
		}
	}
	if c.crowded {
		return c.fail(0, "too many ways to combine the filters of joined UNIONs; split the query")
	}
	return nil
}

// rowsFilters is about the statement that starts at token stmt. name is the
// innermost name around it: values below other names are not always there.
func (c *compiler) rowsFilters(stmt, name int) (out choices) {
	for _, a := range c.arms {
		if a.stmt == stmt && !a.except { // what EXCEPT takes away needs no filter
			out = out.both(c.armFilters(a, name))
		}
	}
	return out
}

// inFilters is rowsFilters for a statement after IN. What it returns is compared,
// so values there filter too: IN (SELECT unnest(:ids)), IN (VALUES (:a), (:b)).
func (c *compiler) inFilters(stmt, name int) (out choices) {
	for _, a := range c.arms {
		if a.stmt == stmt && !a.except {
			out = out.both(c.either(c.valueFilters(a.list, name), c.armFilters(a, name)))
		}
	}
	return out
}

func (c *compiler) armFilters(a *arm, name int) choices {
	out := c.either(c.condFilters(a.where, name), c.condFilters(a.having, name))
	for _, r := range a.refs {
		if len(out) == 0 {
			return nil // more filters change nothing, and could be too many
		}
		in := name
		marked := c.toks[r.pos].mark != nil
		if marked {
			in = c.owner[r.pos]
		}
		found := never()
		if !r.nullable { // else the other side of the outer join keeps its rows
			found = c.relationFilters(r, in)
		}
		if r.inner {
			found = c.either(found, c.condFilters(r.on, in))
		}
		if marked && len(found) == 0 {
			found = choices{{in}}
		}
		out = c.either(out, found)
	}
	for _, b := range c.arms { // (SELECT ...) UNION (SELECT ...), INSERT INTO t (SELECT ...)
		if b.parent == a && b.lo == b.stmt && c.placeOf(a, b.stmt) == inSide {
			out = c.either(out, c.rowsFilters(b.stmt, name))
		}
	}
	return out
}

func (c *compiler) relationFilters(r *tableRef, name int) choices {
	switch {
	case c.derived[r.rel.lo]:
		return c.rowsFilters(r.rel.lo+1, name)
	case r.table == "": // a function: unnest(:ids)
		return c.valueFilters(r.rel, name)
	}
	found := false
	var out choices
	for _, w := range c.ctes {
		if c.reads(r, w) {
			found, out = true, out.both(c.cteFilters(w))
		}
	}
	if !found {
		return never()
	}
	return out
}

// reads reports whether r can be a use of w.
func (c *compiler) reads(r *tableRef, w *cte) bool {
	visible := w.scope.lo <= r.pos && r.pos < w.scope.hi && !r.schema
	return visible && w.name == r.table && (w.recursive || r.pos >= w.hi)
}

// inside returns the first token of the statement in w.
func (c *compiler) inside(w *cte) int {
	i := w.lo
	for i < w.hi && !c.isStatement(i) {
		i++
	}
	return i + 1
}

func (c *compiler) cteFilters(w *cte) choices {
	if out, ok := c.known[w]; ok {
		return out
	}
	c.known[w] = nil // where it reads itself, it adds no rows without a filter
	c.known[w] = c.rowsFilters(c.inside(w), c.owner[w.lo])
	return c.known[w]
}

// condFilters is about a condition that belongs to name.
func (c *compiler) condFilters(s span, name int) choices {
	if s.lo >= s.hi {
		return never()
	}
	items, op := c.splitBool(s.lo, s.hi)
	if op == "or" {
		if slices.ContainsFunc(items, func(it boolItem) bool { return c.itemMark(it) != 0 }) {
			return never() // a permission, even if a part of it is always there
		}
		return c.valueFilters(s, name)
	}
	out := never()
	for _, it := range items {
		var found choices
		g := c.match[it.hi-1]
		switch {
		case c.itemMark(it) != 0:
			found = choices{{c.owner[it.lo]}}
		case g == it.lo:
			found = c.condFilters(span{it.lo + 1, it.hi - 1}, name)
		case g == it.lo+1 && c.word(it.lo, "exists"):
			found = c.rowsFilters(g+1, name)
		case c.word(g-1, "in") && c.isStatement(g):
			found = c.either(c.inFilters(g+1, name), c.valueFilters(span{it.lo, g}, name))
		default:
			found = c.valueFilters(it.span, name)
		}
		out = c.either(out, found)
	}
	return out
}

// valueFilters looks for a value that is always there if name is selected.
func (c *compiler) valueFilters(s span, name int) choices {
	for i := s.lo; i < s.hi; i++ {
		if t := c.toks[i]; t.kind == tParam && c.owner[i] == name && !c.tenant[t.id] {
			return nil
		}
	}
	return never()
}

package query

// What the SQL text says about values and result columns. The database reports
// their types, but not which column a value is compared with, or whether an
// outer join can turn a column into NULL.
//
// Everything here is cautious: if the text is not understood, a value has no
// column and a result column may be NULL.

// Use is one place where a value is used.
type Use struct {
	Line int
	// Table and Column are the column the value is compared with or stored in.
	// They are empty if the value is used in another way.
	Table, Column string
	Stored        bool // INSERT ... VALUES (:v) or SET column = :v
	List          bool // column = ANY(:v) or column <> ALL(:v)
}

// Uses returns the uses of every value of q.Params. has reports whether a
// table has a column.
func (q *Query) Uses(has func(table, column string) bool) [][]Use {
	c := q.c
	stored := c.stored()
	out := make([][]Use, len(c.names))
	for i, t := range c.toks {
		if t.kind != tParam {
			continue
		}
		u, ok := stored[i]
		if !ok {
			u.Table, u.Column, u.List = c.compared(i, has)
		}
		u.Line = t.line
		p := c.index[t.id]
		out[p] = append(out[p], u)
	}
	return out
}

// Tables returns the name of every relation the query mentions.
func (q *Query) Tables() map[string]bool {
	out := map[string]bool{}
	for _, a := range q.c.arms {
		out[a.target] = true
		for _, r := range a.refs {
			out[r.table] = true
		}
	}
	return out
}

// MayBeNull reports whether the query can turn a column of table that is never
// NULL in the table itself into NULL.
func (q *Query) MayBeNull(table string) bool {
	c := q.c
	for i := range c.toks {
		switch c.keyword(i) {
		case "rollup", "cube", "grouping":
			return true
		case "returning": // RETURNING old.id, or WITH (OLD AS o)
			if c.word(i+1, "with") {
				return true
			}
		}
		// "old" in quotes is the same row.
		if id := c.id(i); (id == "old" || id == "new") && c.punct(i+1, ".") && !c.punct(i-1, ".") {
			return true
		}
	}
	for _, a := range c.arms {
		if setOps[c.keyword(a.lo)] && !a.condition {
			return true // the other side decides too
		}
		for _, r := range a.refs {
			if r.nullable && (r.table == "" || r.table == table || c.isCTE(r.table)) {
				return true
			}
		}
	}
	return false
}

func (c *compiler) isCTE(name string) bool {
	for _, w := range c.ctes {
		if w.name == name {
			return true
		}
	}
	return false
}

// NeverNull tells which of n result columns are never NULL because of how they
// are computed: count(...), EXISTS (...) and coalesce(..., literal).
func (q *Query) NeverNull(n int) []bool {
	c := q.c
	out := make([]bool, n)
	var list *clause
	for _, cl := range c.clauses(0, len(c.toks)) {
		switch {
		case setOps[cl.kw] || cl.kw == "returning":
			return out
		case cl.kw == "select":
			list = &cl
		}
	}
	if list == nil {
		return out
	}
	lo := list.body
	if c.word(lo, "distinct") || c.word(lo, "all") {
		lo++
		if c.word(lo, "on") {
			lo = c.match[lo+1] + 1
		}
	}
	items := c.splitComma(lo, list.hi)
	if len(items) != n { // a * stands for several columns
		return out
	}
	for i, it := range items {
		out[i] = c.neverNull(it.lo, it.hi)
	}
	return out
}

func (c *compiler) neverNull(lo, hi int) bool {
	if !c.punct(lo+1, "(") {
		return false
	}
	end := c.match[lo+1]
	switch c.toks[lo].id {
	case "count", "exists":
	case "coalesce":
		last := c.toks[end-1]
		if !c.punct(end-2, ",") || last.kind != tNumber && last.kind != tString {
			return false
		}
	default:
		return false
	}
	end++
	for (c.word(end, "filter") || c.word(end, "over")) && c.punct(end+1, "(") {
		end = c.match[end+1] + 1
	}
	return end == hi || c.word(end, "as") || end+1 == hi // AS is optional
}

// stored finds values that go directly into a column.
func (c *compiler) stored() map[int]Use {
	out := map[int]Use{}
	add := func(table, column string, lo, hi int) {
		if c.casts(lo+1) == hi { // one token, which Uses looks up if it is a value
			out[lo] = Use{Table: table, Column: column, Stored: true}
		}
	}
	for _, a := range c.arms {
		for _, cl := range c.clauses(a.lo, a.hi) {
			switch cl.kw {
			case "insert":
				c.values(a.target, cl, add)
			case "set":
				table := a.target
				if a.kind == "update" {
					table = a.refs[0].table
				}
				for _, it := range c.splitComma(cl.body, cl.hi) {
					if c.punct(it.lo+1, "=") {
						add(table, c.id(it.lo), it.lo+2, it.hi)
					}
				}
			}
		}
	}
	return out
}

// values reads INSERT INTO table (columns) VALUES (...), (...).
func (c *compiler) values(table string, cl clause, add func(table, column string, lo, hi int)) {
	var columns []string
	for i := cl.body; i < cl.hi; i++ {
		switch {
		case c.word(i, "values"):
			for _, row := range c.splitComma(i+1, cl.hi) {
				if !c.punct(row.lo, "(") {
					return
				}
				for k, v := range c.splitComma(row.lo+1, c.match[row.lo]) {
					if k < len(columns) {
						add(table, columns[k], v.lo, v.hi)
					}
				}
			}
			return
		case c.punct(i, "("):
			for _, it := range c.splitComma(i+1, c.match[i]) {
				columns = append(columns, c.id(it.lo))
			}
		}
	}
}

// casts returns the first token after the casts (::type) that start at i.
func (c *compiler) casts(i int) int {
	for i < len(c.toks) && c.toks[i].text == "::" {
		_, i = c.dotted(i + 1)
		for c.punct(i, "(") || c.punct(i, "[") {
			i = c.match[i] + 1
		}
	}
	return i
}

var comparisons = set("=", "<>", "!=", "<", ">", "<=", ">=")

// compared returns the column that the value at token i is compared with.
func (c *compiler) compared(i int, has func(table, column string) bool) (table, column string, list bool) {
	end := c.casts(i + 1)
	if c.operator(i-1) || c.operator(end) {
		return "", "", false
	}
	if end < len(c.toks) && comparisons[c.toks[end].text] {
		if table, column := c.columnAt(end+1, has); column != "" {
			return table, column, false
		}
	}
	if table, column := c.inList(i, has); column != "" {
		return table, column, false
	}
	before := i - 1
	if c.word(before-1, "any") || c.word(before-1, "all") || c.word(before-1, "some") {
		before, list = before-2, true
	}
	switch {
	case comparisons[c.toks[before].text]:
	case c.word(before-1, "distinct"): // IS [NOT] DISTINCT FROM
		before -= 2
		if c.word(before, "not") {
			before--
		}
		if !c.word(before, "is") {
			return "", "", false
		}
	default:
		return "", "", false
	}
	table, column = c.columnBefore(before, has)
	return table, column, list && column != ""
}

// inList returns the column before IN (...) if token i is an item of its list.
func (c *compiler) inList(i int, has func(table, column string) bool) (table, column string) {
	if !c.punct(i-1, "(") && !c.punct(i-1, ",") {
		return "", ""
	}
	for i--; i >= 0; i-- {
		m := c.match[i]
		if m == -1 {
			continue
		}
		if m < i { // parentheses before the token
			i = m
			continue
		}
		in := i - 1 // before the parenthesis around the token
		if !c.word(in, "in") {
			return "", ""
		}
		if c.word(in-1, "not") {
			in--
		}
		return c.columnBefore(in, has)
	}
	return "", ""
}

// operator reports whether token i makes its neighbour part of an expression.
func (c *compiler) operator(i int) bool {
	return i >= 0 && i < len(c.toks) && (c.toks[i].kind == tOp && !comparisons[c.toks[i].text] || c.punct(i, "["))
}

// columnAt reads the column that starts at i and is a whole operand.
func (c *compiler) columnAt(i int, has func(table, column string) bool) (table, column string) {
	_, end := c.dotted(i)
	if c.operator(end) || c.punct(end, "(") {
		return "", ""
	}
	return c.column(i, end, has)
}

// columnBefore reads the column that ends before i and is a whole operand.
func (c *compiler) columnBefore(i int, has func(table, column string) bool) (table, column string) {
	lo := i - 1
	for c.punct(lo-1, ".") {
		lo -= 2
	}
	if c.operator(lo - 1) {
		return "", ""
	}
	return c.column(lo, i, has)
}

// column resolves "name" or "alias.name" in the statements around it.
func (c *compiler) column(lo, hi int, has func(table, column string) bool) (table, column string) {
	alias, name := "", ""
	switch hi - lo {
	case 1:
		name = c.id(lo)
	case 3:
		if alias, name = c.id(lo), c.id(lo+2); alias == "" { // (value).field
			return "", ""
		}
	}
	if name == "" {
		return "", ""
	}
	var a *arm
	for _, x := range c.arms { // the last one is the innermost
		if x.lo <= lo && lo < x.hi {
			a = x
		}
	}
	for ; a != nil; a = a.parent {
		unknown := false // a relation here may have the column
		for _, r := range a.refs {
			switch {
			case alias != "" && alias != r.alias:
			case r.table == "" || r.renamed || c.readsCTE(r):
				unknown = true
			case has(r.table, name):
				return r.table, name
			}
		}
		if unknown {
			return "", ""
		}
	}
	return "", ""
}

// readsCTE reports whether r can be a common table expression that has the name
// of a table. WITH docs AS (SELECT ... FROM docs) reads the table.
func (c *compiler) readsCTE(r *tableRef) bool {
	for _, w := range c.ctes {
		if w.name == r.table && (w.recursive || r.pos >= w.hi) {
			return true
		}
	}
	return false
}

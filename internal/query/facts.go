package query

import (
	"slices"
	"strings"
)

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
	// Type is the SQL type that the text gives to the value, for databases that
	// do not report types: CAST(:v AS type), LIKE :v, LIMIT :v.
	Type string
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
		u.Line, u.Type = t.line, c.typeAround(i)
		p := c.index[t.id]
		out[p] = append(out[p], u)
	}
	return out
}

// typeAround returns the type that the words around the value at i give it.
func (c *compiler) typeAround(i int) string {
	switch {
	case c.word(i+1, "as") && c.punct(i-1, "(") && c.word(i-2, "cast"):
		return c.text(i+2, c.match[i-1])
	case c.operator(i + 1):
	case c.word(i-1, "like") || c.word(i-1, "glob") || c.word(i-1, "match") || c.word(i-1, "regexp"):
		return "text"
	case c.word(i-1, "limit") || c.word(i-1, "offset"):
		return "integer"
	}
	return ""
}

// text returns the tokens in [lo,hi) with single blanks.
func (c *compiler) text(lo, hi int) string {
	var words []string
	for _, t := range c.toks[lo:hi] {
		words = append(words, t.text)
	}
	return strings.Join(words, " ")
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

// Inserts reports whether the query has an INSERT into a table, and which columns
// these name.
func (q *Query) Inserts(table string) (columns []string, ok bool) {
	for _, a := range q.c.arms {
		if a.kind == "insert" && strings.EqualFold(a.target, table) {
			columns, ok = append(columns, a.columns...), true
		}
	}
	return columns, ok
}

// Changes reports whether the query has an UPDATE of a table that sets one of the
// columns.
func (q *Query) Changes(table string, columns ...string) bool {
	return slices.ContainsFunc(q.c.arms, func(a *arm) bool {
		return strings.EqualFold(a.table(), table) && q.c.changed(a, columns...) != 0
	})
}

// MayBeNull reports whether the query can turn a column of table that is never
// NULL in the table itself into NULL.
func (q *Query) MayBeNull(table string, has func(table, column string) bool) bool {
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
		empty := c.bare && c.aggregates(a)
		for _, r := range a.refs {
			if (r.nullable || empty) && c.mayRead(r, table) {
				return true
			}
		}
	}
	return c.bare && c.fromSubquery(table, has)
}

// mayRead reports whether r is table, or something that can contain it.
func (c *compiler) mayRead(r *tableRef, table string) bool {
	return r.table == "" || r.table == table || c.isCTE(r.table)
}

// fromSubquery reports whether a column of table can come out of a subquery
// that stands for a single value, as in SELECT (SELECT id FROM docs WHERE ...).
// It is NULL if there is no row. VALUES ((SELECT ...)) is the same. The column
// can also be one of the query around it: (SELECT d.id FROM marks WHERE ...).
func (c *compiler) fromSubquery(table string, has func(table, column string) bool) bool {
	reads := func(lo int) bool { // nothing matches unless lo is a parenthesis
		return slices.ContainsFunc(c.arms, func(a *arm) bool {
			return slices.ContainsFunc(a.refs, func(r *tableRef) bool {
				return lo < r.pos && r.pos < c.match[lo] && c.mayRead(r, table)
			}) || lo < a.lo && a.lo < c.match[lo] && c.passes(a, table, has)
		})
	}
	for _, a := range c.arms {
		for _, cl := range c.clauses(a.lo, a.hi) {
			if cl.kw == "" || cl.kw == "with" {
				for i := range c.top(cl.body, cl.hi) {
					if c.keyword(i) != "values" {
						continue
					}
					for _, row := range c.splitComma(i+1, cl.hi) {
						if reads(row.lo) {
							return true
						}
					}
				}
			}
			if cl.kw != "select" && cl.kw != "returning" {
				continue
			}
			for _, it := range c.splitComma(cl.body, cl.hi) {
				lo := it.lo
				for c.word(lo, "distinct") || c.word(lo, "all") {
					lo++
				}
				if reads(lo) {
					return true
				}
			}
		}
	}
	return false
}

// passes reports whether a selects a plain column that is one of table, or that
// nobody can tell the table of.
func (c *compiler) passes(a *arm, table string, has func(table, column string) bool) bool {
	for _, cl := range c.clauses(a.lo, a.hi) {
		if cl.kw != "select" {
			continue
		}
		for _, it := range c.splitComma(cl.body, cl.hi) {
			lo := it.lo
			for c.word(lo, "distinct") || c.word(lo, "all") || c.punct(lo, "(") {
				lo++
			}
			name, end := c.dotted(lo)
			next := end
			for c.punct(next, ")") {
				next++
			}
			if name != "" && c.named(next, it.hi) { // (SELECT d.id) without more always has a row
				if from, _ := c.column(lo, end, has); from == "" || from == table {
					return true
				}
			}
		}
	}
	return false
}

var aggregates = set("avg", "count", "decimal_sum", "group_concat", "max", "min", "string_agg", "sum", "total",
	"median", "percentile", "percentile_cont", "percentile_disc",
	"json_group_array", "json_group_object", "jsonb_group_array", "jsonb_group_object")

// aggregates reports whether a can return one row although it has found none,
// because it has an aggregate function but no GROUP BY.
func (c *compiler) aggregates(a *arm) bool {
	found := false
	for _, cl := range c.clauses(a.lo, a.hi) {
		switch {
		case setOps[cl.kw] && cl.lo > a.lo:
			return found // the rest belongs to the next arm
		case cl.kw == "group":
			return false
		case cl.kw == "select" || cl.kw == "having" || cl.kw == "order":
			for i := cl.body; i < cl.hi; i++ {
				found = found || c.aggregate(i, a)
			}
		}
	}
	return found
}

// afterItems are the keywords that can follow a select list. None of them can be
// the name of a window without quotes.
var afterItems = set("from", "where", "group", "having", "order", "limit", "union", "intersect", "except")

// aggregate reports whether an aggregate function of a starts at token i.
func (c *compiler) aggregate(i int, a *arm) bool {
	if !aggregates[c.toks[i].id] || !c.punct(i+1, "(") {
		return false
	}
	return !c.windowed(i) && c.belongs(i, a)
}

// windowed reports whether the function call at token i has an OVER.
func (c *compiler) windowed(i int) bool {
	if !c.punct(i+1, "(") { // d.max
		return false
	}
	end := c.match[i+1] + 1
	if c.word(end, "filter") && c.punct(end+1, "(") { // else an alias
		end = c.match[end+1] + 1
	}
	return c.word(end, "over") && (c.punct(end+1, "(") || c.id(end+1) != "" && !afterItems[c.keyword(end+1)]) // else an alias
}

// belongs reports whether the aggregate function at token i is one of a.
func (c *compiler) belongs(i int, a *arm) bool {
	if c.armOf(i) == a {
		return true
	}
	// In a subquery it can still be one of a, if it is about the columns of a:
	// SELECT (SELECT max(d.id)) FROM docs d.
	of := func(alias string) bool {
		return slices.ContainsFunc(a.refs, func(r *tableRef) bool { return r.alias == alias })
	}
	if !c.punct(i+1, "(") { // d.max, (d).max
		return c.id(i-2) == "" || of(c.id(i-2))
	}
	for lo := i + 1; ; {
		end := c.match[lo]
		for j := lo; j < end; j++ {
			if c.id(j) == "" || c.punct(j-1, ".") || c.punct(j+1, "(") || neverColumn[c.keyword(j)] || c.word(j-1, "order") {
				continue
			}
			if !c.punct(j+1, ".") {
				return true // cannot tell whose column it is
			}
			if of(c.id(j)) || c.punct(j+3, ".") && of(c.id(j+2)) { // d.id, public.docs.id
				return true
			}
		}
		for lo = end + 1; afterCall[c.id(lo)]; lo++ {
		}
		if !c.punct(lo, "(") {
			return false
		}
	}
}

// afterCall are the words between the arguments of an aggregate function and
// more that counts like them: WITHIN GROUP (...), FILTER (...).
var afterCall = set("within", "group", "filter")

// neverColumn are words that no database reads as a column without quotes.
var neverColumn = set("distinct", "all", "order", "where", "and", "or", "not", "is", "null")

// armOf returns the innermost arm around token i.
func (c *compiler) armOf(i int) (a *arm) {
	for _, x := range c.arms { // the last one is the innermost
		if x.lo <= i && i < x.hi {
			a = x
		}
	}
	return a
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
	out := make([]bool, n)
	if lists := q.c.results(n); len(lists) == 1 {
		for i, it := range lists[0] {
			out[i] = q.c.neverNull(it.lo, it.hi)
		}
	}
	return out
}

// ResultTypes tells the SQL types of n result columns, as far as the text shows
// them: CAST(... AS type), count(...) and EXISTS (...). Others are "".
func (q *Query) ResultTypes(n int) []string {
	out := make([]string, n)
	for k, items := range q.c.results(n) {
		for i, it := range items {
			t := q.c.typeOf(it.lo, it.hi)
			if k > 0 && !strings.EqualFold(t, out[i]) { // the sides of a UNION differ
				t = ""
			}
			out[i] = t
		}
	}
	return out
}

// Combined reports whether rows of the result come from both sides of a UNION
// or the like, or from a VALUES list with several rows, here or in a relation
// that the query reads.
func (q *Query) Combined() bool {
	written := q.c.returnsWritten()
	return slices.ContainsFunc(q.c.arms, func(a *arm) bool {
		return !a.condition && (setOps[q.c.keyword(a.lo)] || !written && q.c.severalRows(a))
	})
}

// returnsWritten reports whether the result is a RETURNING without subqueries.
// Its columns are those of the written table, whatever VALUES the rows came from.
func (c *compiler) returnsWritten() bool {
	cls := c.clauses(0, len(c.toks))
	last := cls[len(cls)-1]
	for i := last.body; i < last.hi; i++ {
		if c.isStatement(i) {
			return false
		}
	}
	return last.kw == "returning"
}

// severalRows reports whether a is a VALUES list with more than one row.
func (c *compiler) severalRows(a *arm) bool {
	for _, cl := range c.clauses(a.lo, a.hi) {
		if cl.kw == "" || cl.kw == "with" { // else INSERT INTO t VALUES ...
			for i := range c.top(cl.body, cl.hi) {
				if c.keyword(i) == "values" && len(c.splitComma(i+1, cl.hi)) > 1 {
					return true
				}
			}
		}
	}
	return false
}

// results returns the select list of every side of the query. It returns nil if
// they are not n expressions each, or if a side is not a plain SELECT.
func (c *compiler) results(n int) (lists [][]boolItem) {
	sides, fits := 1, true
	for _, cl := range c.clauses(0, len(c.toks)) {
		if setOps[cl.kw] {
			sides++
		}
		if cl.kw != "select" && cl.kw != "returning" {
			continue
		}
		lo := cl.body
		if c.word(lo, "distinct") || c.word(lo, "all") {
			lo++
			if c.word(lo, "on") {
				lo = c.match[lo+1] + 1
			}
		}
		items := c.splitComma(lo, cl.hi)
		if cl.kw == "returning" {
			lists, sides, fits = nil, 1, true // INSERT INTO t SELECT ... RETURNING
		}
		fits = fits && len(items) == n // a * stands for several columns
		lists = append(lists, items)
	}
	if !fits || len(lists) != sides { // UNION VALUES (...), UNION (SELECT ...)
		return nil
	}
	return lists
}

// call returns what stands in the parentheses of f(...) [AS name].
func (c *compiler) call(f string, lo, hi int) (in span, ok bool) {
	if !c.word(lo, f) || !c.punct(lo+1, "(") {
		return in, false
	}
	end := c.match[lo+1]
	return span{lo + 2, end}, c.named(end+1, hi)
}

// named reports whether an expression that ends before i is the whole item.
func (c *compiler) named(i, hi int) bool {
	return i == hi || c.word(i, "as") || i+1 == hi // AS is optional
}

// castType splits the inside of CAST(... AS type).
func (c *compiler) castType(in span) (value span, typ string) {
	for i := range c.top(in.lo, in.hi) {
		if c.keyword(i) == "as" {
			value, typ = span{in.lo, i}, c.text(i+1, in.hi)
		}
	}
	return value, typ
}

func (c *compiler) typeOf(lo, hi int) string {
	if in, ok := c.call("cast", lo, hi); ok {
		value, typ := c.castType(in)
		if isBool(typ) && !c.isTruth(value) {
			return "" // CAST(2 AS BOOLEAN) is 2, which is no bool in Go
		}
		return typ
	}
	if _, ok := c.call("exists", lo, hi); ok {
		return "boolean"
	}
	if c.word(lo, "count") && c.neverNull(lo, hi) {
		return "integer"
	}
	return ""
}

func isBool(typ string) bool {
	name, _, _ := strings.Cut(strings.ToLower(typ), " ") // boolean (1)
	return name == "boolean" || name == "bool"
}

// isTruth reports whether an expression can only be 0, 1 or NULL. It knows the
// usual ways to write that. When in doubt, it says no.
func (c *compiler) isTruth(s span) bool {
	_, op := c.splitBool(s.lo, s.hi)
	return op != "" || c.isTest(s) // AND and OR give 0 or 1 for any numbers
}

// isTest does the same for an expression without AND and OR around it.
func (c *compiler) isTest(s span) bool {
	first := c.keyword(s.lo)
	switch {
	case c.match[s.lo] == s.hi-1 && !c.isStatement(s.lo):
		return c.isTruth(span{s.lo + 1, s.hi - 1})
	case s.hi-s.lo == 1:
		return c.toks[s.lo].kind == tParam || first == "true" || first == "false"
	case first == "not" || isBool(c.typeOf(s.lo, s.hi)):
		return true
	}
	// Arithmetic binds tighter than a comparison, so one of those is enough,
	// unless something else is not where it usually stands.
	found := false
	for i := range c.top(s.lo, s.hi) {
		switch kw := c.keyword(i); kw {
		case "case": // CASE WHEN a = b THEN 2 END
			return false
		case "isnull", "notnull": // a ISNULL + 1
			if i != s.hi-1 {
				return false
			}
			found = true
		case "not": // 1 + NOT a = b, a NOT NULL + 1
			if c.toks[i-1].kind == tOp { // 1 + NOT glob(a, b)
				return false
			}
			if i+2 == s.hi { // a NOT NULL, a IS NOT b
				return true
			}
			if !c.word(i-1, "is") && !c.word(i+1, "in") && !c.word(i+1, "like") && !c.word(i+1, "glob") && !c.word(i+1, "between") {
				return false
			}
		case "in": // a IN (1) + 1
			if c.match[i+1] != s.hi-1 {
				return false
			}
			found = true
		case "is", "between":
			found = true
		case "like", "glob": // else a column or a function
			found = found || i > s.lo && c.toks[i-1].kind != tOp
		default: // the sign of a number can be part of the operator, as in a=-1
			op := strings.TrimRight(c.toks[i].text, "+-~")
			found = found || op == "==" || comparisons[op]
		}
	}
	return found
}

func (c *compiler) neverNull(lo, hi int) bool {
	if !c.punct(lo+1, "(") {
		return false
	}
	end := c.match[lo+1]
	switch c.toks[lo].id {
	case "count", "exists":
	case "cast":
		if in, _ := c.castType(span{lo + 2, end}); !c.neverNull(in.lo, in.hi) {
			return false
		}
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
	return c.named(end, hi)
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
				name := ""
				if it.hi == it.lo+1 { // else a part of a column, as in meta['author']
					name = c.id(it.lo)
				}
				columns = append(columns, name)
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
	if table, column := c.between(i, has); column != "" {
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

// between returns the column before BETWEEN if token i is one of its limits. The
// other limit must be a single token, or a value with casts.
func (c *compiler) between(i int, has func(table, column string) bool) (table, column string) {
	at := i - 1
	if and := at; c.word(and, "and") {
		for at--; at > 0 && !c.word(at, "between"); {
			at--
		}
		if c.casts(at+2) != and {
			return "", ""
		}
	}
	if !c.word(at, "between") {
		return "", ""
	}
	if c.word(at-1, "not") {
		at--
	}
	return c.columnBefore(at, has)
}

// inList returns the column before IN (...) if token i is an item of its list, but
// not if it is part of a subquery: IN (SELECT ... LIMIT 1, :v).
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
		if !c.word(in, "in") || c.isStatement(i) {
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
	for a := c.armOf(lo); a != nil; a = a.parent {
		// DO UPDATE reads the row that is there, and the new one.
		if len(a.conflicts) > 0 && lo >= a.conflicts[0].lo && (alias == a.as || alias == "excluded") && has(a.target, name) {
			return a.target, name
		}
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
		// SQLite finds the row number of a table here before a column further out.
		if c.bare && alias == "" && len(a.refs) > 0 && (name == "rowid" || name == "_rowid_" || name == "oid") {
			unknown = true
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

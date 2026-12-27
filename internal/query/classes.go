package query

import (
	"slices"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/schema"
)

// listed has the settings for tables whose rows belong to tenants. Names of
// tables are in small letters.
type listed struct {
	require map[string]string
	aliases map[string][]string // other names of those columns
	through map[string]schema.Link
	guarded map[string]bool // the database alone chooses the rows
}

func (l listed) has(table string) bool {
	table = strings.ToLower(table)
	return l.require[table] != "" || l.through[table].Column != ""
}

// column returns the column that keeps the rows of a table apart, and the setting
// that names it.
func (l listed) column(table string) (column, setting string) {
	table = strings.ToLower(table)
	if col := l.require[table]; col != "" {
		return col, "require"
	}
	return l.through[table].Column, "through"
}

// identity returns what the values of a column of r stand for: the column itself,
// or the key of a parent. child tells that the column is the link of r. The
// identity is empty if r may be something else than the table with that name.
func (c *compiler) identity(l listed, r *tableRef, column string) (key string, child bool) {
	if r == nil || r.renamed || c.definition(r) != nil {
		return
	}
	table := strings.ToLower(r.table)
	if link := l.through[table]; link.Column == column {
		parent, ref, _ := strings.Cut(link.Key, ".")
		return schema.Key(strings.ToLower(parent), ref), true
	}
	return schema.Key(table, column), false
}

// chosen returns the relation whose column is item k of the select list of a, if
// the column has this identity.
func (c *compiler) chosen(l listed, a *arm, k int, key string) *tableRef {
	items := c.splitComma(a.list.lo, a.list.hi)
	if k >= len(items) || slices.ContainsFunc(items[:k], func(it boolItem) bool { return c.toks[it.hi-1].text == "*" }) {
		return nil // d.* is any number of columns
	}
	it := items[k]
	if it.hi-it.lo != 3 && !c.word(it.lo+3, "as") || !c.punct(it.lo+1, ".") {
		return nil
	}
	i := slices.IndexFunc(a.refs, func(r *tableRef) bool { return r.alias == c.id(it.lo) })
	if i < 0 {
		return nil
	}
	if got, _ := c.identity(l, a.refs[i], c.id(it.lo+2)); got != key {
		return nil
	}
	return a.refs[i]
}

// subquery is the same for the first column of the subquery in [lo,hi), which must
// be a single SELECT.
func (c *compiler) subquery(l listed, lo, hi int, key string) *tableRef {
	if !c.isStatement(lo) || c.match[lo] != hi-1 {
		return nil
	}
	var only *arm
	for _, a := range c.arms {
		if a.stmt == lo+1 {
			if only != nil {
				return nil // UNION
			}
			only = a
		}
	}
	return c.chosen(l, only, 0, key)
}

// subtotals reports whether the GROUP BY of a adds rows in which its columns are
// NULL.
func (c *compiler) subtotals(a *arm) bool {
	for i := range c.top(a.group.lo, a.group.hi) {
		switch c.keyword(i) {
		case "rollup", "cube", "grouping":
			return true
		}
	}
	return false
}

// table returns the table that a writes to, or "".
func (a *arm) table() string {
	if a.kind == "update" {
		return a.refs[0].table
	}
	return a.target
}

// changed returns the token in a SET of a that names one of the columns, or 0.
func (c *compiler) changed(a *arm, columns ...string) int {
	for _, cl := range c.clauses(a.lo, a.hi) {
		if cl.kw != "set" {
			continue
		}
		for _, it := range c.splitComma(cl.body, cl.hi) {
			for i, t := range c.toks[it.lo:it.hi] {
				if t.text == "=" {
					break
				}
				if slices.Contains(columns, t.id) {
					return it.lo + i
				}
			}
		}
	}
	return 0
}

// inserted returns the rows of an INSERT ... VALUES. list tells that the new rows
// come from the select list of a instead.
func (c *compiler) inserted(a *arm) (rows []boolItem, list bool) {
	for _, cl := range c.clauses(a.lo, a.hi) {
		if cl.kw != "insert" {
			continue
		}
		for i := range c.top(cl.body, cl.hi) {
			if c.word(i, "values") {
				return c.splitComma(i+1, cl.hi), false
			}
		}
	}
	return nil, true
}

// valueAt returns item k of one row of VALUES, which is empty if there is none.
func (c *compiler) valueAt(row boolItem, k int) span {
	if !c.punct(row.lo, "(") { // nothing after VALUES or a comma
		return span{}
	}
	items := c.splitComma(row.lo+1, c.match[row.lo])
	if k >= len(items) {
		return span{}
	}
	return items[k].span
}

// twice reports whether an INSERT names a column more than once. SQLite accepts that,
// and takes the last value for an INTEGER PRIMARY KEY but the first for others.
func (a *arm) twice(column string) bool {
	return slices.Contains(a.columns[slices.Index(a.columns, column)+1:], column)
}

// tenants checks that a query is about one tenant: there is only one value for the
// columns listed under require, and what is written to them is that value too.
func (c *compiler) tenants(l listed) error {
	for _, a := range c.arms {
		table := a.table()
		col := l.require[strings.ToLower(table)]
		if col == "" {
			continue
		}
		aliases := l.aliases[strings.ToLower(table)]
		if i := c.changed(a, append([]string{col}, aliases...)...); i != 0 {
			return c.fail(i, "%s.%s cannot be changed: the row would belong to another tenant (it is listed under require)", table, col)
		}
		if a.kind == "update" {
			continue
		}
		if len(a.columns) == 0 {
			return c.fail(a.lo, "name the columns of %s, so that its tenant can be found (it is listed under require)", table)
		}
		for _, name := range a.columns {
			if slices.Contains(aliases, name) {
				return c.fail(a.lo, "%s is another name of %s.%s; write only that (it is listed under require)", name, table, col)
			}
		}
		k := slices.Index(a.columns, col)
		if k < 0 {
			continue // the default of the column, such as the number of a new tenant
		}
		if a.twice(col) {
			return c.fail(a.lo, "%s.%s is named twice; write it once (it is listed under require)", table, col)
		}
		rows, list := c.inserted(a)
		fine := true
		if list {
			fine = c.tenantItem(l, a, k)
		}
		for _, row := range rows {
			fine = fine && c.tenantValue(c.valueAt(row, k))
		}
		if !fine {
			return c.fail(a.lo, "%s.%s must be a :param, which is the tenant (it is listed under require)", table, col)
		}
	}
	for i, t := range c.toks {
		if t.kind != tParam || !c.tenant[t.id] {
			continue
		}
		p := c.index[t.id]
		if c.only >= 0 && c.only != p {
			return c.fail(i, "the query is about two tenants, :%s and :%s; write a query for each, and run them in one transaction if they belong together", c.names[c.only], c.names[p])
		}
		c.only = p
	}
	return nil
}

// tenantItem reports whether item k of the select list of a is the tenant: the
// value, or the listed column of a relation, which required has compared with it.
func (c *compiler) tenantItem(l listed, a *arm, k int) bool {
	items := c.splitComma(a.list.lo, a.list.hi)
	if k >= len(items) || slices.ContainsFunc(items[:k], func(it boolItem) bool { return c.toks[it.hi-1].text == "*" }) {
		return false // d.* is any number of columns
	}
	s := items[k].span
	if c.word(s.lo, "distinct") || c.word(s.lo, "all") {
		s.lo++
	}
	if c.word(s.hi-2, "as") {
		s.hi -= 2
	}
	if c.tenantValue(s) {
		return true
	}
	if s.hi-s.lo != 3 || !c.punct(s.lo+1, ".") || c.aggregates(a) || c.subtotals(a) {
		return false
	}
	i := slices.IndexFunc(a.refs, func(r *tableRef) bool { return r.alias == c.id(s.lo) })
	if i < 0 || a.refs[i].nullable {
		return false
	}
	col := l.require[strings.ToLower(a.refs[i].table)]
	return col != "" && col == c.id(s.lo+2)
}

// exact are the types for which a CAST gives the same value or an error, as long as
// the column has the same Go type, which package check makes sure of.
var exact = set("int", "integer", "bigint", "smallint", "int2", "int4", "int8", "text", "varchar", "uuid")

// tenantValue reports whether s is one :param, maybe with a CAST, and takes it for
// the tenant then.
func (c *compiler) tenantValue(s span) bool {
	if in, ok := c.call("cast", s.lo, s.hi); ok {
		value, typ := c.castType(in)
		if !exact[strings.ToLower(typ)] {
			return false
		}
		s = value
	} else if s.hi-s.lo == 3 && c.toks[s.lo+1].text == "::" && exact[c.toks[s.lo+2].id] {
		s.hi = s.lo + 1
	}
	if !c.value(s.lo, s.hi) {
		return false
	}
	c.tenant[c.toks[s.lo].id] = true
	return true
}

// children checks what is written to tables listed under through. The link of a
// new row must come from a parent, which required has checked: a value could name
// the parent of another tenant. An existing link stays as it is.
func (c *compiler) children(l listed) error {
	for _, a := range c.arms {
		table := a.table()
		link := l.through[strings.ToLower(table)]
		if link.Column == "" {
			continue
		}
		if i := c.changed(a, append([]string{link.Column}, link.Aliases...)...); i != 0 {
			return c.fail(i, "%s.%s cannot be changed: the row could get a parent of another tenant (it is listed under through)", table, link.Column)
		}
		if a.kind == "update" {
			continue
		}
		for _, name := range a.columns {
			if slices.Contains(link.Aliases, name) {
				return c.fail(a.lo, "%s is another name of %s.%s; write only that (it is listed under through)", name, table, link.Column)
			}
		}
		if a.twice(link.Column) {
			return c.fail(a.lo, "%s.%s is named twice; write it once (it is listed under through)", table, link.Column)
		}
		// Not identity: a common table expression can have the name of the target.
		parent, ref, _ := strings.Cut(link.Key, ".")
		key := schema.Key(strings.ToLower(parent), ref)
		k := slices.Index(a.columns, link.Column)
		rows, list := c.inserted(a)
		fine := k >= 0
		switch {
		case !fine:
		case list:
			from := c.chosen(l, a, k, key)
			fine = from != nil
			if fine && !link.Refuses && (from.nullable || c.aggregates(a) || c.subtotals(a)) {
				return c.fail(a.lo, "%s.%s could be NULL, or a new number: read it from an inner join, without aggregate functions, ROLLUP, CUBE or GROUPING SETS (it is listed under through)", table, link.Column)
			}
		default:
			for _, row := range rows {
				if s := c.valueAt(row, k); c.subquery(l, s.lo, s.hi, key) == nil {
					fine = false
				} else if !link.Refuses {
					return c.fail(row.lo, "without a parent, %s.%s would be NULL or a new number and no error; use INSERT INTO %s (...) SELECT p.%s, ... FROM %s p WHERE ... (it is listed under through)", table, link.Column, table, link.Ref, link.Parent)
				}
			}
		}
		if !fine {
			return c.fail(a.lo, "%s.%s must come from a row of %s that the query is allowed to see: name the columns and write (SELECT p.%s FROM %s p WHERE ... AND p.%s = :%s) as its value (it is listed under through)", table, link.Column, link.Parent, link.Ref, link.Parent, link.Ref, link.Column)
		}
	}
	return nil
}

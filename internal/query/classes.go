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

// children checks what is written to tables listed under through. The link of a
// new row must come from a parent, which required has checked: a value could name
// the parent of another tenant. An existing link stays as it is.
func (c *compiler) children(l listed) error {
	for _, a := range c.arms {
		table := a.target
		if a.kind == "update" {
			table = a.refs[0].table
		}
		link := l.through[strings.ToLower(table)]
		if link.Column == "" {
			continue
		}
		var rows []boolItem // of VALUES
		list := true
		for _, cl := range c.clauses(a.lo, a.hi) {
			switch cl.kw {
			case "set":
				for _, it := range c.splitComma(cl.body, cl.hi) {
					for i, t := range c.toks[it.lo:it.hi] {
						if t.text == "=" {
							break
						}
						if t.id == link.Column || slices.Contains(link.Aliases, t.id) {
							return c.fail(it.lo+i, "%s.%s cannot be changed: the row could get a parent of another tenant (it is listed under through)", table, link.Column)
						}
					}
				}
			case "insert":
				for i := range c.top(cl.body, cl.hi) {
					if c.word(i, "values") {
						list, rows = false, c.splitComma(i+1, cl.hi)
					}
				}
			}
		}
		if a.kind == "update" {
			continue
		}
		for _, name := range a.columns {
			if slices.Contains(link.Aliases, name) {
				return c.fail(a.lo, "%s is another name of %s.%s; write only that (it is listed under through)", name, table, link.Column)
			}
		}
		// Not identity: a common table expression can have the name of the target.
		parent, ref, _ := strings.Cut(link.Key, ".")
		key := schema.Key(strings.ToLower(parent), ref)
		k := slices.Index(a.columns, link.Column)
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
				items := c.splitComma(row.lo+1, c.match[row.lo])
				if k >= len(items) || c.subquery(l, items[k].lo, items[k].hi, key) == nil {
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

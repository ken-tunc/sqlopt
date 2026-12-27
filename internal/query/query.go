package query

import (
	"fmt"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// Options say how to read a file and what to insist on.
type Options struct {
	Lex LexOptions
	// Require maps a table to the column that every use of it must compare
	// with a value. Tables are named without a schema; case does not matter.
	Require map[string]string
	// Aliases are other names of these columns that the schema does not show: rowid.
	Aliases map[string][]string
	// Through maps a table without such a column to the foreign key that leads to
	// its parent. Every use must be tied to a use of the parent.
	Through map[string]schema.Link
	// Guarded tables need no condition: the database chooses their rows.
	Guarded map[string]bool
}

// Query is one checked query.
type Query struct {
	Name   string
	Kind   string // many, one or exec
	Line   int
	Params []string   // every value, in order of first use
	Frags  []Fragment // Frags[0] stands for the query itself

	c *compiler
}

// Fragment is a name chosen in Go.
type Fragment struct {
	Name   string
	Line   int
	Sort   bool
	Fixed  bool  // a sort key whose direction is written in the SQL
	Parent int   // fragment that must be selected first, 0 for none
	Params []int // values passed when selecting it
}

// Parse reads a file and checks the rules of SPEC.md that need no database.
func Parse(file, src string, o Options) ([]*Query, error) {
	req := listed{require: map[string]string{}, aliases: map[string][]string{}, through: map[string]schema.Link{}, guarded: map[string]bool{}}
	for table, column := range o.Require {
		if strings.Contains(table, ".") {
			return nil, fmt.Errorf("require: write %q without the schema; it applies to every schema", table)
		}
		table = strings.ToLower(table)
		if old, ok := req.require[table]; ok && old != column {
			return nil, fmt.Errorf("require: %q is listed twice with different columns; case does not matter", table)
		}
		req.require[table] = column
	}
	for table, names := range o.Aliases {
		req.aliases[strings.ToLower(table)] = names
	}
	for table, link := range o.Through {
		req.through[strings.ToLower(table)] = link
	}
	for table := range o.Guarded {
		req.guarded[strings.ToLower(table)] = !req.has(table)
	}
	raws, err := lexFile(file, src, o.Lex)
	if err != nil {
		return nil, err
	}
	seen := map[string]int{}
	var qs []*Query
	for _, raw := range raws {
		if l := seen[raw.name]; l != 0 {
			return nil, &Error{file, raw.line, raw.name, "a query with this name exists already"}
		}
		seen[raw.name] = raw.line
		c, err := compile(file, raw)
		if err != nil {
			return nil, err
		}
		c.bare = o.Lex.BareColumns
		for _, check := range []func() error{
			func() error { return c.required(req) },
			func() error { return c.upserts(req) },
			func() error { return c.children(req) },
			func() error { return c.tenants(req) },
			c.guardWrites,
			c.findFilters, // after required
		} {
			if err := check(); err != nil {
				return nil, err
			}
		}
		q := &Query{Name: raw.name, Kind: raw.kind, Line: raw.line, Params: c.names, c: c}
		for _, f := range c.frags {
			q.Frags = append(q.Frags, Fragment{f.name, f.line, f.sort, f.fixed, f.parent, f.params})
		}
		qs = append(qs, q)
	}
	return qs, nil
}

// Tenant returns the index in Params of the value that names the tenant, or -1. It is
// the only one that is compared with columns listed under Require or stored there.
func (q *Query) Tenant() int { return q.c.only }

// Filters returns lists of fragments. The query shows everything unless at least
// one of each list is selected.
func (q *Query) Filters() [][]int { return q.c.filters }

// Template returns the form that package rt renders.
func (q *Query) Template(placeholder string) *rt.Query { return q.c.query(placeholder) }

// Written returns the SQL of the file without comments. It does not go
// through the template.
func (q *Query) Written(placeholder string) string { return q.c.written(placeholder) }

// Explicit returns the template with every fragment selected and every
// condition in parentheses. If the database reads it as the same statement
// as Written, the fragments were cut at the right places.
func (q *Query) Explicit(placeholder string) string { return q.c.explicit(placeholder) }

// Grouped returns Written with parentheses around every WHERE, HAVING and ON
// condition, and around every part between their ANDs or ORs. If the database
// reads it as the same statement, G7 and G8 have looked at the right conditions.
func (q *Query) Grouped(placeholder string) string { return q.c.grouped(placeholder) }

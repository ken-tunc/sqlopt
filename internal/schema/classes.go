package schema

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Classes says for every table how its rows are kept apart from those of other
// tenants. Tables that are in none of the maps are shared, or are views and
// partitions, which package check looks at where they are used.
type Classes struct {
	Require map[string]string   // table -> column that has the tenant
	Aliases map[string][]string // other names of these columns that the schema does not show: rowid
	Through map[string]Link     // table -> the way to its parent
	Guarded map[string]bool     // the database does it, with row-level security
}

// Link is a foreign key to a table that is not shared.
type Link struct {
	Column  string
	Parent  string
	Ref     string // column of Parent
	Key     string // Ref, or what that stands for if it is the Column of another Link
	Refuses bool   // Column refuses NULL
	// Aliases are other names of Column that the schema does not show: rowid.
	Aliases []string
}

// FindClasses combines the settings with the schema. Every table needs an entry,
// so that a new one cannot be forgotten.
func FindClasses(c *Catalog, require, through map[string]string, shared []string) (*Classes, error) {
	out := &Classes{Require: require, Aliases: map[string][]string{}, Through: map[string]Link{}, Guarded: map[string]bool{}}
	if slices.Contains(shared, "*") {
		if len(require) > 0 || len(through) > 0 || len(shared) > 1 {
			return nil, errors.New(`shared: "*" says that no table belongs to a tenant, so nothing else can be listed`)
		}
		for _, t := range c.Tables {
			if t.Guarded {
				return nil, fmt.Errorf(`shared: "*" says that no table belongs to a tenant, but %s has row-level security; list the tables that are shared`, t.Name)
			}
		}
		return out, nil
	}
	var errs []error
	fail := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	class := map[string]string{}
	add := func(setting, table string) {
		if c.Table(table) == nil {
			fail("%s: no table %s in the schema", setting, table)
		}
		if old := class[table]; old != "" {
			fail("%s is listed under %s and under %s", table, old, setting)
		}
		class[table] = setting
	}
	for _, name := range slices.Sorted(maps.Keys(require)) {
		add("require", name)
	}
	for _, name := range slices.Sorted(maps.Keys(through)) {
		add("through", name)
	}
	excused := map[string]bool{} // false until it is used; columns of shared tables that may refer to tables that are not
	for _, name := range shared {
		if table, _, ok := strings.Cut(name, "."); !ok {
			add("shared", name)
		} else if !slices.Contains(shared, table) {
			fail("shared: %s is a column, list %s too", name, table)
		} else {
			excused[name] = false
		}
	}
	for _, t := range c.Tables {
		if t.Guarded && class[t.Name] == "" {
			out.Guarded[t.Name] = true
		}
	}
	// separate reports whether the rows of a table belong to tenants.
	separate := func(table string) bool {
		return class[table] == "require" || class[table] == "through" || out.Guarded[table]
	}
	// owner returns the table with the setting for the rows of a table, or "" if
	// they belong to no tenant. That of a partition is above it.
	owner := func(table string) string {
		if separate(table) {
			return table
		}
		if t := c.Table(table); t != nil && t.Below {
			if i := slices.IndexFunc(t.Reads, separate); i >= 0 {
				return t.Reads[i]
			}
		}
		return ""
	}
	for _, t := range c.Tables {
		switch class[t.Name] {
		case "":
			// Package check rejects a use of a partition of a table that is not
			// shared. A table that inherits can have a tenant that its parent lacks.
			if !t.View && !t.Partition && owner(t.Name) == "" {
				fail("table %s is not listed under require, through or shared%s", t.Name, hint(&t, require, separate))
			}
		case "require":
			if names := aliases(c, &t, require[t.Name]); len(names) > 0 {
				out.Aliases[t.Name] = names
			}
			for _, fk := range t.ForeignKeys {
				// A foreign key to the tenant column itself has the same value.
				if col, to := require[t.Name], owner(fk.Table); slices.Equal(fk.Columns, []string{col}) && to != "" && to != t.Name && fk.Refs[0] != require[to] {
					fail("require: %s.%s refers to %s, so its value does not tell the tenant; list %s under through, or %s under require if %s is the tenant",
						t.Name, col, fk.Table, t.Name, to, Key(to, fk.Refs[0]))
				}
			}
		case "through":
			link, err := findLink(c, &t, through[t.Name], separate)
			if err != nil {
				errs = append(errs, err)
			}
			out.Through[t.Name] = link
		case "shared":
			for _, fk := range t.ForeignKeys {
				key := Key(t.Name, strings.Join(fk.Columns, ", "))
				if _, ok := excused[key]; ok {
					excused[key] = true // the same column can have two foreign keys
				} else if owner(fk.Table) != "" {
					fail("shared: %s refers to %s, which is not shared; list %s under through, or %s under shared too if every tenant may see it", key, fk.Table, t.Name, key)
				}
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(excused)) {
		if !excused[key] {
			fail("shared: %s is no foreign key; remove it", key)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(out.Through)) {
		key, err := root(out.Through, name)
		if err != nil {
			errs = append(errs, err)
		}
		link := out.Through[name]
		link.Key = key
		out.Through[name] = link
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// hint says what speaks for one of the settings.
func hint(t *Table, require map[string]string, separate func(table string) bool) string {
	if t.Open {
		return "; its row-level security does not count, because it has no policy or one that is always true"
	}
	for _, other := range slices.Sorted(maps.Keys(require)) {
		if slices.ContainsFunc(t.Columns, func(c Column) bool { return c.Name == require[other] }) {
			return fmt.Sprintf("; it has a column %s, like %s", require[other], other)
		}
	}
	for _, fk := range t.ForeignKeys {
		if separate(fk.Table) {
			return fmt.Sprintf("; %s refers to %s", strings.Join(fk.Columns, ", "), fk.Table)
		}
	}
	return ""
}

func findLink(c *Catalog, t *Table, column string, separate func(table string) bool) (Link, error) {
	col := c.Column(t.Name, column)
	if col == nil {
		return Link{}, fmt.Errorf("through: no column %s.%s in the schema", t.Name, column)
	}
	var out Link
	for _, fk := range t.ForeignKeys {
		if !slices.Equal(fk.Columns, []string{column}) || !separate(fk.Table) || fk.Table == t.Name {
			continue
		}
		if out.Parent != "" && out.Parent != fk.Table {
			return Link{}, fmt.Errorf("through: %s.%s refers to %s and to %s; sqlopt cannot tell which one has the tenant", t.Name, column, out.Parent, fk.Table)
		}
		out = Link{Column: column, Parent: fk.Table, Ref: fk.Refs[0], Refuses: col.NotNull && t.Numbered != column}
	}
	if out.Parent == "" {
		return Link{}, fmt.Errorf("through: %s.%s has no foreign key of its own to a table that belongs to a tenant", t.Name, column)
	}
	out.Aliases = aliases(c, t, column)
	return out, nil
}

// aliases returns the names besides its own that SQLite accepts for a column.
func aliases(c *Catalog, t *Table, column string) (names []string) {
	if t.Numbered != column {
		return nil
	}
	for _, name := range []string{"rowid", "_rowid_", "oid"} {
		if c.Column(t.Name, name) == nil {
			names = append(names, name)
		}
	}
	return names
}

// root follows the links from the column of a table as long as they refer to the
// column of another link: both have the same values.
func root(links map[string]Link, table string) (string, error) {
	seen := map[string]bool{}
	key := ""
	for at, same := table, true; ; {
		l, ok := links[at]
		if !ok {
			return key, nil
		}
		if seen[at] {
			return "", fmt.Errorf("through: %s leads back to itself; one of the tables needs the tenant", table)
		}
		seen[at] = true
		if same {
			key = Key(l.Parent, l.Ref)
		}
		at, same = l.Parent, same && links[l.Parent].Column == l.Ref
	}
}

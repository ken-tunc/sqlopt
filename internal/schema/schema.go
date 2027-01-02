// Package schema describes the tables and types of a database, and which Go
// types they become.
package schema

import (
	"fmt"
	"slices"
	"strings"
)

// Type is a database type and how Go sees it.
type Type struct {
	DB    string // as the database writes it
	Go    string // Go type of the value, or of one element; "" if not supported
	Enum  string // database name of the enum, then Go is "string"
	Array bool
	JSON  bool   // made for JSON documents, or the usual type for them
	Range string // for a range, the name of the type of its bounds
	Multi bool   // a multirange, which Go sees as a slice of ranges
	Time  string // for times stored as text, their format: query.TimeFormat.SQL
	Hint  string // what to do instead, if the type is not supported
}

// Column is a column of a table or of a result.
type Column struct {
	Table   string // "" for a computed result column
	Name    string
	From    string // name in Table, if a result column has another one
	Type    Type
	NotNull bool
}

// Table is a table or view.
type Table struct {
	Name        string
	Columns     []Column
	Hidden      []Column // more columns, which SELECT * leaves out
	PrimaryKey  []string
	ForeignKeys []ForeignKey
	Replaces    bool     // writing a row can delete others that conflict with it
	Reads       []string // tables whose rows it shows: those behind a view, partitions and their parents
	Named       []string // those of Reads that a view, or a view behind it, names itself
	Numbered    string   // column in which the database stores a new number instead of NULL
	Content     string   // table that a full-text index is about, if it keeps no text itself
	Command     string   // column that stores nothing: an INSERT into it is an order to the index
	View        bool
	Invoker     bool // a view that reads with the rights of whoever uses it
	Below       bool // a partition, or a table that inherits from another
	Partition   bool // only the former, which has no columns of its own
	// Guarded tells that row-level security chooses the rows, and Open that it is
	// on but lets everything or nothing through.
	Guarded, Open bool
	// Path is how the database finds the table: "docs", or "app"."docs". Only
	// databases with row-level security have it.
	Path string
}

// ForeignKey says that Columns hold the values of Refs in Table.
type ForeignKey struct {
	Columns []string
	Table   string
	Refs    []string
}

// Enum becomes a Go string type with constants.
type Enum struct {
	Name   string
	Values []string
}

// Catalog is the whole schema.
type Catalog struct {
	Tables []Table
	Enums  []Enum
	// Aggregates has the names of all aggregate and window functions, in small letters.
	Aggregates map[string]bool
	Setup      Setup
}

// Setup is Go code that the generated package needs because of the schema.
type Setup struct {
	Code    string
	Imports []string
}

// All returns all columns, the hidden ones too.
func (t *Table) All() []Column { return slices.Concat(t.Columns, t.Hidden) }

// Table returns the table with this name, or nil.
func (c *Catalog) Table(name string) *Table {
	for i := range c.Tables {
		if c.Tables[i].Name == name {
			return &c.Tables[i]
		}
	}
	return nil
}

// Column returns the column, or nil.
func (c *Catalog) Column(table, column string) *Column {
	if t := c.Table(table); t != nil {
		for i := range t.Columns {
			if t.Columns[i].Name == column {
				return &t.Columns[i]
			}
		}
		for i := range t.Hidden {
			if t.Hidden[i].Name == column {
				return &t.Hidden[i]
			}
		}
	}
	return nil
}

// Key names a column as table.column.
func Key(table, column string) string { return table + "." + column }

// IDs maps table.column to the Go type that only values of that key have.
type IDs map[string]string

// FindIDs gives every single-column primary key its own Go type. Foreign keys
// get the type of what they refer to. named adds or overrides types, for keys
// that the schema does not show.
func FindIDs(c *Catalog, named map[string]string) (IDs, error) {
	ids := IDs{}
	for key, name := range named {
		table, column, _ := strings.Cut(key, ".")
		col := c.Column(table, column)
		if col == nil {
			return nil, fmt.Errorf("types: no column %q in the schema", key)
		}
		if !canBeID(col.Type) {
			return nil, fmt.Errorf("types: %s is %s; only integers, text and uuid can have a type of their own", key, col.Type.DB)
		}
		if GoName(name) != name {
			return nil, fmt.Errorf("types: %q is not an exported Go name; use %q", name, GoName(name))
		}
		ids[key] = name
	}
	seen := map[string]bool{}      // also stops a circle of foreign keys
	derived := map[string]string{} // Go type -> the key it was made for
	var find func(t *Table, column string) (string, error)
	find = func(t *Table, column string) (string, error) {
		key := Key(t.Name, column)
		if name, ok := ids[key]; ok || seen[key] {
			return name, nil
		}
		seen[key] = true
		name, from := "", ""
		for _, fk := range t.ForeignKeys {
			i := slices.Index(fk.Columns, column)
			to := c.Table(fk.Table)
			if i < 0 || to == nil {
				continue
			}
			other, err := find(to, fk.Refs[i])
			if err != nil {
				return "", err
			}
			if other == "" {
				continue
			}
			if name != "" && name != other {
				return "", fmt.Errorf("%s refers to %s and to %s; choose its type under \"types\"", key, from, fk.Table)
			}
			name, from = other, fk.Table
		}
		// A column of a full-text index has the values of the one it is about.
		shows := func(col Column) bool { return col.Name == column }
		if content := c.Table(t.Content); content != nil && slices.ContainsFunc(t.Columns, shows) {
			other, err := find(content, column)
			if err != nil {
				return "", err
			}
			name = other
		}
		if name == "" && len(t.PrimaryKey) == 1 && t.PrimaryKey[0] == column && canBeID(c.Column(t.Name, column).Type) {
			name = idName(t.Name, column)
			if other := derived[name]; other != "" {
				return "", fmt.Errorf("%s and %s would both be %s; choose another name for one of them under \"types\"", other, key, name)
			}
			derived[name] = key
		}
		if name != "" {
			ids[key] = name
		}
		return name, nil
	}
	for i := range c.Tables {
		for _, col := range c.Tables[i].All() {
			if _, err := find(&c.Tables[i], col.Name); err != nil {
				return nil, err
			}
		}
	}
	return ids, sameType(c, ids)
}

// sameType checks that all columns of an ID type have one Go type.
func sameType(c *Catalog, ids IDs) error {
	first := map[string]Column{}
	for _, t := range c.Tables {
		for _, col := range t.All() {
			name := ids[Key(t.Name, col.Name)]
			if name == "" {
				continue
			}
			if old, ok := first[name]; ok && old.Type.Go != col.Type.Go {
				return fmt.Errorf("%s would be %s for %s.%s and %s for %s.%s; choose another name for one of them under \"types\"",
					name, old.Type.Go, old.Table, old.Name, col.Type.Go, t.Name, col.Name)
			}
			first[name] = col
		}
	}
	return nil
}

func canBeID(t Type) bool {
	switch t.Go {
	case "int16", "int32", "int64", "string", "uuid.UUID":
		return t.Enum == "" && !t.Array
	}
	return false
}

// idName is DocumentID for documents.id and documents.document_id, and
// CountryCode for countries.code.
func idName(table, column string) string {
	one := Singular(table)
	return GoName(one + "_" + strings.TrimPrefix(column, one+"_"))
}

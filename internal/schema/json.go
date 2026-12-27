package schema

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strings"
)

// GoType is a type that the user wrote.
type GoType struct {
	Import  string // import path of its package
	Package string // name of its package
	Name    string
}

func (t GoType) String() string {
	if t.Name == "" {
		return ""
	}
	return t.Import + "." + t.Name
}

// Docs maps table.column to the Go type of the JSON documents in the column.
type Docs map[string]GoType

// FindDocs reads the setting that names these types, such as
// "docs.meta": "example.com/app/docmeta.Meta". The names of the packages stay empty.
func FindDocs(c *Catalog, ids IDs, named map[string]string) (Docs, error) {
	docs := Docs{}
	for _, key := range slices.Sorted(maps.Keys(named)) {
		table, column, _ := strings.Cut(key, ".")
		col := c.Column(table, column)
		switch {
		case col == nil:
			return nil, fmt.Errorf("json: no column %q in the schema", key)
		case !col.Type.JSON:
			return nil, fmt.Errorf("json: %s is %s, which is not a type for JSON", key, col.Type.DB)
		case ids[key] != "":
			return nil, fmt.Errorf("json: %s is a key with the type %s", key, ids[key])
		}
		i := strings.LastIndex(named[key], ".")
		if i < 1 || !token.IsIdentifier(named[key][i+1:]) || !token.IsExported(named[key][i+1:]) {
			return nil, fmt.Errorf("json: %q for %s is not an exported Go type with its import path, such as example.com/app/docmeta.Meta", named[key], key)
		}
		docs[key] = GoType{Import: named[key][:i], Name: named[key][i+1:]}
	}
	return docs, nil
}

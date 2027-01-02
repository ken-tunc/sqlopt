package sqlite

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/schema"
)

// SQLite says little about an FTS5 table: no types, not even which table its
// content is in. The rest is in the text of its CREATE VIRTUAL TABLE.

// setup makes the connections of the generated code know FTS5. The driver has it in
// a package of its own.
var setup = schema.Setup{
	Code: "// The schema uses FTS5, so every new SQLite connection of the program gets it.\n" +
		"func init() { sqlite3.AutoExtension(fts5.Register) }",
	Imports: []string{"github.com/ncruces/go-sqlite3", "github.com/ncruces/go-sqlite3/ext/fts5"},
}

// virtual is a CREATE VIRTUAL TABLE.
type virtual struct {
	module string
	args   [][]string // tokens
}

// virtualTable reads the text that sqlite_schema has, which always starts with
// CREATE VIRTUAL TABLE name USING module. Other tables have no module.
func virtualTable(ddl string) (v virtual) {
	toks := tokens(ddl)
	if !strings.EqualFold(toks[1], "virtual") {
		return v
	}
	v.module = unquote(toks[5])
	var arg []string
	for _, t := range toks[min(7, len(toks)):] {
		if t == "," || t == ")" { // no argument of FTS5 has parentheses outside quotes
			v.args = append(v.args, arg)
			arg = nil
			continue
		}
		arg = append(arg, t)
	}
	return v
}

// option returns the value of an option. FTS5 accepts the start of a name too, and
// takes the first of these that fits.
func (v virtual) option(name string) (value string, ok bool) {
	for _, a := range v.args {
		if len(a) < 3 { // a column, maybe UNINDEXED
			continue
		}
		for _, known := range []string{"content", "contentless_delete", "contentless_unindexed", "content_rowid"} {
			if strings.HasPrefix(known, strings.ToLower(a[0])) {
				if known == name {
					value, ok = unquote(a[2]), true
				}
				break
			}
		}
	}
	return value, ok
}

// unindexed returns the columns that FTS5 only stores.
func (v virtual) unindexed() (names []string) {
	for _, a := range v.args {
		if len(a) == 2 { // FTS5 knows no other word after the name
			names = append(names, unquote(a[0]))
		}
	}
	return names
}

// fullText completes the FTS5 tables in the catalog. tables are their names, kinds
// and texts. The other tables and views must be complete.
func (s *session) fullText(tables [][]string) error {
	for _, t := range tables {
		if v := virtualTable(t[2]); v.module == "fts5" {
			s.cat.Setup = setup
			if err := s.searchable(s.cat.Table(strings.ToLower(t[0])), v); err != nil {
				return fmt.Errorf("virtual %s: %w", t[0], err)
			}
		}
	}
	for _, t := range tables {
		// An fts5vocab table shows the words of an FTS5 table.
		if v := virtualTable(t[2]); v.module == "fts5vocab" {
			s.cat.Table(strings.ToLower(t[0])).Reads = []string{unquote(v.args[len(v.args)-2][0])}
		}
	}
	// SQLite does not tell what is behind these tables, also not for a view on them.
	for i := range s.cat.Tables {
		t := &s.cat.Tables[i]
		for k := 0; k < len(t.Reads); k++ {
			if behind := s.cat.Table(t.Reads[k]); behind != nil {
				for _, r := range behind.Reads {
					if !slices.Contains(t.Reads, r) {
						t.Reads = append(t.Reads, r)
					}
				}
			}
		}
		slices.Sort(t.Reads)
	}
	// The views on these tables were read before their columns had types. Nothing
	// changes for a table.
	for _, t := range tables {
		if !s.mixed[strings.ToLower(t[0])] {
			if err := s.viewTypes(t[0]); err != nil {
				return err
			}
		}
	}
	return nil
}

// searchable completes one FTS5 table.
func (s *session) searchable(t *schema.Table, v virtual) error {
	t.Command = t.Name
	t.Numbered = "rowid"
	t.Hidden = []schema.Column{
		{Table: t.Name, Name: "rowid", Type: s.TypeNamed("integer"), NotNull: true},
		{Table: t.Name, Name: "rank", Type: s.TypeNamed("real")},
	}
	name, _ := v.option("content")
	if name == "" { // the text is in the FTS5 table itself, or nowhere
		// A value that is not indexed stays as it is, of any type.
		unindexed := v.unindexed()
		for i := range t.Columns {
			if c := &t.Columns[i]; !slices.Contains(unindexed, c.Name) {
				c.Type = s.TypeNamed("text")
			}
		}
		return nil
	}
	content := s.cat.Table(name)
	if content == nil {
		return fmt.Errorf("content: no table %s in the schema", name)
	}
	t.Content = name
	t.Reads = []string{name}
	for i := range t.Columns {
		c := &t.Columns[i]
		from := s.cat.Column(name, c.Name)
		if from == nil {
			return fmt.Errorf("content: no column %s.%s in the schema", name, c.Name)
		}
		c.Type = from.Type
	}
	key, ok := v.option("content_rowid")
	if !ok || slices.Contains([]string{"rowid", "_rowid_", "oid"}, key) && s.cat.Column(name, key) == nil {
		key = content.Numbered
	} else if s.cat.Column(name, key) == nil {
		return fmt.Errorf("content_rowid: no column %s.%s in the schema", name, key)
	}
	// Another column need not be unique, and then says nothing about the row.
	if key != "" && key == content.Numbered {
		t.ForeignKeys = []schema.ForeignKey{{Columns: []string{"rowid"}, Table: name, Refs: []string{key}}}
	}
	return nil
}

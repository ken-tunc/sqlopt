package sqlite

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// SQLite has no type for dates and times. A TEXT column has them if a constraint
// makes SQLite reject everything else:
//
//	CHECK (updated_at IS strftime('%Y-%m-%d %H:%M:%f', updated_at))

var token = regexp.MustCompile(`(?s)--[^\n]*|/\*.*?(?:\*/|$)|'(?:[^']|'')*'|"(?:[^"]|"")*"|\x60(?:[^\x60]|\x60\x60)*\x60|\[[^\]]*\]|[\pL\pN_$]+|==|\S`)

// tokens splits SQL. It leaves out the comments.
func tokens(ddl string) (toks []string) {
	for _, t := range token.FindAllString(ddl, len(ddl)) {
		if !strings.HasPrefix(t, "--") && !strings.HasPrefix(t, "/*") {
			toks = append(toks, t)
		}
	}
	return toks
}

// timeFormats finds these constraints in a CREATE TABLE. It returns the formats
// by column.
func timeFormats(ddl string) (map[string]string, error) {
	toks := tokens(ddl)
	out := map[string]string{}
	for i := range len(toks) - 11 { // at least one more parenthesis follows
		t := toks[i : i+11] // CHECK ( a IS strftime ( '...' , a ) )
		column := unquote(t[2])
		if !strings.EqualFold(strings.Join(append([]string{t[0], t[1], t[4], t[5], t[7]}, t[9:]...), " "), "CHECK ( strftime ( , ) )") || unquote(t[8]) != column {
			continue
		}
		k := slices.IndexFunc(query.TimeFormats, func(f query.TimeFormat) bool { return t[6] == "'"+f.SQL+"'" })
		switch {
		case k < 0:
		case t[3] == "=" || t[3] == "==":
			return nil, fmt.Errorf("column %s: write IS instead of %s in CHECK (%[1]s %[2]s strftime(...)); text that is no time gives NULL, which a CHECK accepts", column, t[3])
		case strings.EqualFold(t[3], "is"):
			out[column] = query.TimeFormats[k].SQL
		}
	}
	return out, nil
}

// unquote returns the name that a token stands for, in small letters.
func unquote(t string) string {
	switch q := t[:1]; q {
	case `"`, "`", "'": // SQLite reads a name in 'k' too
		t = strings.ReplaceAll(t[1:len(t)-1], q+q, q)
	case "[":
		t = t[1 : len(t)-1]
	}
	return strings.ToLower(t)
}

// instead says how to declare a column whose type is not supported. NAME stands for it.
var instead = map[string]string{
	"date":      "declare it as TEXT CHECK (NAME IS strftime('%Y-%m-%d', NAME)) to get a time.Time",
	"datetime":  asTime,
	"timestamp": asTime,
	"numeric":   exact,
	"decimal":   exact,
}

const (
	asTime = "declare it as TEXT CHECK (NAME IS strftime('%Y-%m-%d %H:%M:%f', NAME)) to get a time.Time"
	exact  = "SQLite would store a float and lose digits; declare it as INTEGER and count in the smallest unit, such as cents, or as TEXT if SQL does not sort by it or calculate with it"
)

// columnType returns the type of a column. format is that of its times, if a
// constraint says that it has any.
func (s *session) columnType(name, declared, format, value string) (schema.Type, error) {
	t := s.TypeNamed(declared)
	t.Hint = strings.ReplaceAll(instead[length.ReplaceAllString(declared, "")], "NAME", name)
	if format == "" || declared != "text" { // the driver changes values in columns of some other types
		return t, nil
	}
	ok, err := s.rows(fmt.Sprintf("SELECT (%s) IS strftime('%s', (%[1]s))", value, format))
	if err != nil {
		return t, fmt.Errorf("column %s: cannot check DEFAULT %s: %w", name, value, err)
	}
	if ok[0][0] != "1" {
		return t, fmt.Errorf("column %s: DEFAULT %s does not have the format of its CHECK, so every INSERT that relies on it would fail; write DEFAULT (strftime('%s', 'now'))", name, value, format)
	}
	return schema.Type{DB: declared, Go: "time.Time", Time: format}, nil
}

// viewTypes gives the columns of a view the types of the columns behind them,
// because a view does not show the constraints.
func (s *session) viewTypes(view string) error {
	st, _, err := s.prepare("SELECT * FROM main." + quote(view))
	if err != nil {
		return err
	}
	t := s.cat.Table(strings.ToLower(view))
	for i := range t.Columns {
		if from := s.cat.Column(strings.ToLower(st.ColumnTableName(i)), strings.ToLower(st.ColumnOriginName(i))); from != nil {
			t.Columns[i].Type = from.Type
		}
	}
	return st.Close()
}

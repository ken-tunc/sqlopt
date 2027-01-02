// Package sqlite connects sqlopt to SQLite. It depends on ncruces/go-sqlite3
// only, which needs no C compiler.
package sqlite

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/fts5"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// Dialect is SQLite. The scratch database is in memory.
type Dialect struct{}

// Lex implements check.Dialect.
func (Dialect) Lex() query.LexOptions {
	return query.LexOptions{Backticks: true, Brackets: true, QuestionParams: true, FoldQuoted: true, BareColumns: true}
}

// Placeholder implements check.Dialect.
func (Dialect) Placeholder() string { return "?" }

// Driver implements check.Dialect.
func (Dialect) Driver() (name, pkg, module string) {
	return "sqlite3", "github.com/ncruces/go-sqlite3/driver", "github.com/ncruces/go-sqlite3"
}

// ReuseStatements implements check.Dialect.
func (Dialect) ReuseStatements() bool { return true }

// TxOptions implements check.Dialect. The transactions of SQLite are always
// serializable. What can be chosen is when they lock the database, so the names
// are those of SQLite.
func (Dialect) TxOptions() []check.TxOption {
	return []check.TxOption{
		{Name: "ReadOnly", Value: "ReadOnly: true", Doc: `ReadOnly makes the database refuse every write. Alone, it takes no lock before
the first query, and never the one for writing.`},
		{Name: "Immediate", Value: "Isolation: sql.LevelSerializable", Doc: `Immediate takes the lock for writing at the start, so that no other
transaction can write until the end. It is the default, unless the DSN sets
_txlock or the transaction is ReadOnly.`},
		{Name: "Exclusive", Value: "Isolation: sql.LevelLinearizable", Doc: `Exclusive also keeps others from reading. In WAL mode it is the same as
Immediate.`},
	}
}

type session struct {
	conn *sqlite3.Conn
	cat  *schema.Catalog
	// views has the names of all views. mixed are those whose rows come from
	// both sides of a UNION or the like, or from VALUES, directly or through another view.
	views, mixed map[string]bool
	// shadow are the tables in which a virtual table keeps its data.
	shadow map[string]bool
}

// Open creates a scratch database with the schema.
func (Dialect) Open(ctx context.Context, ddl string) (check.Session, error) {
	conn, err := sqlite3.OpenContext(ctx, ":memory:")
	if err != nil {
		return nil, err
	}
	s := &session{conn: conn, cat: &schema.Catalog{}, views: map[string]bool{}, mixed: map[string]bool{}, shadow: map[string]bool{}}
	if err := errors.Join(fts5.Register(conn), s.load(ddl)); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return s, nil
}

func (s *session) Close() error { return s.conn.Close() }

func (s *session) Catalog() *schema.Catalog { return s.cat }

// access is a table that a statement uses.
type access struct {
	table, column string
	view          string // view, trigger or CTE that uses it, if the statement does not do so itself
	read, insert  bool
}

// prepare compiles one statement and reports what it uses. Names are in small
// letters, because SQLite ignores their case.
func (s *session) prepare(sql string) (st *sqlite3.Stmt, used []access, err error) {
	// A virtual table reads its own data when it is used for the first time after
	// a change of the schema. Let it do that here, where nobody takes it for a use
	// by the statement.
	if st, _, err := s.conn.Prepare(sql); err != nil {
		return nil, nil, err
	} else if err := st.Close(); err != nil {
		return nil, nil, err
	}
	err = s.conn.SetAuthorizer(func(action sqlite3.AuthorizerActionCode, table, column, _, view string) sqlite3.AuthorizerReturnCode {
		switch action {
		case sqlite3.AUTH_READ, sqlite3.AUTH_INSERT, sqlite3.AUTH_UPDATE, sqlite3.AUTH_DELETE:
			used = append(used, access{strings.ToLower(table), strings.ToLower(column), strings.ToLower(view), action == sqlite3.AUTH_READ, action == sqlite3.AUTH_INSERT})
		}
		return sqlite3.AUTH_OK
	})
	if err != nil {
		return nil, nil, err
	}
	st, tail, err := s.conn.Prepare(sql)
	if err := errors.Join(err, s.conn.SetAuthorizer(nil)); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(tail) != "" {
		return nil, nil, errors.Join(fmt.Errorf("one statement expected, but %q follows", tail), st.Close())
	}
	for _, a := range used {
		if s.shadow[a.table] {
			return nil, nil, errors.Join(fmt.Errorf("%s holds the data of a virtual table; use that table instead", a.table), st.Close())
		}
	}
	return st, used, nil
}

// viewsIn returns the views that a statement uses, directly or not.
func (s *session) viewsIn(used []access) (out []string) {
	for _, a := range used {
		for _, name := range []string{a.table, a.view} {
			if s.views[name] {
				out = append(out, name)
			}
		}
	}
	return out
}

// Describe compiles the statement. SQLite knows the types of columns only;
// those of values and expressions stay empty.
func (s *session) Describe(_ context.Context, sql string) (*check.Desc, error) {
	st, used, err := s.prepare(sql)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	if err := s.searches(sql); err != nil {
		return nil, err
	}
	for _, a := range used {
		if t := s.cat.Table(a.table); a.insert && a.view == "" && t != nil && t.Command != "" && st.ColumnCount() > 0 {
			return nil, fmt.Errorf("INSERT INTO %s cannot have RETURNING: SQLite returns -1 as the rowid of an FTS5 table", a.table)
		}
	}
	views := s.viewsIn(used)
	mixed := slices.ContainsFunc(views, func(v string) bool { return s.mixed[v] })
	d := &check.Desc{Params: make([]schema.Type, st.BindCount())}
	for i := range st.ColumnCount() {
		c := schema.Column{Name: st.ColumnName(i)}
		table, column := strings.ToLower(st.ColumnTableName(i)), strings.ToLower(st.ColumnOriginName(i))
		if origin := s.cat.Column(table, column); origin != nil && !mixed {
			c.Table, c.Type = table, origin.Type
			// The table is the one behind a view. An outer join in the view can
			// make its columns NULL.
			c.NotNull = origin.NotNull && len(views) == 0
			if strings.EqualFold(c.Name, column) {
				c.Name = column
			} else {
				c.From = column
			}
		}
		d.Columns = append(d.Columns, c)
	}
	return d, nil
}

var matches = regexp.MustCompile(`(?i)\bmatch\b`)

// searches makes sure that a full-text index answers every MATCH. SQLite prepares
// others too, but they fail when they run.
func (s *session) searches(sql string) error {
	if !matches.MatchString(sql) {
		return nil
	}
	program, err := s.Canonical(context.Background(), sql, nil)
	if strings.Contains(program, `"match(2)"`) {
		err = errors.New("no full-text index can answer this MATCH: it needs an FTS5 table, and cannot be below OR or NOT, or in the WHERE of a LEFT JOIN with that table; write id IN (SELECT rowid FROM ... WHERE ... MATCH ...)")
	}
	return err
}

// Canonical returns the program that SQLite runs for the statement.
func (s *session) Canonical(_ context.Context, sql string, _ []schema.Type) (string, error) {
	st, _, err := s.prepare("EXPLAIN " + sql)
	if err != nil {
		return "", err
	}
	defer st.Close()
	var b strings.Builder
	for st.Step() {
		if st.ColumnText(1) == "Explain" {
			continue // a comment on the plan, which does nothing and can have random numbers
		}
		for i := range st.ColumnCount() {
			fmt.Fprintf(&b, "%q ", st.ColumnText(i))
		}
	}
	return b.String(), st.Err()
}

// Tables implements check.Session.
func (s *session) Tables(_ context.Context, sql string, _ []schema.Type) ([]string, error) {
	st, used, err := s.prepare(sql)
	if err != nil {
		return nil, err
	}
	views := s.viewsIn(used)
	var behind []string
	for _, v := range views {
		behind = append(behind, s.cat.Table(v).Reads...)
	}
	// A view behind another one is not a use of its own. Direct uses are added
	// below.
	out := slices.DeleteFunc(views, func(v string) bool { return slices.Contains(behind, v) })
	for _, a := range used {
		// What a CTE uses is part of the statement, unless the CTE is in a view or trigger.
		direct := a.view == "" || definesCTE(sql, a.view)
		// Counting the rows of a view looks like a use of the table behind it.
		if direct && !(a.read && a.column == "" && slices.Contains(behind, a.table)) {
			out = append(out, a.table)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), st.Close()
}

// definesCTE reports whether sql has a CTE called name, which is in small letters:
// name AS (...) or name (columns) AS (...). Another use of the word, such as
// a column that is called like a trigger, does not count, and neither does
// a window: WINDOW name AS (ORDER BY ...).
func definesCTE(sql, name string) bool {
	const columns = `\((?:[^()"'\x60\[]|"[^"]*"|'[^']*'|\x60[^\x60]*\x60|\[[^\]]*\])*\)\s*`
	quoted := func(open, end string) string {
		return regexp.QuoteMeta(open + strings.ReplaceAll(name, end, end+end) + end)
	}
	def := regexp.MustCompile(`(?s)(?:(?:^|[^\pL\pN_$])` + regexp.QuoteMeta(name) + `(?:\s+|\s*` + columns + `)` +
		`|(?:` + quoted(`"`, `"`) + "|" + quoted("`", "`") + `|` + regexp.QuoteMeta("["+name+"]") + `)\s*(?:` + columns + `)?)` +
		`as\s*(?:not\s+)?(?:materialized\s*)?\(\s*(?:select|with|values)(?:$|[^\pL\pN_$])`)
	return def.MatchString(strings.ToLower(sql))
}

// ---- schema ----

// goTypes are the declared types that are supported. SQLite has no type for
// dates; see timeFormats. NUMERIC and DECIMAL are floats, which lose digits.
var goTypes = map[string]string{
	"integer": "int64", "int": "int64", "bigint": "int64", "smallint": "int64", "tinyint": "int64",
	"text": "string", "varchar": "string", "char": "string",
	"real": "float64", "double": "float64", "double precision": "float64", "float": "float64",
	"blob":    "[]byte",
	"boolean": "bool", "bool": "bool",
}

var length = regexp.MustCompile(`\s*\([\d\s,]*\)$`)

// TypeNamed implements check.Untyped.
func (s *session) TypeNamed(name string) schema.Type {
	// The JSON functions of SQLite work on text.
	return schema.Type{DB: name, Go: goTypes[length.ReplaceAllString(strings.ToLower(name), "")], JSON: strings.EqualFold(name, "text")}
}

// rows runs a query for its text columns. Names keep their case: SQLite ignores
// that of ASCII letters only.
func (s *session) rows(sql string, args ...string) (out [][]string, err error) {
	st, _, err := s.conn.Prepare(sql)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	for i, a := range args {
		if err := st.BindText(i+1, a); err != nil {
			return nil, err
		}
	}
	for st.Step() {
		row := make([]string, st.ColumnCount())
		for i := range row {
			row[i] = st.ColumnText(i)
		}
		out = append(out, row)
	}
	return out, st.Err()
}

func (s *session) load(ddl string) error {
	// Text in double quotes is a name. Without this, a typo in a name would
	// silently become a string.
	for _, op := range []sqlite3.DBConfig{sqlite3.DBCONFIG_DQS_DML, sqlite3.DBCONFIG_DQS_DDL} {
		if _, err := s.conn.Config(op, false); err != nil {
			return err
		}
	}
	if err := s.conn.Exec(ddl); err != nil {
		return err
	}
	// Checking a foreign key would look like a use of the other table.
	if err := s.conn.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	// readersOf changes the schema and rolls back, which the schema can forbid.
	if err := s.conn.Exec("PRAGMA query_only = OFF; PRAGMA journal_mode = MEMORY"); err != nil {
		return err
	}
	shadow, err := s.rows(`SELECT lower(name) FROM pragma_table_list WHERE schema = 'main' AND type = 'shadow'`)
	if err != nil {
		return err
	}
	for _, t := range shadow {
		s.shadow[t[0]] = true
	}
	functions, err := s.rows(`SELECT lower(name) FROM pragma_function_list WHERE type <> 's'`)
	if err != nil {
		return err
	}
	s.cat.Aggregates = map[string]bool{}
	for _, f := range functions {
		s.cat.Aggregates[f[0]] = true
	}
	tables, err := s.rows(`SELECT l.name, l.type, coalesce(m.sql, '') FROM pragma_table_list l JOIN sqlite_schema m ON m.name = l.name AND m.type IN ('table', 'view')
		WHERE l.schema = 'main' AND l.type IN ('table', 'view', 'virtual') AND l.name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY lower(l.name)`)
	if err != nil {
		return err
	}
	for _, t := range tables {
		if err := s.loadTable(t[0], t[1] == "view", t[2]); err != nil {
			return fmt.Errorf("%s %s: %w", t[1], t[0], err)
		}
	}
	for _, t := range tables {
		if t[1] == "view" {
			if err := s.viewTypes(t[0]); err != nil {
				return err
			}
			if err := s.readersOf(t[0], tables); err != nil {
				return err
			}
		}
	}
	for _, t := range s.cat.Tables {
		for _, fk := range t.ForeignKeys {
			for i := range fk.Refs { // REFERENCES docs means its primary key
				if to := s.cat.Table(fk.Table); fk.Refs[i] == "" && to != nil && i < len(to.PrimaryKey) {
					fk.Refs[i] = to.PrimaryKey[i]
				}
			}
		}
	}
	for _, t := range tables {
		s.cat.Table(strings.ToLower(t[0])).Replaces = replaces.MatchString(t[2])
		s.mixed[strings.ToLower(t[0])] = t[1] == "view" && combines.MatchString(t[2])
	}
	for _, t := range s.cat.Tables {
		s.mixed[t.Name] = s.mixed[t.Name] || slices.ContainsFunc(t.Reads, func(r string) bool { return s.mixed[r] })
		if s.mixed[t.Name] {
			for i := range t.Columns {
				t.Columns[i].Type = schema.Type{}
			}
		}
	}
	return s.fullText(tables)
}

var (
	combines = regexp.MustCompile(`(?i)\b(union|intersect|except|values)\b`)
	// UNIQUE ON CONFLICT REPLACE turns every INSERT into INSERT OR REPLACE.
	replaces = regexp.MustCompile(`(?is)\bconflict(\s|/\*.*?\*/|--[^\n]*\n)*replace\b`)
)

func (s *session) loadTable(original string, view bool, ddl string) error {
	name := strings.ToLower(original)
	if s.cat.Table(name) != nil {
		return fmt.Errorf("two tables are called %s; sqlopt ignores the case of all letters", name)
	}
	t := schema.Table{Name: name, View: view}
	s.views[name] = view
	// A primary key of one INTEGER column is the row number, which is never
	// NULL, unless SQLite made an index for it. Other primary keys allow NULL.
	cols, err := s.rows(`SELECT c.name, c.type, c."notnull", c.pk, NOT EXISTS (SELECT 1 FROM pragma_index_list(?1) i WHERE i.origin = 'pk'), coalesce(c.dflt_value, 'NULL')
		FROM pragma_table_xinfo(?1) c WHERE c.hidden <> 1 ORDER BY c.cid`, original)
	if err != nil {
		return err
	}
	formats := map[string]string{}
	if !view {
		if formats, err = timeFormats(ddl); err != nil {
			return err
		}
	}
	keys := map[string]string{}
	for _, c := range cols {
		c[0], c[1] = strings.ToLower(c[0]), strings.ToLower(c[1])
		typ, err := s.columnType(c[0], c[1], formats[c[0]], c[5])
		if err != nil {
			return err
		}
		row := c[3] != "0" && c[4] == "1"
		t.Columns = append(t.Columns, schema.Column{Table: name, Name: c[0], Type: typ, NotNull: c[2] == "1" || row})
		if row {
			t.Numbered = c[0]
		}
		if c[3] != "0" {
			keys[c[3]] = c[0]
		}
	}
	for i := 1; i <= len(keys); i++ {
		t.PrimaryKey = append(t.PrimaryKey, keys[fmt.Sprint(i)])
	}
	refs, err := s.rows(`SELECT id, "table", "from", coalesce("to", '') FROM pragma_foreign_key_list(?1) ORDER BY id, seq`, original)
	if err != nil {
		return err
	}
	last := ""
	for _, r := range refs {
		r[1], r[2], r[3] = strings.ToLower(r[1]), strings.ToLower(r[2]), strings.ToLower(r[3])
		if r[0] != last {
			t.ForeignKeys = append(t.ForeignKeys, schema.ForeignKey{Table: r[1]})
			last = r[0]
		}
		fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
		fk.Columns, fk.Refs = append(fk.Columns, r[2]), append(fk.Refs, r[3])
	}
	if view {
		if t.Reads, err = s.behind(original); err != nil {
			return err
		}
	}
	s.cat.Tables = append(s.cat.Tables, t)
	return nil
}

// readersOf adds a view to what the other views read. SQLite does not name every
// view behind another one, but those that read this one break when it reads
// itself. Without the view, json_each and the like would mean the built-in one.
func (s *session) readersOf(view string, tables [][]string) error {
	in := "main." + quote(view) // a temporary table can have the same name
	if err := s.conn.Exec("SAVEPOINT sqlopt; DROP VIEW " + in + "; CREATE VIEW " + in + " AS SELECT * FROM " + in); err != nil {
		return err
	}
	name := strings.ToLower(view)
	for _, other := range tables {
		t := s.cat.Table(strings.ToLower(other[0]))
		if t.Name == name || slices.Contains(t.Reads, name) {
			continue
		}
		st, _, err := s.prepare("SELECT * FROM main." + quote(other[0]))
		if err != nil {
			t.Reads = append(t.Reads, name) // fullText sorts them
		} else if err := st.Close(); err != nil {
			return err
		}
	}
	return s.conn.Exec("ROLLBACK TO sqlopt; RELEASE sqlopt")
}

// quote writes a name so that SQLite reads it as one.
func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// behind finds the tables and views behind a view.
func (s *session) behind(name string) (out []string, err error) {
	st, used, err := s.prepare("SELECT * FROM " + quote(name))
	if err != nil {
		return nil, err
	}
	for _, a := range used {
		if a.table != strings.ToLower(name) {
			out = append(out, a.table)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), st.Close()
}

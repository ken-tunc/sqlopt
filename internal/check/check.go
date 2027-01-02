// Package check compares what package query made of a query with what the
// database makes of it, and finds the types.
package check

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// TxOption is a setting of a transaction that the database supports.
type TxOption struct {
	Name  string // Go constant
	Value string // fields of sql.TxOptions
	Doc   string // comment of the constant, which starts with its name
}

// Dialect is everything that differs between databases. Implementations live
// in their own modules, so that a user depends on one driver only.
type Dialect interface {
	Lex() query.LexOptions
	Placeholder() string
	// Driver is the database/sql driver name, the package that registers it
	// and the module it belongs to.
	Driver() (name, pkg, module string)
	// TxOptions returns what a transaction can be asked for.
	TxOptions() []TxOption
	// ReuseStatements reports whether the generated code must keep prepared
	// statements, because the driver does not.
	ReuseStatements() bool
	// Open creates an empty scratch database and applies the schema.
	Open(ctx context.Context, ddl string) (Session, error)
}

// Session is a scratch database.
type Session interface {
	Catalog() *schema.Catalog
	// Describe prepares and plans a statement without running it.
	Describe(ctx context.Context, sql string) (*Desc, error)
	// Canonical returns the database's own reading of a statement. If it is
	// equal for two statements, they are the same.
	Canonical(ctx context.Context, sql string, params []schema.Type) (string, error)
	// Tables lists the tables and views that a statement uses.
	Tables(ctx context.Context, sql string, params []schema.Type) ([]string, error)
	Close() error
}

// Untyped is a Session of a database that does not tell the types of values and
// expressions. They come from the text then.
type Untyped interface {
	Session
	// TypeNamed returns the type that a CAST to this SQL type gives.
	TypeNamed(name string) schema.Type
}

// Desc is a prepared statement. A type without a name is not known.
type Desc struct {
	Params  []schema.Type
	Columns []schema.Column
}

// Options say what to insist on.
type Options struct {
	Placeholder string
	Classes     schema.Classes // as in query.Options
	IDs         schema.IDs
	Docs        schema.Docs
	// Sampled queries may have too many combinations to check them all.
	Sampled []string
	// Unconnected accepts tables that nothing connects. It is for the random tests of
	// other rules, whose queries are rarely connected.
	Unconnected bool
}

// Result is a checked query with its types.
type Result struct {
	*query.Query
	Values   []Value // one for each of Query.Params
	Columns  []schema.Column
	Checked  int  // number of combinations tried
	Complete bool // that was all of them
}

// Value is the type of a parameter.
type Value struct {
	Type schema.Type
	ID   string        // Go type of the key, if it is one
	Null bool          // NULL may be passed
	Doc  schema.GoType // Go type of the document, if it is stored in a JSON column that has one
}

type checker struct {
	Options
	s    Session
	q    *query.Query
	file string
}

func (c *checker) fail(line int, f string, a ...any) error {
	return &query.Error{File: c.file, Line: line, Query: c.q.Name, Msg: fmt.Sprintf(f, a...)}
}

func (c *checker) has(table, column string) bool { return c.s.Catalog().Column(table, column) != nil }

// columns returns the names of the columns of a table, or nil if it does not exist.
func (c *checker) columns(table string) (names []string) {
	if t := c.s.Catalog().Table(table); t != nil {
		for _, col := range t.Columns {
			names = append(names, col.Name)
		}
	}
	return names
}

func (c *checker) timeFormat(table, column string) string {
	return c.s.Catalog().Column(table, column).Type.Time
}

// Query checks one query against the database.
func Query(ctx context.Context, s Session, file string, q *query.Query, o Options) (*Result, error) {
	c := &checker{Options: o, s: s, q: q, file: file}
	written := q.Written(o.Placeholder)
	desc, err := s.Describe(ctx, written)
	if err != nil {
		return nil, c.fail(q.Line, "the database rejects the query as written: %v", err)
	}
	if len(desc.Params) != len(q.Params) {
		return nil, c.fail(q.Line, "the database finds %d values, but sqlopt %d", len(desc.Params), len(q.Params))
	}
	plain := desc
	if u, ok := s.(Untyped); ok {
		if desc, err = c.infer(u, plain); err != nil {
			return nil, err
		}
	}
	if err := c.supported(desc); err != nil {
		return nil, err
	}
	if err := q.TimeComparisons(c.has, c.timeFormat, func(p int) string { return desc.Params[p].Time }); err != nil {
		return nil, err
	}
	if err := c.cuts(ctx, written, desc); err != nil {
		return nil, err
	}
	if err := c.tables(ctx, written, desc); err != nil {
		return nil, err
	}
	if err := q.Aggregates(s.Catalog().Aggregates, c.has); err != nil {
		return nil, err
	}
	if !o.Unconnected {
		if err := q.Connected(c.columns); err != nil {
			return nil, err
		}
	}
	r := &Result{Query: q, Columns: desc.Columns}
	if err := c.shapes(ctx, plain, r); err != nil {
		return nil, err
	}
	never := q.NeverNull(len(r.Columns))
	for i := range r.Columns {
		col := &r.Columns[i]
		col.NotNull = never[i] || col.NotNull && !q.MayBeNull(col.Table, c.has)
	}
	if r.Values, err = c.values(desc); err != nil {
		return nil, err
	}
	return r, c.tenant(r)
}

// infer finds the types that the database does not know.
func (c *checker) infer(s Untyped, d *Desc) (*Desc, error) {
	out := &Desc{Params: slices.Clone(d.Params), Columns: slices.Clone(d.Columns)}
	cat := s.Catalog()
	for p, uses := range c.q.Uses(c.has) {
		for _, u := range uses {
			var t schema.Type
			if u.Type != "" {
				t = s.TypeNamed(u.Type)
			} else if col := cat.Column(u.Table, u.Column); col != nil {
				t = col.Type
			}
			switch old := &out.Params[p]; {
			case t.DB == "":
			case old.DB == "":
				*old = t
			case old.Go != t.Go || old.Time != t.Time:
				return nil, c.fail(u.Line, ":%s is used as %s and as %s; use two values", c.q.Params[p], describe(*old), describe(t))
			}
		}
		if out.Params[p].DB == "" {
			return nil, c.fail(uses[0].Line, "cannot tell the type of :%s; write CAST(:%s AS TEXT), or another type", c.q.Params[p], c.q.Params[p])
		}
	}
	types := c.q.ResultTypes(len(d.Columns))
	combined := c.q.Combined()
	for i := range out.Columns {
		col := &out.Columns[i]
		if combined || col.Type.DB == "" {
			// The database names the column of one side of a UNION only.
			*col = schema.Column{Name: col.Name, Type: s.TypeNamed(types[i])}
		}
		if col.Type.DB == "" {
			return nil, c.fail(c.q.Line, "cannot tell the type of column %s; write CAST(... AS TEXT) AS name, or another type (inside CAST(... AS BOOLEAN), write a comparison)", col.Name)
		}
		if col.Table == "" && !plainName.MatchString(col.Name) {
			return nil, c.fail(c.q.Line, "column %s has no name; give it one with AS", col.Name)
		}
	}
	return out, nil
}

func describe(t schema.Type) string {
	if t.Time != "" {
		return fmt.Sprintf("a time in the format '%s'", t.Time)
	}
	return t.DB
}

var plainName = regexp.MustCompile(`^[\pL_][\pL\d_]*$`)

func (c *checker) supported(d *Desc) error {
	for i, p := range d.Params {
		if p.Go == "" {
			return c.fail(c.q.Line, ":%s has type %s, which is not supported; %s", c.q.Params[i], p.DB, cmp.Or(p.Hint, "cast it to another type"))
		}
	}
	for _, col := range d.Columns {
		if col.Type.Go == "" {
			return c.fail(c.q.Line, "column %s has type %s, which is not supported; %s", col.Name, col.Type.DB, cmp.Or(col.Type.Hint, "leave it out or cast it to another type"))
		}
	}
	if (c.q.Kind == "exec") != (len(d.Columns) == 0) {
		return c.fail(c.q.Line, "use :exec if, and only if, the query returns no columns")
	}
	return nil
}

// cuts lets the database confirm that every fragment ends where sqlopt thinks.
func (c *checker) cuts(ctx context.Context, written string, d *Desc) error {
	want, err := c.s.Canonical(ctx, written, d.Params)
	if err != nil {
		return c.fail(c.q.Line, "the database cannot show how it reads the query: %v", err)
	}
	got, err := c.s.Canonical(ctx, c.q.Explicit(c.Placeholder), d.Params)
	if err != nil {
		return c.fail(c.q.Line, "the database does not accept the fragments as sqlopt cuts them: %v", err)
	}
	if got != want {
		return c.fail(c.q.Line, "the database reads the fragments in another way than sqlopt\n  written: %s\n  cut:     %s", want, got)
	}
	// The rules rely on where conditions end, and on their ANDs and ORs.
	if got, err := c.s.Canonical(ctx, c.q.Grouped(c.Placeholder), d.Params); err != nil || got != want {
		return c.fail(c.q.Line, "the database reads the conditions in another way than sqlopt; put parentheses around their parts, and quotes around names like \"offset\"")
	}
	return nil
}

// setting returns the one that lists a table, if its rows belong to tenants.
func (c *checker) setting(table string) string {
	if c.Classes.Require[table] != "" {
		return "require"
	}
	if c.Classes.Through[table].Column != "" {
		return "through"
	}
	return ""
}

// invoker reports whether row-level security works behind a view as it does
// without it. The rights of its owner may not be limited, and a partition has
// policies of its own. They do not count if the view names the table above it.
func (c *checker) invoker(t *schema.Table) bool {
	return t.Invoker && !slices.ContainsFunc(t.Named, func(name string) bool {
		r := c.s.Catalog().Table(name)
		return r != nil && (r.View && !r.Invoker || r.Below && !c.Classes.Guarded[name])
	})
}

// tables makes sure that package query has seen every use of a listed table.
func (c *checker) tables(ctx context.Context, written string, d *Desc) error {
	used, err := c.s.Tables(ctx, written, d.Params)
	if err != nil {
		return c.fail(c.q.Line, "the database cannot list the tables of the query: %v", err)
	}
	seen := c.q.Tables()
	if _, ok := c.s.(Untyped); ok {
		// SQLite does not always tell which view it reads, so look at the names
		// in the text too. Elsewhere they could only add a CTE that is called
		// like a view.
		used = slices.Concat(used, slices.Sorted(maps.Keys(seen)))
	}
	for _, name := range used {
		var t schema.Table // stays empty for a CTE
		if known := c.s.Catalog().Table(name); known != nil {
			t = *known
		}
		if setting := c.setting(name); setting != "" {
			if !seen[name] {
				return c.fail(c.q.Line, "%s is used in a way that sqlopt cannot check (it is listed under %s)", name, setting)
			}
			if t.Replaces {
				return c.fail(c.q.Line, "%s has ON CONFLICT REPLACE in the schema, which can delete rows of others (it is listed under %s); remove it there", name, setting)
			}
			columns, inserts := c.q.Inserts(name)
			if slices.Contains(columns, t.Command) {
				return c.fail(c.q.Line, "an INSERT into %s.%[1]s is an order to the index, which is that of all tenants (%[1]s is listed under %s); give it in a migration or a trigger", name, setting)
			}
			if (inserts || c.q.Changes(name, "rowid", "_rowid_", "oid")) && t.Content != "" && setting == "require" {
				return c.fail(c.q.Line, "a new row or rowid of %s could be about a row of %s of another tenant; write only %[2]s, and let triggers keep the index up to date", name, t.Content)
			}
			continue
		}
		if c.Classes.Guarded[name] {
			continue
		}
		for _, r := range t.Reads {
			if setting := c.setting(r); setting != "" {
				return c.fail(c.q.Line, "%s shows rows of %s, which is listed under %s; list %s under require", name, r, setting, name)
			}
			if c.Classes.Guarded[r] && !c.invoker(&t) {
				return c.fail(c.q.Line, "%s shows rows of %s without its row-level security; a view needs security_invoker = true, a partition its own policies", name, r)
			}
		}
	}
	return nil
}

// tenant checks that the value which names the tenant has the type of the columns
// under require, which all have the same one.
func (c *checker) tenant(r *Result) error {
	p := r.Tenant()
	if p < 0 {
		return nil
	}
	for _, table := range slices.Sorted(maps.Keys(c.Classes.Require)) {
		col := c.s.Catalog().Column(table, c.Classes.Require[table])
		if got := r.Values[p].Type; col != nil && (got.Go != col.Type.Go || got.Array) {
			return c.fail(c.q.Line, ":%s is the tenant, but it is %s here, and %s.%s is %s; write CAST(:%s AS %s)", r.Params[p], got.DB, table, col.Name, col.Type.DB, r.Params[p], col.Type.DB)
		}
	}
	return nil
}

func (c *checker) values(d *Desc) ([]Value, error) {
	cat := c.s.Catalog()
	out := make([]Value, len(d.Params))
	var none schema.GoType
	for p, uses := range c.q.Uses(c.has) {
		v := Value{Type: d.Params[p], Null: true}
		for _, u := range uses {
			col := cat.Column(u.Table, u.Column)
			v.Null = v.Null && u.Stored && col != nil && !col.NotNull
			// A cast to text, as in :v::text::jsonb, does not change what is stored.
			if col != nil && u.Stored && (col.Type.Go == v.Type.Go || v.Type.DB == "text") {
				doc := c.Docs[schema.Key(u.Table, u.Column)]
				if v.Doc != none && doc != none && v.Doc != doc {
					return nil, c.fail(u.Line, ":%s is stored as %s and as %s; use two values", c.q.Params[p], v.Doc, doc)
				}
				if doc != none {
					v.Doc = doc
				}
			}
			if col == nil || u.List != v.Type.Array || col.Type.Go != v.Type.Go {
				continue
			}
			id := c.IDs[schema.Key(u.Table, u.Column)]
			if v.ID != "" && id != "" && v.ID != id {
				return nil, c.fail(u.Line, ":%s is used as %s and as %s; use two values", c.q.Params[p], v.ID, id)
			}
			if id != "" {
				v.ID = id
			}
		}
		if v.ID != "" && v.Doc != none {
			return nil, c.fail(uses[0].Line, ":%s is used as %s and as %s; use two values", c.q.Params[p], v.ID, v.Doc)
		}
		out[p] = v
	}
	return out, nil
}

// MaxShapes limits how many combinations of one query are checked.
const MaxShapes = 4096

// shapes tries the combinations of fragments.
func (c *checker) shapes(ctx context.Context, d *Desc, r *Result) error {
	q := c.q.Template(c.Placeholder)
	sets, complete := every(q, MaxShapes)
	if !complete {
		if !slices.Contains(c.Sampled, c.q.Name) {
			return c.fail(c.q.Line, "more than %d combinations of fragments, too many to check them all; split the query, or list it under \"sampled\" to check pairs only", MaxShapes)
		}
		sets = pairs(q)
	}
	r.Complete = complete
	for _, s := range withSort(q, sets) {
		r.Checked++
		if err := c.shape(ctx, q, s, d); err != nil {
			return err
		}
	}
	return nil
}

func (c *checker) shape(ctx context.Context, q *rt.Query, s shape, want *Desc) error {
	text, params, err := rt.Render(q, s.on, s.order)
	if errors.Is(err, rt.ErrNothingToSet) {
		return nil // the same error at run time, before the database is asked
	}
	if err != nil {
		return c.fail(c.q.Line, "%v", err)
	}
	got, err := c.s.Describe(ctx, text)
	if err != nil {
		return c.fail(c.q.Line, "invalid with %s: %v\n  %s", s.describe(q), err, text)
	}
	for i, p := range params {
		if got.Params[i] != want.Params[p] {
			return c.fail(c.q.Line, ":%s is %s in the whole query but %s with %s; add a cast",
				c.q.Params[p], want.Params[p].DB, got.Params[i].DB, s.describe(q))
		}
	}
	if !slices.Equal(got.Columns, want.Columns) {
		return c.fail(c.q.Line, "the result columns change with %s", s.describe(q))
	}
	return nil
}

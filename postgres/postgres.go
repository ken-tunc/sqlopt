// Package postgres connects sqlopt to PostgreSQL. It depends on pgx only.
package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// Dialect is PostgreSQL. DSN names a server on which it may create databases.
type Dialect struct{ DSN string }

// Lex implements check.Dialect.
func (Dialect) Lex() query.LexOptions {
	return query.LexOptions{DollarQuotes: true, EStrings: true, NestedComments: true}
}

// Placeholder implements check.Dialect.
func (Dialect) Placeholder() string { return "$" }

// Driver implements check.Dialect.
func (Dialect) Driver() (name, pkg, module string) {
	return "pgx", "github.com/jackc/pgx/v5/stdlib", "github.com/jackc/pgx"
}

// ReuseStatements implements check.Dialect. pgx keeps them itself.
func (Dialect) ReuseStatements() bool { return false }

// TxOptions implements check.Dialect. READ UNCOMMITTED is left out: PostgreSQL
// accepts it, but runs READ COMMITTED.
func (Dialect) TxOptions() []check.TxOption {
	return []check.TxOption{
		{Name: "ReadOnly", Value: "ReadOnly: true", Doc: "ReadOnly makes the database refuse to change rows."},
		{Name: "ReadCommitted", Value: "Isolation: sql.LevelReadCommitted", Doc: `ReadCommitted lets every query see what was committed before that query
started. It is the default, unless the database is configured otherwise.`},
		{Name: "RepeatableRead", Value: "Isolation: sql.LevelRepeatableRead", Doc: `RepeatableRead lets all queries see the same state of the database. Changing
a row that another transaction has changed since is an error with SQLSTATE
40001; run the whole transaction again.`},
		{Name: "Serializable", Value: "Isolation: sql.LevelSerializable", Doc: `Serializable gives the result of running transactions one after the other, as
long as all of them use it. If that fails, any query or the commit returns an
error with SQLSTATE 40001; run the whole transaction again. Do not use what was
read before DB.Tx has returned nil.`},
	}
}

type session struct {
	admin, conn *pgx.Conn
	name        string // of the scratch database
	cat         *schema.Catalog
	types       map[uint32]schema.Type
	bases       map[uint32]uint32           // type OID of a domain -> of the type below it
	columns     map[[2]uint32]schema.Column // by table OID and column number
}

// Open creates a scratch database with the schema.
func (d Dialect) Open(ctx context.Context, ddl string) (check.Session, error) {
	if d.DSN == "" {
		return nil, errors.New("SQLOPT_DSN is not set; it names a PostgreSQL server where databases can be created")
	}
	cfg, err := pgx.ParseConfig(d.DSN)
	if err != nil {
		return nil, err
	}
	admin, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	name := "sqlopt_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0"); err != nil {
		return nil, errors.Join(err, admin.Close(ctx))
	}
	s := &session{admin: admin, name: name}
	cfg.Database = name
	if s.conn, err = pgx.ConnectConfig(ctx, cfg); err == nil {
		err = s.load(ctx, ddl)
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func (s *session) Close() error {
	ctx := context.Background() // clean up even after a cancelled run
	if s.conn != nil {
		s.conn.Close(ctx)
	}
	_, err := s.admin.Exec(ctx, "DROP DATABASE "+s.name)
	return errors.Join(err, s.admin.Close(ctx))
}

func (s *session) Catalog() *schema.Catalog { return s.cat }

// Describe prepares the statement and plans it. Some errors are only found by
// the planner, such as ON CONFLICT without a matching unique index.
func (s *session) Describe(ctx context.Context, sql string) (*check.Desc, error) {
	const name = "sqlopt_statement"
	st, err := s.conn.PgConn().Prepare(ctx, name, sql, nil)
	if err != nil {
		return nil, err
	}
	// A domain may forbid the NULLs below, so plan with the types below domains.
	plain := slices.Clone(st.ParamOIDs)
	for i := range plain {
		for s.bases[plain[i]] != 0 {
			plain[i] = s.bases[plain[i]]
		}
	}
	if !slices.Equal(plain, st.ParamOIDs) {
		if err := s.conn.PgConn().Deallocate(ctx, name); err != nil {
			return nil, err
		}
		if _, err := s.conn.PgConn().Prepare(ctx, name, sql, plain); err != nil {
			// f(anyelement, anyelement) insists on the domain. Then NULL has to do.
			if _, err := s.conn.PgConn().Prepare(ctx, name, sql, nil); err != nil {
				return nil, err
			}
		}
	}
	args := ""
	if n := len(st.ParamOIDs); n > 0 {
		args = "(NULL" + strings.Repeat(", NULL", n-1) + ")"
	}
	_, err = s.conn.PgConn().Exec(ctx, "EXPLAIN EXECUTE "+name+args).ReadAll()
	if err := errors.Join(err, s.conn.PgConn().Deallocate(ctx, name)); err != nil {
		return nil, err
	}
	d := &check.Desc{}
	for _, o := range st.ParamOIDs {
		d.Params = append(d.Params, s.types[o])
	}
	for _, f := range st.Fields {
		origin := s.columns[[2]uint32{f.TableOID, uint32(f.TableAttributeNumber)}]
		c := schema.Column{Table: origin.Table, Name: f.Name, Type: s.types[f.DataTypeOID], NotNull: origin.NotNull}
		if origin.Name != f.Name {
			c.From = origin.Name
		}
		d.Columns = append(d.Columns, c)
	}
	return d, nil
}

// probe puts the statement into the body of an SQL function. PostgreSQL keeps
// its parse tree, which can be printed and has dependencies. The function is
// looked up by name each time: a regproc constant would be cached.
func (s *session) probe(ctx context.Context, sql string, params []schema.Type, read func(pgx.Tx) error) error {
	tx, err := s.conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	args := make([]string, len(params))
	for i, p := range params {
		args[i] = p.DB
	}
	if _, err := tx.Exec(ctx, "CREATE FUNCTION sqlopt_probe("+strings.Join(args, ", ")+") RETURNS void LANGUAGE sql BEGIN ATOMIC "+sql+"; END"); err != nil {
		return err
	}
	return read(tx)
}

// Canonical implements check.Session.
func (s *session) Canonical(ctx context.Context, sql string, params []schema.Type) (out string, err error) {
	err = s.probe(ctx, sql, params, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT pg_get_function_sqlbody(oid) FROM pg_proc WHERE proname = 'sqlopt_probe'").Scan(&out)
	})
	return out, err
}

// Tables implements check.Session.
func (s *session) Tables(ctx context.Context, sql string, params []schema.Type) (out []string, err error) {
	err = s.probe(ctx, sql, params, func(tx pgx.Tx) error {
		out, err = collect(ctx, tx, `SELECT DISTINCT c.relname::text FROM pg_depend p JOIN pg_class c ON c.oid = p.refobjid
			WHERE p.classid = 'pg_proc'::regclass AND p.objid = (SELECT oid FROM pg_proc WHERE proname = 'sqlopt_probe')
			AND p.refclassid = 'pg_class'::regclass ORDER BY 1`, pgx.RowTo[string])
		return err
	})
	return out, err
}

func collect[T any](ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, sql string, to pgx.RowToFunc[T]) ([]T, error) {
	rows, err := q.Query(ctx, sql)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, to)
}

// ---- schema ----

// goTypes are the types of pg_catalog that are supported.
var goTypes = map[string]string{
	"int2": "int16", "int4": "int32", "int8": "int64", "float4": "float32", "float8": "float64", "bool": "bool",
	"text": "string", "varchar": "string", "bpchar": "string", "citext": "string", "name": "string",
	"numeric": "string", // Go has no decimal type, and a float would lose digits
	"uuid":    "uuid.UUID", "timestamptz": "time.Time", "timestamp": "time.Time", "date": "time.Time",
	"bytea": "[]byte", "json": "[]byte", "jsonb": "[]byte",
}

// rangeTypes are the ranges of pg_catalog, with the type of their bounds.
var rangeTypes = map[string]string{
	"tstzrange": "timestamptz", "tsrange": "timestamp", "daterange": "date",
	"int4range": "int4", "int8range": "int8", "numrange": "numeric",
}

type pgType struct {
	OID           uint32
	Name, Full    string
	Kind          string
	Base, Element uint32
	Labels        []string
	BuiltIn       bool
}

// restrict matches the commands for psql that pg_dump writes around a schema.
var restrict = regexp.MustCompile(`(?m)^\\(un)?restrict [0-9A-Za-z]+\r?$`)

func (s *session) load(ctx context.Context, ddl string) error {
	if _, err := s.conn.Exec(ctx, restrict.ReplaceAllString(ddl, "")); err != nil {
		return err
	}
	// pg_dump empties the search path, and then no query finds its tables.
	if _, err := s.conn.Exec(ctx, "SELECT set_config('search_path', NULL, false) WHERE current_setting('search_path') IN ('', '\"\"')"); err != nil {
		return err
	}
	// Plans must not depend on the NULLs that Describe passes.
	if _, err := s.conn.Exec(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		return err
	}
	s.cat = &schema.Catalog{}
	if err := s.loadTypes(ctx); err != nil {
		return err
	}
	// JSON_ARRAYAGG and JSON_OBJECTAGG are syntax, not functions.
	names, err := collect(ctx, s.conn, `SELECT proname::text FROM pg_proc WHERE prokind IN ('a', 'w')
		UNION VALUES ('json_arrayagg'), ('json_objectagg')`, pgx.RowTo[string])
	if err != nil {
		return err
	}
	s.cat.Aggregates = map[string]bool{}
	for _, name := range names { // lower() of a name leaves letters like Ä as they are
		s.cat.Aggregates[strings.ToLower(name)] = true
	}
	return s.loadTables(ctx)
}

func (s *session) loadTypes(ctx context.Context) error {
	list, err := collect(ctx, s.conn, `SELECT t.oid, t.typname::text AS name, format_type(t.oid, NULL) AS full, t.typtype::text AS kind,
		t.typbasetype AS base,
		coalesce((SELECT e.oid FROM pg_type e WHERE e.oid = t.typelem AND e.typarray = t.oid), 0::oid) AS element,
		ARRAY(SELECT e.enumlabel::text FROM pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder) AS labels,
		t.typnamespace = 'pg_catalog'::regnamespace OR t.typname = 'citext' AS builtin
		FROM pg_type t ORDER BY t.typname, t.oid`, pgx.RowToStructByName[pgType])
	if err != nil {
		return err
	}
	byOID := map[uint32]pgType{}
	s.bases = map[uint32]uint32{}
	for _, t := range list {
		byOID[t.OID] = t
		if t.Kind == "d" {
			s.bases[t.OID] = t.Base
		}
		if t.Kind == "e" {
			s.cat.Enums = append(s.cat.Enums, schema.Enum{Name: t.Name, Values: t.Labels})
		}
	}
	var resolve func(t pgType) schema.Type
	resolve = func(t pgType) schema.Type {
		out := schema.Type{DB: t.Full}
		switch {
		case t.Kind == "d":
			out = resolve(byOID[t.Base])
			out.DB = t.Full
		case t.Kind == "e":
			out.Go, out.Enum = "string", t.Name
		case t.Element != 0:
			e := resolve(byOID[t.Element])
			if e.Go != "time.Time" && e.Go != "[]byte" && e.Go != "" && !e.Array && !e.Multi {
				out.Go, out.Enum, out.Range, out.Array = e.Go, e.Enum, e.Range, true
			}
		case t.BuiltIn:
			out.Go = goTypes[t.Name]
			out.JSON = t.Name == "json" || t.Name == "jsonb"
			out.Multi = t.Kind == "m"
			if out.Range = rangeTypes[strings.ReplaceAll(t.Name, "multirange", "range")]; out.Range != "" {
				out.Go = "pgrange.Range[" + goTypes[out.Range] + "]"
			}
		}
		return out
	}
	s.types = map[uint32]schema.Type{}
	for _, t := range list {
		s.types[t.OID] = resolve(t)
	}
	return nil
}

type pgColumn struct {
	Rel     uint32
	Schema  string
	Table   string
	Num     uint32
	Name    string
	Type    uint32
	NotNull bool
}

type pgConstraint struct {
	Rel     uint32
	Primary bool
	Columns []string
	Ref     string
	Refs    []string
}

func (s *session) loadTables(ctx context.Context) error {
	cols, err := collect(ctx, s.conn, `SELECT c.oid AS rel, n.nspname::text AS schema, c.relname::text AS "table",
		a.attnum::int8 AS num, a.attname::text AS name, a.atttypid AS type, a.attnotnull AS notnull
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_attribute a ON a.attrelid = c.oid
		WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
		AND a.attnum > 0 AND NOT a.attisdropped ORDER BY c.relname, c.oid, a.attnum`, pgx.RowToStructByName[pgColumn])
	if err != nil {
		return err
	}
	s.columns = map[[2]uint32]schema.Column{}
	index := map[uint32]int{} // table OID -> position in the catalog
	for _, c := range cols {
		if _, ok := index[c.Rel]; !ok {
			if s.cat.Table(c.Table) != nil {
				return fmt.Errorf("two schemas have a table %s, one is %s; sqlopt needs unique table names", c.Table, c.Schema)
			}
			index[c.Rel] = len(s.cat.Tables)
			s.cat.Tables = append(s.cat.Tables, schema.Table{Name: c.Table})
		}
		col := schema.Column{Table: c.Table, Name: c.Name, Type: s.types[c.Type], NotNull: c.NotNull}
		s.columns[[2]uint32{c.Rel, c.Num}] = col
		t := &s.cat.Tables[index[c.Rel]]
		t.Columns = append(t.Columns, col)
	}
	// A foreign key to a partitioned table is there once more for every partition.
	keys, err := collect(ctx, s.conn, `SELECT k.conrelid AS rel, k.contype = 'p' AS primary,
		ARRAY(SELECT a.attname::text FROM unnest(k.conkey) WITH ORDINALITY u(n, i) JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = u.n ORDER BY u.i) AS columns,
		coalesce(f.relname::text, '') AS ref,
		ARRAY(SELECT a.attname::text FROM unnest(k.confkey) WITH ORDINALITY u(n, i) JOIN pg_attribute a ON a.attrelid = k.confrelid AND a.attnum = u.n ORDER BY u.i) AS refs
		FROM pg_constraint k LEFT JOIN pg_class f ON f.oid = k.confrelid
		WHERE k.contype IN ('p', 'f') AND NOT EXISTS (SELECT 1 FROM pg_constraint o WHERE o.contype = 'f' AND o.conrelid = k.conrelid
			AND o.conkey = k.conkey AND o.confrelid <> k.confrelid AND o.confrelid IN (SELECT relid FROM pg_partition_ancestors(k.confrelid)))
		ORDER BY k.conrelid, k.conname`, pgx.RowToStructByName[pgConstraint])
	if err != nil {
		return err
	}
	for _, k := range keys {
		i, ok := index[k.Rel]
		if !ok {
			continue // a table of PostgreSQL itself
		}
		if t := &s.cat.Tables[i]; k.Primary {
			t.PrimaryKey = k.Columns
		} else {
			t.ForeignKeys = append(t.ForeignKeys, schema.ForeignKey{Columns: k.Columns, Table: k.Ref, Refs: k.Refs})
		}
	}
	if err := s.loadSecurity(ctx, index); err != nil {
		return err
	}
	return s.loadViews(ctx, index)
}

// loadSecurity finds out which tables are views, partitions or protected by
// row-level security. A policy that is always true and for everybody protects
// nothing, unless a restrictive one limits it. Policies for single roles are left
// to DB.Check, which knows the role.
func (s *session) loadSecurity(ctx context.Context, index map[uint32]int) error {
	type security struct {
		Rel                                     uint32
		Path                                    string
		View, Invoker, Below, Partition, On, OK bool
	}
	list, err := collect(ctx, s.conn, `WITH policy AS (
			SELECT polrelid, polpermissive, polcmd, 0 = ANY(polroles) AS everybody,
				coalesce(pg_get_expr(polqual, polrelid), '') AS used, coalesce(pg_get_expr(polwithcheck, polrelid), '') AS checked FROM pg_policy
		)
		SELECT c.oid AS rel, CASE WHEN n.nspname = 'public' THEN '' ELSE quote_ident(n.nspname) || '.' END || quote_ident(c.relname) AS path,
		c.relkind IN ('v', 'm') AS view,
		EXISTS (SELECT 1 FROM pg_options_to_table(c.reloptions) WHERE option_name = 'security_invoker' AND option_value::bool) AS invoker,
		EXISTS (SELECT 1 FROM pg_inherits WHERE inhrelid = c.oid) AS below,
		c.relispartition AS partition,
		c.relrowsecurity AS on,
		EXISTS (SELECT 1 FROM policy WHERE polrelid = c.oid AND polpermissive) AND (
			NOT EXISTS (SELECT 1 FROM policy WHERE polrelid = c.oid AND polpermissive AND everybody AND 'true' IN (used, checked))
			OR EXISTS (SELECT 1 FROM policy WHERE polrelid = c.oid AND NOT polpermissive AND everybody AND polcmd = '*' AND used NOT IN ('', 'true') AND checked <> 'true')
		) AS ok
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace`, pgx.RowToStructByName[security])
	for _, x := range list {
		if i, ok := index[x.Rel]; ok {
			t := &s.cat.Tables[i]
			t.View, t.Invoker, t.Below, t.Partition, t.Path = x.View, x.Invoker, x.Below, x.Partition, x.Path
			t.Guarded, t.Open = x.On && x.OK, x.On && !x.OK
		}
	}
	return err
}

// loadViews finds the tables behind every view, and the partitions and
// inheriting tables that share rows with a table. Reading a table shows the rows
// of those below it, which are also rows of everything above those. Two
// partitions of one table share nothing.
func (s *session) loadViews(ctx context.Context, index map[uint32]int) error {
	type read struct {
		View  uint32
		Table string
		Named bool
	}
	reads, err := collect(ctx, s.conn, `WITH RECURSIVE direct AS (
			SELECT DISTINCT r.ev_class AS view, d.refobjid AS rel FROM pg_rewrite r
			JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid AND d.refclassid = 'pg_class'::regclass
			WHERE d.refobjid <> r.ev_class
		), named AS (
			SELECT oid AS view, oid AS rel FROM pg_class UNION SELECT n.view, d.rel FROM named n JOIN direct d ON d.view = n.rel
		), below AS (
			SELECT * FROM named UNION SELECT b.view, i.inhrelid FROM below b JOIN pg_inherits i ON i.inhparent = b.rel
		), every AS (
			SELECT * FROM below UNION SELECT e.view, i.inhparent FROM every e JOIN pg_inherits i ON i.inhrelid = e.rel
		)
		SELECT e.view, c.relname::text AS "table", (e.view, e.rel) IN (SELECT n.view, n.rel FROM named n) AS named FROM every e JOIN pg_class c ON c.oid = e.rel WHERE e.rel <> e.view ORDER BY 1, 2`, pgx.RowToStructByName[read])
	for _, r := range reads {
		if i, ok := index[r.View]; ok {
			t := &s.cat.Tables[i]
			t.Reads = append(t.Reads, r.Table)
			if r.Named {
				t.Named = append(t.Named, r.Table)
			}
		}
	}
	return err
}

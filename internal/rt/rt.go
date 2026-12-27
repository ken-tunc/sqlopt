// Package rt is the runtime of the generated code. The generator copies this
// file into <out>/internal/rt, so application code cannot import it.
// It uses the standard library only.
//
// Render implements the model in proofs/Spec.lean; model_test.go compares the
// two. Change them together.
package rt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Kind is the kind of a template node.
type Kind uint8

const (
	Text  Kind = iota // literal SQL
	Param             // value placeholder
	Opt               // fragment rendered only when selected (an optional JOIN)
	List              // selected items joined by Sep; Empty when there are none
	Item              // one item of a List; Frag 0 means "always"
	Sort              // one sortable key of an ORDER BY list
)

// Node is a piece of a query template. Templates are produced only by the
// generator; there is no way to add SQL text to them at run time.
type Node struct {
	Kind   Kind
	Text   string // Text; for Sort, the "NULLS FIRST/LAST" suffix
	Param  int    // Param: index into Query.Params
	Frag   int    // Opt, Item, Sort: index into Query.Frags; several nodes can share one
	Fixed  bool   // Sort: the direction is part of the SQL
	Prefix string // List
	Sep    string // List
	Empty  string // List
	Needed bool   // List: selecting no item is an error (UPDATE ... SET)
	Nodes  []Node
}

// Frag describes one @opt or @sort name.
type Frag struct {
	Name   string
	Parent int // fragment that must be selected too; 0 for none
	Sort   bool
}

// Query is a compiled .sql query.
type Query struct {
	Name        string
	Placeholder string // "$" or "?"
	Params      []string
	Frags       []Frag // Frags[0] is unused
	// Filters are the names to choose from: without one of each list, the
	// query is about every row, which Go code has to ask for.
	Filters [][]int
	Body    []Node
}

// Order is one chosen sort key.
type Order struct {
	s    *State
	frag int
	desc bool
}

// NewOrder is called by generated code.
func NewOrder(s *State, frag int, desc bool) Order { return Order{s, frag, desc} }

// State is one query being built. It is not safe for concurrent use.
type State struct {
	q     *Query
	db    Execer
	on    []bool
	args  []any
	order []Order
	all   bool // Everything was called
	err   error
}

// Execer is satisfied by *sql.DB, *sql.Tx and transaction.
type Execer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// New starts a query.
func New(db Execer, q *Query) *State {
	return &State{q: q, db: db, on: make([]bool, len(q.Frags)), args: make([]any, len(q.Params))}
}

// Set binds a value.
func (s *State) Set(param int, v any) { s.args[param] = v }

// SetTenant stores the tenant. The zero value is one that somebody forgot to set.
func SetTenant[T comparable](s *State, param int, tenant T) {
	var none T
	if tenant == none {
		s.fail(fmt.Errorf("%s: the tenant is not set; ForTenant needs the ID of one", s.q.Name))
	}
	s.Set(param, tenant)
}

// Select turns a fragment on. It panics on a zero-value handle: ignoring the
// call would silently drop a condition.
func (s *State) Select(frag int) {
	if s == nil {
		panic("sqlopt: query handle was not created by its constructor")
	}
	if s.on[frag] {
		s.fail(fmt.Errorf("%s: %s was selected twice", s.q.Name, s.q.Frags[frag].Name))
	}
	s.on[frag] = true
}

// Everything lets the query run without a filter.
func (s *State) Everything() {
	if s == nil {
		panic("sqlopt: query handle was not created by its constructor")
	}
	s.all = true
}

// filtered reports an error if a filter was forgotten.
func (s *State) filtered() error {
	for _, list := range s.q.Filters {
		var names []string
		chosen := s.all
		for _, i := range list {
			names = append(names, s.q.Frags[i].Name)
			chosen = chosen || s.on[i]
		}
		if !chosen {
			return fmt.Errorf("%s: no filter was chosen; select one of %s, or call Everything if every row is meant", s.q.Name, strings.Join(names, ", "))
		}
	}
	return nil
}

// OrderBy appends sort keys, first key first.
func (s *State) OrderBy(orders ...Order) {
	if s == nil {
		panic("sqlopt: query handle was not created by its constructor")
	}
	s.order = append(s.order, orders...)
}

func (s *State) fail(err error) {
	if s.err == nil {
		s.err = err
	}
}

// SQL returns the statement and its arguments.
func (s *State) SQL() (string, []any, error) {
	if s == nil {
		return "", nil, errors.New("sqlopt: query was not created by its constructor")
	}
	if s.err != nil {
		return "", nil, s.err
	}
	picks := make([]Pick, 0, len(s.order))
	for _, o := range s.order {
		if o.s != s {
			return "", nil, fmt.Errorf("%s: sort key is empty or belongs to another query", s.q.Name)
		}
		picks = append(picks, Pick{o.frag, o.desc})
	}
	text, params, err := Render(s.q, s.on, picks)
	if err == nil {
		err = s.filtered()
	}
	if err != nil {
		return "", nil, err
	}
	args := make([]any, len(params))
	for i, p := range params {
		args[i] = s.args[p]
	}
	return text, args, nil
}

// Bytes makes an empty value of nil, which drivers send as NULL.
func Bytes(v []byte) []byte {
	if v == nil {
		return []byte{}
	}
	return v
}

// ErrNothingToSet is returned for an UPDATE without any SET item.
var ErrNothingToSet = errors.New("select at least one value to set")

// Pick is a sort key with its direction.
type Pick struct {
	Frag int
	Desc bool
}

// Render expands the template. The generator uses the same function to check
// every shape against the database, so what was checked is what runs.
func Render(q *Query, on []bool, order []Pick) (string, []int, error) {
	r := renderer{q: q, on: on, order: order, pos: make([]int, len(q.Params))}
	for i, f := range q.Frags {
		if on[i] && f.Parent != 0 && !on[f.Parent] {
			return "", nil, fmt.Errorf("%s: %s needs %s", q.Name, f.Name, q.Frags[f.Parent].Name)
		}
	}
	seen := make([]bool, len(q.Frags))
	for _, p := range order {
		f := q.Frags[p.Frag]
		if seen[p.Frag] {
			return "", nil, fmt.Errorf("%s: sort key %s was chosen twice", q.Name, f.Name)
		}
		seen[p.Frag] = true
		if f.Parent != 0 && !on[f.Parent] {
			return "", nil, fmt.Errorf("%s: sort key %s needs %s", q.Name, f.Name, q.Frags[f.Parent].Name)
		}
	}
	r.nodes(q.Body)
	if r.err != nil {
		return "", nil, r.err
	}
	// Not TrimSpace: to a database, a no-break space is part of a name.
	return strings.Trim(r.b.String(), " \n"), r.params, nil
}

type renderer struct {
	b      strings.Builder
	q      *Query
	on     []bool
	order  []Pick
	pos    []int // 1-based placeholder number of each parameter
	params []int
	err    error
}

func (r *renderer) nodes(ns []Node) {
	for i := range ns {
		r.node(&ns[i])
	}
}

func (r *renderer) node(n *Node) {
	switch n.Kind {
	case Text:
		r.b.WriteString(n.Text)
	case Param:
		if r.pos[n.Param] == 0 {
			r.params = append(r.params, n.Param)
			r.pos[n.Param] = len(r.params)
		}
		fmt.Fprintf(&r.b, "%s%d", r.q.Placeholder, r.pos[n.Param])
	case Opt:
		if r.on[n.Frag] {
			r.nodes(n.Nodes)
		}
	case List:
		r.list(n)
	}
}

func (r *renderer) list(n *Node) {
	count := 0
	sep := func() {
		if count == 0 {
			r.b.WriteString(n.Prefix)
		} else {
			r.b.WriteString(n.Sep)
		}
		count++
	}
	sorted := false
	for i := range n.Nodes {
		it := &n.Nodes[i]
		switch {
		case it.Kind == Sort:
			if !sorted { // chosen keys go where the first @sort key is written
				for _, p := range r.order {
					sep()
					r.sortKey(n, p)
				}
			}
			sorted = true
		case it.Frag == 0 || r.on[it.Frag]:
			sep()
			r.nodes(it.Nodes)
		}
	}
	if count == 0 {
		if n.Needed {
			r.err = fmt.Errorf("%s: %w", r.q.Name, ErrNothingToSet)
		}
		r.b.WriteString(n.Empty)
	}
}

func (r *renderer) sortKey(list *Node, p Pick) {
	for _, k := range list.Nodes {
		if k.Frag != p.Frag {
			continue
		}
		r.nodes(k.Nodes)
		switch {
		case k.Fixed:
		case p.Desc:
			r.b.WriteString(" DESC")
		default:
			r.b.WriteString(" ASC")
		}
		r.b.WriteString(k.Text)
	}
}

// All runs the query and scans every row.
func All[T any](ctx context.Context, s *State, dest func(*T) []any) ([]T, error) {
	var rows []T
	err := s.run(func() (err error) {
		rows, err = query(ctx, s, dest, 0)
		return err
	})
	return rows, err
}

// ErrTooManyRows is returned by One when the query matches several rows.
var ErrTooManyRows = errors.New("sqlopt: query returned more than one row")

// One runs the query and requires exactly one row.
func One[T any](ctx context.Context, s *State, dest func(*T) []any) (T, error) {
	var zero T
	var rows []T
	err := s.run(func() (err error) {
		if rows, err = query(ctx, s, dest, 2); len(rows) > 1 {
			return fmt.Errorf("%s: %w", s.q.Name, ErrTooManyRows)
		}
		return err
	})
	if err != nil {
		return zero, err
	}
	if len(rows) == 0 {
		// Not a failure for the transaction: "insert it if it is not there" is common.
		return zero, fmt.Errorf("%s: %w", s.q.Name, sql.ErrNoRows)
	}
	return rows[0], nil
}

// query scans limit rows, or all of them if limit is 0.
func query[T any](ctx context.Context, s *State, dest func(*T) []any, limit int) ([]T, error) {
	text, args, err := s.SQL()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.q.Name, err)
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var v T
		if err := rows.Scan(dest(&v)...); err != nil {
			return nil, fmt.Errorf("%s: %w", s.q.Name, err)
		}
		if out = append(out, v); len(out) == limit {
			break
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("%s: %w", s.q.Name, err)
	}
	return out, nil
}

// Exec runs the statement and returns the number of affected rows.
func Exec(ctx context.Context, s *State) (int64, error) {
	var n int64
	err := s.run(func() error {
		text, args, err := s.SQL()
		if err != nil {
			return err
		}
		res, err := s.db.ExecContext(ctx, text, args...)
		if err != nil {
			return fmt.Errorf("%s: %w", s.q.Name, err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// transaction runs one query at a time, and none after one has failed, since
// nothing can be committed any more. PostgreSQL does the same.
type transaction struct {
	*sql.Tx
	mu  sync.Mutex
	err error // of the query that failed
}

// InTx runs fn in a transaction. It commits if fn returns nil and no query of the
// transaction has failed, and rolls back otherwise.
func InTx(ctx context.Context, db *sql.DB, options *sql.TxOptions, fn func(Execer) error) error {
	tx, err := db.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := &transaction{Tx: tx}
	if err := fn(t); err != nil {
		return err
	}
	t.mu.Lock() // a goroutine that fn started can still be running a query
	defer t.mu.Unlock()
	if t.err != nil {
		return t.err
	}
	return tx.Commit()
}

// run calls do, which runs the query, and keeps its error for the transaction if
// there is one.
func (s *State) run(do func() error) error {
	var t *transaction
	if s != nil {
		t, _ = s.db.(*transaction)
	}
	if t == nil {
		return do()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return fmt.Errorf("%s: did not run, because the transaction has failed: %w", s.q.Name, t.err)
	}
	t.err = fmt.Errorf("%s: panicked", s.q.Name) // unless do returns
	t.err = do()
	return t.err
}

// TxOptions combines the options of one transaction; known says what each means.
// Two different isolation levels are an error, because dropping either could
// drop a guarantee that the caller relies on.
func TxOptions[T ~string](options []T, known map[T]sql.TxOptions) (*sql.TxOptions, error) {
	var out sql.TxOptions
	var level T
	for _, name := range options {
		o, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("sqlopt: %q is not a transaction option", string(name))
		}
		if o.Isolation != sql.LevelDefault {
			if level != "" && level != name {
				return nil, fmt.Errorf("sqlopt: a transaction cannot be both %s and %s", level, name)
			}
			level, out.Isolation = name, o.Isolation
		}
		out.ReadOnly = out.ReadOnly || o.ReadOnly
	}
	return &out, nil
}

// anew marks the context of a call that must not use a statement prepared before.
type anew struct{}

// Check prepares every query with all of its fragments. It fails if the
// schema of the database is not the one the code was generated for.
func Check(ctx context.Context, db *sql.DB, qs []*Query) error {
	ctx = context.WithValue(ctx, anew{}, anew{})
	var errs []error
	for _, q := range qs {
		on, order := make([]bool, len(q.Frags)), []Pick{}
		for i, f := range q.Frags {
			on[i] = true
			if f.Sort {
				order = append(order, Pick{Frag: i})
			}
		}
		text, _, err := Render(q, on, order)
		if err == nil {
			var st *sql.Stmt
			if st, err = db.PrepareContext(ctx, text); err == nil {
				err = st.Close()
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", q.Name, err))
		}
	}
	return errors.Join(errs...)
}

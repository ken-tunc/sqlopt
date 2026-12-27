package rt

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func text(s string) Node { return Node{Kind: Text, Text: s} }
func param(i int) Node   { return Node{Kind: Param, Param: i} }
func item(frag int, ns ...Node) Node {
	return Node{Kind: Item, Frag: frag, Nodes: ns}
}

// docs is what the generator makes from
//
//	SELECT d.id FROM docs d
//	-- @opt InFolder
//	JOIN favs f ON f.doc = d.id AND f.folder = :folder
//	WHERE d.org = :org
//	  -- @opt Since
//	  AND f.added >= :since
//	  AND (
//	    -- @opt Own
//	    d.owner = :viewer
//	    -- @opt Shared
//	    OR d.reader = :viewer
//	  )
//	ORDER BY
//	  -- @sort Title
//	  d.title,
//	  -- @sort Due
//	  d.due ASC NULLS LAST,
//	  -- @sort Added
//	  f.added,
//	  d.id
var docs = &Query{
	Name:        "Docs",
	Placeholder: "$",
	Params:      []string{"folder", "org", "since", "viewer"},
	Frags: []Frag{{}, {Name: "InFolder"}, {Name: "Since", Parent: 1}, {Name: "Own"}, {Name: "Shared"},
		{Name: "Title", Sort: true}, {Name: "Due", Sort: true}, {Name: "Added", Parent: 1, Sort: true}},
	Body: []Node{
		text("SELECT d.id FROM docs d"),
		{Kind: Opt, Frag: 1, Nodes: []Node{text(" JOIN favs f ON f.doc = d.id AND f.folder = "), param(0)}},
		text(" "),
		{Kind: List, Prefix: "WHERE ", Sep: " AND ", Empty: "WHERE TRUE", Nodes: []Node{
			item(0, text("d.org = "), param(1)),
			item(2, text("f.added >= "), param(2)),
			item(0, text("("), Node{Kind: List, Sep: " OR ", Empty: "FALSE", Nodes: []Node{
				item(3, text("d.owner = "), param(3)),
				item(4, text("d.reader = "), param(3)),
			}}, text(")")),
		}},
		text(" "),
		{Kind: List, Prefix: "ORDER BY ", Sep: ", ", Nodes: []Node{
			{Kind: Sort, Frag: 5, Nodes: []Node{text("d.title")}},
			{Kind: Sort, Frag: 6, Fixed: true, Text: " NULLS LAST", Nodes: []Node{text("d.due ASC")}},
			{Kind: Sort, Frag: 7, Nodes: []Node{text("f.added")}},
			item(0, text("d.id")),
		}},
	},
}

func start(db Execer) *State {
	s := New(db, docs)
	s.Set(1, "org")
	s.Set(3, "me")
	return s
}

func TestRender(t *testing.T) {
	for _, c := range []struct {
		name  string
		build func(*State)
		sql   string
		args  []any
	}{
		{"nothing selected shows nothing", func(*State) {},
			"SELECT d.id FROM docs d WHERE d.org = $1 AND (FALSE) ORDER BY d.id", []any{"org"}},
		{"one value used twice has one placeholder", func(s *State) { s.Select(3); s.Select(4) },
			"SELECT d.id FROM docs d WHERE d.org = $1 AND (d.owner = $2 OR d.reader = $2) ORDER BY d.id", []any{"org", "me"}},
		{"values follow the SQL text, not the calls", func(s *State) {
			s.Select(1)
			s.Select(2)
			s.Set(2, "since")
			s.Set(0, "folder")
		}, "SELECT d.id FROM docs d JOIN favs f ON f.doc = d.id AND f.folder = $1 WHERE d.org = $2 AND f.added >= $3 AND (FALSE) ORDER BY d.id",
			[]any{"folder", "org", "since"}},
		{"sort keys in the order they were chosen", func(s *State) {
			s.OrderBy(NewOrder(s, 6, false))
			s.OrderBy(NewOrder(s, 5, true))
		}, "SELECT d.id FROM docs d WHERE d.org = $1 AND (FALSE) ORDER BY d.due ASC NULLS LAST, d.title DESC, d.id", []any{"org"}},
		{"sort key of a selected JOIN", func(s *State) {
			s.Select(1)
			s.OrderBy(NewOrder(s, 7, false))
		}, "SELECT d.id FROM docs d JOIN favs f ON f.doc = d.id AND f.folder = $1 WHERE d.org = $2 AND (FALSE) ORDER BY f.added ASC, d.id", []any{nil, "org"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := start(nil)
			c.build(s)
			sql, args, err := s.SQL()
			if err != nil {
				t.Fatal(err)
			}
			if sql != c.sql || !reflect.DeepEqual(args, c.args) {
				t.Errorf("got  %s %v\nwant %s %v", sql, args, c.sql, c.args)
			}
		})
	}
}

func TestFilters(t *testing.T) {
	q := &Query{Name: "Q", Frags: []Frag{{}, {Name: "A"}, {Name: "B"}, {Name: "C"}}, Filters: [][]int{{1, 2}, {3}}}
	for _, c := range []struct {
		selected []int
		all      bool
		want     string
	}{
		{nil, false, "Q: no filter was chosen; select one of A, B, or call Everything if every row is meant"},
		{[]int{3}, false, "Q: no filter was chosen; select one of A, B, or call Everything if every row is meant"},
		{[]int{1}, false, "Q: no filter was chosen; select one of C, or call Everything if every row is meant"},
		{[]int{1, 3}, false, ""},
		{[]int{2, 3}, false, ""},
		{nil, true, ""},
		{[]int{3}, true, ""},
	} {
		s, got := New(nil, q), ""
		if c.all {
			s.Everything()
		}
		for _, i := range c.selected {
			s.Select(i)
		}
		if _, _, err := s.SQL(); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%v, %v\ngot  %s\nwant %s", c.selected, c.all, got, c.want)
		}
	}
}

func TestKeepsNames(t *testing.T) {
	got, _, err := Render(&Query{Frags: []Frag{{}}, Body: []Node{text(" SELECT a.\u00a0\n ")}}, []bool{true}, nil)
	if want := "SELECT a.\u00a0"; err != nil || got != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
}

func TestMisuseIsAnError(t *testing.T) {
	for _, c := range []struct {
		name  string
		build func(*State)
		want  string
	}{
		{"fragment without its JOIN", func(s *State) { s.Select(2) }, "Since needs InFolder"},
		{"sort key without its JOIN", func(s *State) { s.OrderBy(NewOrder(s, 7, false)) }, "Added needs InFolder"},
		{"fragment twice", func(s *State) { s.Select(3); s.Select(3) }, "Own was selected twice"},
		{"sort key twice", func(s *State) { s.OrderBy(NewOrder(s, 5, false), NewOrder(s, 5, true)) }, "Title was chosen twice"},
		{"sort key of another query", func(s *State) { s.OrderBy(NewOrder(start(nil), 5, false)) }, "belongs to another query"},
		{"zero sort key", func(s *State) { s.OrderBy(Order{}) }, "is empty"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := start(nil)
			c.build(s)
			if _, _, err := s.SQL(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
	if _, _, err := (*State)(nil).SQL(); err == nil {
		t.Error("a nil state must not run")
	}
	for name, f := range map[string]func(){
		"Select":     func() { (*State)(nil).Select(1) },
		"OrderBy":    func() { (*State)(nil).OrderBy() },
		"Everything": func() { (*State)(nil).Everything() },
	} {
		func() {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, "constructor") {
					t.Errorf("%s on a nil state must panic: ignoring it would drop a condition", name)
				}
			}()
			f()
		}()
	}
}

func TestSetTenant(t *testing.T) {
	q := &Query{Name: "Q", Placeholder: "$", Params: []string{"org"}, Frags: []Frag{{}}, Body: []Node{{Kind: Param}}}
	type orgID string
	s := New(nil, q)
	SetTenant(s, 0, orgID("a"))
	if sql, args, err := s.SQL(); err != nil || sql != "$1" || !slices.Equal(args, []any{orgID("a")}) {
		t.Error(sql, args, err)
	}
	s = New(nil, q)
	SetTenant(s, 0, orgID(""))
	if _, _, err := s.SQL(); err == nil || err.Error() != "Q: the tenant is not set; ForTenant needs the ID of one" {
		t.Error(err)
	}
}

func TestSharedName(t *testing.T) {
	q := &Query{Name: "Q", Placeholder: "?", Params: []string{"a"}, Frags: []Frag{{}, {Name: "A"}}, Body: []Node{
		{Kind: Opt, Frag: 1, Nodes: []Node{text("JOIN u ON u.a = "), param(0), text(" ")}},
		{Kind: List, Prefix: "WHERE ", Sep: " AND ", Empty: "WHERE TRUE", Nodes: []Node{item(1, text("u.b = "), param(0))}},
	}}
	for on, want := range map[bool]string{false: "WHERE TRUE", true: "JOIN u ON u.a = ?1 WHERE u.b = ?1"} {
		if got, _, err := Render(q, []bool{false, on}, nil); err != nil || got != want {
			t.Errorf("%v: got %q, %v", on, got, err)
		}
	}
}

func TestEmptySetIsAnError(t *testing.T) {
	q := &Query{Name: "Q", Placeholder: "$", Params: []string{"a"}, Frags: []Frag{{}, {Name: "A"}}, Body: []Node{
		text("UPDATE t "),
		{Kind: List, Prefix: "SET ", Sep: ", ", Needed: true, Nodes: []Node{item(1, text("a = "), param(0))}},
	}}
	if _, _, err := Render(q, []bool{false, false}, nil); err == nil {
		t.Error("UPDATE without values must be an error")
	}
	if got, _, err := Render(q, []bool{false, true}, nil); err != nil || got != "UPDATE t SET a = $1" {
		t.Errorf("got %q, %v", got, err)
	}
}

// fakeDB answers every query with n rows holding 1..n, then fails with err.
type fakeDB struct {
	n    int
	err  error
	text string
	args []driver.NamedValue
	open int
	read int // rows of the last query

	refuse   string // text that Prepare does not accept
	prepared []string
	closed   int
	ended    []string // transactions
}

type fakeStmt struct {
	driver.Stmt
	f *fakeDB
}

func (s *fakeStmt) Close() error { s.f.closed++; return nil }

func (f *fakeDB) Connect(context.Context) (driver.Conn, error) { return f, nil }
func (f *fakeDB) Driver() driver.Driver                        { return nil }
func (f *fakeDB) Prepare(q string) (driver.Stmt, error) {
	if f.refuse != "" && strings.Contains(q, f.refuse) {
		return nil, errors.New("no such column")
	}
	f.prepared = append(f.prepared, q)
	return &fakeStmt{f: f}, nil
}
func (f *fakeDB) Begin() (driver.Tx, error) {
	if f.refuse == "BEGIN" {
		return nil, errors.New("no more connections")
	}
	return fakeTx{f}, nil
}
func (f *fakeDB) Close() error { return nil }
func (f *fakeDB) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if f.refuse != "" {
		return nil, errors.New("no such column")
	}
	f.text, f.args = q, args
	f.open++
	f.read = 0
	return &fakeRows{f: f}, nil
}
func (f *fakeDB) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	f.text, f.args = q, args
	return driver.RowsAffected(f.n), f.err
}

type fakeTx struct{ f *fakeDB }

func (t fakeTx) Commit() error {
	t.f.ended = append(t.f.ended, "commit")
	if t.f.refuse == "COMMIT" {
		return errors.New("conflict")
	}
	return nil
}
func (t fakeTx) Rollback() error { t.f.ended = append(t.f.ended, "rollback"); return nil }

type fakeRows struct {
	f *fakeDB
	i int
}

func (r *fakeRows) Columns() []string { return []string{"id"} }
func (r *fakeRows) Close() error      { r.f.open--; return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.i == r.f.n {
		if r.f.err != nil {
			return r.f.err
		}
		return io.EOF
	}
	r.i++
	r.f.read = r.i
	dest[0] = int64(r.i)
	return nil
}

func TestRun(t *testing.T) {
	ctx := context.Background()
	broken := errors.New("connection lost")
	id := func(v *int64) []any { return []any{v} }
	for _, c := range []struct {
		name   string
		n      int
		err    error
		all    []int64
		allErr error
		oneErr error
	}{
		{"no rows", 0, nil, nil, nil, sql.ErrNoRows},
		{"one row", 1, nil, []int64{1}, nil, nil},
		{"many rows", 3, nil, []int64{1, 2, 3}, nil, ErrTooManyRows},
		{"failure after a row", 1, broken, nil, broken, broken},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeDB{n: c.n, err: c.err}
			db := sql.OpenDB(f)
			defer db.Close()
			all, err := All(ctx, start(db), id)
			if !reflect.DeepEqual(all, c.all) || !errors.Is(err, c.allErr) {
				t.Errorf("All: %v, %v", all, err)
			}
			if len(f.args) != 1 || f.args[0].Value != "org" || strings.Contains(f.text, "org'") {
				t.Errorf("values must be sent apart from the SQL: %s %v", f.text, f.args)
			}
			if v, err := One(ctx, start(db), id); !errors.Is(err, c.oneErr) || err == nil && v != 1 {
				t.Errorf("One: %v, %v", v, err)
			}
			if f.read > 2 {
				t.Errorf("One read %d rows; two are enough to know", f.read)
			}
			if _, err := All(ctx, start(db), func(v *struct{}) []any { return []any{v} }); err == nil && c.n > 0 {
				t.Error("a value that does not fit must be an error")
			}
			if f.open != 0 {
				t.Errorf("%d result sets left open", f.open)
			}
			if n, err := Exec(ctx, start(db)); !errors.Is(err, c.err) || err == nil && n != int64(c.n) {
				t.Errorf("Exec: %v, %v", n, err)
			}
		})
	}
}

// TestRefused checks that an error of the database names the query.
func TestRefused(t *testing.T) {
	db := sql.OpenDB(&fakeDB{refuse: "SELECT"})
	defer db.Close()
	id := func(v *int64) []any { return []any{v} }
	want := start(db).q.Name + ": no such column"
	if v, err := All(context.Background(), start(db), id); v != nil || err == nil || err.Error() != want {
		t.Errorf("All: %v, %v", v, err)
	}
	if _, err := One(context.Background(), start(db), id); err == nil || err.Error() != want {
		t.Errorf("One: %v", err)
	}
}

func TestMisuseNeverReachesTheDatabase(t *testing.T) {
	ctx := context.Background()
	f := &fakeDB{n: 1}
	db := sql.OpenDB(f)
	defer db.Close()
	bad := func() *State { s := start(db); s.Select(2); return s }
	_, err1 := All(ctx, bad(), func(v *int64) []any { return []any{v} })
	_, err2 := Exec(ctx, bad())
	if err1 == nil || err2 == nil || f.text != "" {
		t.Errorf("%v, %v, ran %q", err1, err2, f.text)
	}
}

func TestBytes(t *testing.T) {
	if got := Bytes(nil); got == nil || len(got) != 0 {
		t.Error("nil would be NULL")
	}
	if got := Bytes([]byte("a")); string(got) != "a" {
		t.Error(got)
	}
}

func TestTxOptions(t *testing.T) {
	type option string
	known := map[option]sql.TxOptions{
		"ReadOnly": {ReadOnly: true}, "Low": {Isolation: sql.LevelReadCommitted}, "High": {Isolation: sql.LevelSerializable}, "Both": {Isolation: sql.LevelSerializable, ReadOnly: true},
	}
	for _, c := range []struct {
		options []option
		want    sql.TxOptions
		err     string
	}{
		{nil, sql.TxOptions{}, ""},
		{[]option{"ReadOnly"}, sql.TxOptions{ReadOnly: true}, ""},
		{[]option{"High"}, sql.TxOptions{Isolation: sql.LevelSerializable}, ""},
		{[]option{"ReadOnly", "High"}, sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true}, ""},
		{[]option{"High", "ReadOnly", "High"}, sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true}, ""},
		{[]option{"Both"}, sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true}, ""},
		{[]option{"Low", "ReadOnly", "High"}, sql.TxOptions{}, "cannot be both Low and High"},
		{[]option{"High", "Low"}, sql.TxOptions{}, "cannot be both High and Low"},
		{[]option{""}, sql.TxOptions{}, `"" is not a transaction option`},
		{[]option{"High", "read only"}, sql.TxOptions{}, `"read only" is not a transaction option`},
	} {
		got, err := TxOptions(c.options, known)
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) || got != nil {
				t.Errorf("%q: %v, %v", c.options, got, err)
			}
		case err != nil || *got != c.want:
			t.Errorf("%q: %v, %v", c.options, got, err)
		}
	}
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	f := &fakeDB{}
	db := sql.OpenDB(f)
	defer db.Close()
	a := &Query{Name: "A", Placeholder: "$", Params: []string{"p"}, Frags: []Frag{{}, {Name: "X"}, {Name: "K", Sort: true, Parent: 1}}, Body: []Node{
		text("SELECT "), {Kind: Opt, Frag: 1, Nodes: []Node{param(0), text(" ")}},
		{Kind: List, Prefix: "ORDER BY ", Sep: ", ", Nodes: []Node{{Kind: Sort, Frag: 2, Nodes: []Node{text("k")}}}},
	}}
	b := &Query{Name: "B", Frags: []Frag{{}}, Body: []Node{text("DELETE")}}
	if err := Check(ctx, db, []*Query{a, b}); err != nil || !reflect.DeepEqual(f.prepared, []string{"SELECT $1 ORDER BY k ASC", "DELETE"}) || f.closed != 2 {
		t.Error(err, f.prepared, f.closed)
	}
	f.refuse = "E"
	if err := Check(ctx, db, []*Query{a, b}); err == nil || err.Error() != "A: no such column\nB: no such column" {
		t.Error(err)
	}
	broken := &Query{Name: "C", Frags: []Frag{{}}, Body: []Node{{Kind: List, Needed: true}}}
	if err := Check(ctx, db, []*Query{broken}); !errors.Is(err, ErrNothingToSet) {
		t.Error(err)
	}
}

func TestInTx(t *testing.T) {
	ctx := context.Background()
	stop, broken := errors.New("stop"), errors.New("connection lost")
	id := func(v *int64) []any { return []any{v} }
	ok := func(e Execer) { Exec(ctx, start(e)) }
	name := start(nil).q.Name
	for _, c := range []struct {
		name string
		f    fakeDB
		fn   func(e Execer) error
		want string // error
		end  string
	}{
		{"nothing", fakeDB{}, func(Execer) error { return nil }, "", "commit"},
		{"all is well", fakeDB{n: 1}, func(e Execer) error { ok(e); One(ctx, start(e), id); All(ctx, start(e), id); return nil }, "", "commit"},
		{"its own error", fakeDB{}, func(e Execer) error { ok(e); return stop }, "stop", "rollback"},
		{"no row is no failure", fakeDB{}, func(e Execer) error { One(ctx, start(e), id); ok(e); return nil }, "", "commit"},
		{"too many rows", fakeDB{n: 2}, func(e Execer) error { One(ctx, start(e), id); return nil }, name + ": " + ErrTooManyRows.Error(), "rollback"},
		{"Exec", fakeDB{err: broken}, func(e Execer) error { ok(e); return nil }, name + ": connection lost", "rollback"},
		{"All", fakeDB{err: broken}, func(e Execer) error { All(ctx, start(e), id); return nil }, name + ": connection lost", "rollback"},
		{"One", fakeDB{err: broken}, func(e Execer) error { One(ctx, start(e), id); return nil }, name + ": connection lost", "rollback"},
		{"its own error after a failure", fakeDB{err: broken}, func(e Execer) error { ok(e); return stop }, "stop", "rollback"},
		{"a panic in a query", fakeDB{n: 1}, func(e Execer) error {
			defer func() { recover() }()
			All(ctx, start(e), func(*int64) []any { panic("scan") })
			return nil
		}, name + ": panicked", "rollback"},
		{"no transaction", fakeDB{refuse: "BEGIN"}, func(Execer) error { t.Error("fn was called"); return nil }, "no more connections", ""},
		{"no commit", fakeDB{refuse: "COMMIT"}, func(Execer) error { return nil }, "conflict", "commit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := sql.OpenDB(&c.f)
			defer db.Close()
			err := InTx(ctx, db, nil, c.fn)
			if got := fmt.Sprint(err); got != c.want && (err != nil || c.want != "") {
				t.Errorf("got %s, want %s", got, c.want)
			}
			if got := strings.Join(c.f.ended, " "); got != c.end {
				t.Errorf("ended with %q, want %q", got, c.end)
			}
		})
	}
}

// TestNothingAfterFailure checks that the first error stays, and that later
// queries say why they did not run.
func TestNothingAfterFailure(t *testing.T) {
	ctx := context.Background()
	broken := errors.New("connection lost")
	f := &fakeDB{err: broken}
	db := sql.OpenDB(f)
	defer db.Close()
	name := start(db).q.Name
	err := InTx(ctx, db, nil, func(e Execer) error {
		Exec(ctx, start(e))
		f.err, f.text = nil, ""
		_, err := Exec(ctx, start(e))
		want := name + ": did not run, because the transaction has failed: " + name + ": connection lost"
		if err == nil || err.Error() != want || !errors.Is(err, broken) || f.text != "" {
			t.Errorf("got %v, ran %q", err, f.text)
		}
		if _, err := Exec(ctx, nil); err == nil {
			t.Error("a query without a constructor must be an error")
		}
		// What does not belong to the transaction runs.
		if _, err := Exec(ctx, start(db)); err != nil {
			t.Error(err)
		}
		return nil
	})
	if err == nil || err.Error() != name+": connection lost" {
		t.Error(err)
	}
}

// TestGoroutines checks that a query which is still running when the callback
// returns is waited for, and that its error counts.
func TestGoroutines(t *testing.T) {
	ctx := context.Background()
	f := &fakeDB{n: 1}
	db := sql.OpenDB(f)
	defer db.Close()
	running := make(chan struct{})
	err := InTx(ctx, db, nil, func(e Execer) error {
		go All(ctx, start(e), func(*int64) []any {
			close(running)
			time.Sleep(50 * time.Millisecond)
			return []any{new(struct{})} // cannot be read
		})
		<-running
		return nil
	})
	if err == nil || !slices.Equal(f.ended, []string{"rollback"}) {
		t.Errorf("%v, %q", err, f.ended)
	}
}

// TestQueryAfterCommit checks that a query which comes too late gets an error,
// and does not wait for ever.
func TestQueryAfterCommit(t *testing.T) {
	ctx := context.Background()
	db := sql.OpenDB(&fakeDB{})
	defer db.Close()
	var late Execer
	if err := InTx(ctx, db, nil, func(e Execer) error { late = e; return nil }); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Exec(ctx, start(late))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the query hangs")
	}
}

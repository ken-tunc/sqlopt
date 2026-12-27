package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/examples/sqlite/db/gen"
	"github.com/ken-tunc/sqlopt/examples/sqlite/internal/testdb"
)

// openWith does not wait for locks, so that a lock is an error.
func openWith(t *testing.T, settings string) *gen.DB {
	db, err := gen.Open(ctx, testdb.New(t, "db/schema.sql")+"&_pragma=busy_timeout(0)"+settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// locked reports whether another transaction is in the way, without importing
// the driver.
func locked(err error) bool {
	var e interface{ Temporary() bool }
	return errors.As(err, &e) && e.Temporary()
}

func TestReadOnly(t *testing.T) {
	db := openWith(t, "")
	add := func(q *gen.Queries) error {
		_, err := q.AddUser("ann").One(ctx)
		return err
	}
	user := must(db.AddUser("ann").One(ctx)).ID
	doc := must(db.CreateDoc(1, user, "x", "org", nil, start).One(ctx)).ID
	title := func() string { return must(db.GetDoc(1, doc).One(ctx)).Title }
	stop := errors.New("stop")
	for _, level := range [][]gen.TxOption{nil, {gen.Immediate}, {gen.Exclusive}} {
		options := append([]gen.TxOption{gen.ReadOnly}, level...)
		rename := func(q *gen.Queries) error {
			u := q.UpdateDoc(start, 1, doc)
			u.Title("changed")
			_, err := u.Exec(ctx)
			return err
		}
		if err := db.Tx(ctx, func(tx *gen.Tx) error { return add(&tx.Queries) }, options...); err == nil {
			t.Fatalf("%q: an INSERT was not refused", options)
		}
		// The caller cannot ignore the error and go on.
		if err := db.Tx(ctx, func(tx *gen.Tx) error {
			if rename(&tx.Queries) == nil {
				t.Errorf("%q: an UPDATE was not refused", options)
			}
			return nil
		}, options...); err == nil {
			t.Fatalf("%q: committed after a refused write", options)
		}
		if got := title(); got != "x" {
			t.Fatalf("%q: the title is %q", options, got)
		}

		// However it ends, the next user of the connection can write again.
		cancelled, cancel := context.WithCancel(ctx)
		for name, end := range map[string]func(){
			"commit":   func() { _ = db.Tx(ctx, func(*gen.Tx) error { return nil }, options...) },
			"rollback": func() { _ = db.Tx(ctx, func(*gen.Tx) error { return stop }, options...) },
			"panic": func() {
				defer func() { recover() }()
				_ = db.Tx(ctx, func(*gen.Tx) error { panic(stop) }, options...)
			},
			"cancel": func() {
				_ = db.Tx(cancelled, func(tx *gen.Tx) error {
					cancel()
					_, err := tx.AllDocs(1).All(cancelled)
					return err
				}, options...)
			},
		} {
			end()
			err := errors.New("not tried")
			for wait := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(wait); {
				err = db.Tx(ctx, func(tx *gen.Tx) error { return add(&tx.Queries) })
				if name != "cancel" || !locked(err) {
					break // only after a cancellation, database/sql rolls back in the background
				}
			}
			if err != nil {
				t.Fatalf("%q, %s: %v", options, name, err)
			}
		}
		cancel()
	}
}

// TestLocks looks at what others can do while a transaction is open.
func TestLocks(t *testing.T) {
	const wal, deferred = "&_pragma=journal_mode(wal)", "&_txlock=deferred"
	for _, c := range []struct {
		settings    string
		options     []gen.TxOption
		read, write bool // by others
	}{
		{"", nil, true, false},
		{deferred, nil, true, true},
		{"", []gen.TxOption{gen.Immediate}, true, false},
		{deferred, []gen.TxOption{gen.Immediate}, true, false},
		{deferred, []gen.TxOption{gen.Exclusive}, false, false},
		{"", []gen.TxOption{gen.Exclusive}, false, false},
		{wal, []gen.TxOption{gen.Exclusive}, true, false},
		{"", []gen.TxOption{gen.ReadOnly}, true, true},
		{wal, []gen.TxOption{gen.ReadOnly}, true, true},
		{"", []gen.TxOption{gen.ReadOnly, gen.Immediate}, true, false},
		{"", []gen.TxOption{gen.Exclusive, gen.ReadOnly}, false, false},
	} {
		db := openWith(t, c.settings)
		// These run outside of the transaction on purpose.
		read := func() error { _, err := db.AllDocs(1).All(ctx); return err }
		write := func() error { _, err := db.AddUser("bob").One(ctx); return err }
		if err := db.Tx(ctx, func(*gen.Tx) error {
			for _, x := range []struct {
				name string
				err  error
				ok   bool
			}{{"read", read(), c.read}, {"write", write(), c.write}} {
				if x.ok && x.err != nil || !x.ok && !locked(x.err) {
					t.Errorf("%s %q: %s: %v", c.settings, c.options, x.name, x.err)
				}
			}
			return nil
		}, c.options...); err != nil {
			t.Errorf("%s %q: %v", c.settings, c.options, err)
		}
	}
}

// TestReadOnlySnapshot checks that all queries of a transaction see the same
// state, although others can write in WAL mode.
func TestReadOnlySnapshot(t *testing.T) {
	db := openWith(t, "&_pragma=journal_mode(wal)")
	user := must(db.AddUser("ann").One(ctx)).ID
	other := func() { must(db.CreateDoc(1, user, "x", "org", nil, start).One(ctx)) }
	other()
	if err := db.Tx(ctx, func(tx *gen.Tx) error {
		before := len(must(tx.AllDocs(1).All(ctx)))
		other()
		if after := len(must(tx.AllDocs(1).All(ctx))); before != 1 || after != 1 {
			t.Errorf("%d documents, then %d", before, after)
		}
		return nil
	}, gen.ReadOnly); err != nil {
		t.Fatal(err)
	}
	if n := len(must(db.AllDocs(1).All(ctx))); n != 2 {
		t.Errorf("%d documents", n)
	}
}

// TestBadOptions checks that a wrong combination stops before anything runs.
func TestBadOptions(t *testing.T) {
	db := open(t)
	for _, options := range [][]gen.TxOption{{gen.Immediate, gen.Exclusive}, {gen.ReadOnly, ""}, {"IMMEDIATE"}} {
		err := db.Tx(ctx, func(*gen.Tx) error {
			t.Errorf("%q: the transaction started", options)
			return nil
		}, options...)
		if err == nil {
			t.Errorf("%q: no error", options)
		}
	}
}

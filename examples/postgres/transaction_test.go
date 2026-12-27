package app

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/ken-tunc/sqlopt/examples/postgres/db/gen"
	"github.com/ken-tunc/sqlopt/examples/postgres/internal/testdb"
)

// sqlState returns the SQLSTATE of an error, without importing the driver.
func sqlState(err error) string {
	var e interface{ SQLState() string }
	if errors.As(err, &e) {
		return e.SQLState()
	}
	return ""
}

func TestReadOnly(t *testing.T) {
	db := open(t)
	user := must(db.AddUser("ann").One(ctx)).ID
	add := func(q *gen.TenantQueries) error {
		_, err := q.CreateDoc(user, "x", "org", nil, nil).One(ctx)
		return err
	}
	count := func() int { return len(must(db.ForTenant(1).AllDocs().All(ctx))) }
	stop := errors.New("stop")
	for _, level := range [][]gen.TxOption{nil, {gen.ReadCommitted}, {gen.RepeatableRead}, {gen.Serializable}} {
		before := count()
		options := append([]gen.TxOption{gen.ReadOnly}, level...)
		err := db.Tx(ctx, func(tx *gen.Tx) error { return add(&tx.ForTenant(1).TenantQueries) }, options...)
		if sqlState(err) != "25006" { // read_only_sql_transaction
			t.Fatalf("%q: a write was not refused: %v", options, err)
		}
		// The error of a write cannot be swallowed either.
		if err := db.Tx(ctx, func(tx *gen.Tx) error { add(&tx.ForTenant(1).TenantQueries); return nil }, options...); err == nil {
			t.Fatalf("%q: committed after a refused write", options)
		}
		for _, want := range []error{nil, stop} {
			err := db.Tx(ctx, func(tx *gen.Tx) error {
				must(tx.ForTenant(1).AllDocs().All(ctx))
				return want
			}, options...)
			if err != want {
				t.Fatalf("%q: %v", options, err)
			}
			// The next user of the connection can write again.
			if err := db.Tx(ctx, func(tx *gen.Tx) error { return add(&tx.ForTenant(1).TenantQueries) }, level...); err != nil {
				t.Fatalf("%q: %v", level, err)
			}
		}
		if after := count(); after != before+2 {
			t.Fatalf("%q: %d documents, then %d", options, before, after)
		}
	}
}

// TestIsolation looks at what each level lets a transaction see of another one
// that commits in the meantime, whatever the database is configured to use.
func TestIsolation(t *testing.T) {
	dsn := testdb.New(t, "db/schema.sql")
	for _, c := range []struct {
		standard  string // default_transaction_isolation
		options   []gen.TxOption
		sees      bool // what was committed after the first query
		overwrite bool // a row that has changed since
		skew      bool // both of two transactions that each rely on what the other changes
	}{
		{"", nil, true, true, true},
		{"serializable", nil, false, false, false},
		{"serializable", []gen.TxOption{gen.ReadOnly}, false, false, false},
		{"serializable", []gen.TxOption{gen.ReadCommitted}, true, true, true},
		{"serializable", []gen.TxOption{gen.RepeatableRead}, false, false, true},
		{"", []gen.TxOption{gen.RepeatableRead}, false, false, true},
		{"", []gen.TxOption{gen.Serializable}, false, false, false},
	} {
		t.Run(c.standard+"/"+name(c.options), func(t *testing.T) {
			dsn := dsn
			if c.standard != "" {
				u, err := url.Parse(dsn)
				if err != nil {
					t.Fatal(err)
				}
				q := u.Query() // SQLOPT_DSN can have settings of its own
				q.Set("default_transaction_isolation", c.standard)
				u.RawQuery = q.Encode()
				dsn = u.String()
			}
			db, err := gen.Open(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			user := must(db.AddUser("ann").One(ctx)).ID
			create := func(q *gen.TenantQueries) gen.DocumentID {
				return must(q.CreateDoc(user, "x", "org", nil, nil).One(ctx)).ID
			}
			rename := func(q *gen.TenantQueries, id gen.DocumentID) error {
				u := q.UpdateDoc(id)
				u.Title("y")
				_, err := u.Exec(ctx)
				return err
			}
			doc := create(&db.ForTenant(1).TenantQueries)

			// These run outside of the transaction on purpose.
			other := func() { create(&db.ForTenant(1).TenantQueries) }
			change := func() error { return rename(&db.ForTenant(1).TenantQueries, doc) }

			err = db.Tx(ctx, func(tx *gen.Tx) error {
				before := len(must(tx.ForTenant(1).AllDocs().All(ctx)))
				other()
				if after := len(must(tx.ForTenant(1).AllDocs().All(ctx))); (after > before) != c.sees {
					t.Errorf("%d documents, then %d", before, after)
				}
				return nil
			}, c.options...)
			if err != nil {
				t.Error(err)
			}
			for _, o := range c.options {
				if o == gen.ReadOnly {
					return
				}
			}

			check := func(what string, err error, ok bool) {
				if ok && err != nil || !ok && sqlState(err) != "40001" { // serialization_failure
					t.Errorf("%s: %v", what, err)
				}
			}
			check("overwrite", db.Tx(ctx, func(tx *gen.Tx) error {
				must(tx.ForTenant(1).AllDocs().All(ctx))
				if err := change(); err != nil {
					return err
				}
				return rename(&tx.ForTenant(1).TenantQueries, doc)
			}, c.options...), c.overwrite)

			// Both count the documents and then add one, so in no order of the
			// two do both see the same number.
			var inner error
			second := func() {
				inner = db.Tx(ctx, func(tx *gen.Tx) error {
					must(tx.ForTenant(1).AllDocs().All(ctx))
					create(&tx.ForTenant(1).TenantQueries)
					return nil
				}, c.options...)
			}
			outer := db.Tx(ctx, func(tx *gen.Tx) error {
				must(tx.ForTenant(1).AllDocs().All(ctx))
				second()
				_, err := tx.ForTenant(1).CreateDoc(user, "x", "org", nil, nil).One(ctx)
				return err
			}, c.options...)
			check("write skew, first", inner, true)
			check("write skew, second", outer, c.skew)
		})
	}
}

func name(options []gen.TxOption) string {
	s := "default"
	for _, o := range options {
		s += "+" + string(o)
	}
	return s
}

// TestBadOptions checks that a wrong combination stops before anything runs.
func TestBadOptions(t *testing.T) {
	db := open(t)
	for _, options := range [][]gen.TxOption{{gen.Serializable, gen.RepeatableRead}, {gen.ReadOnly, ""}, {"SERIALIZABLE"}} {
		err := db.Tx(context.Background(), func(*gen.Tx) error {
			t.Errorf("%q: the transaction started", options)
			return nil
		}, options...)
		if err == nil {
			t.Errorf("%q: no error", options)
		}
	}
}

// TestTenant keeps two tenants apart, alone and together in one transaction.
func TestTenant(t *testing.T) {
	db := open(t)
	user := must(db.AddUser("ann").One(ctx)).ID
	one, two := db.ForTenant(1), db.ForTenant(2)
	var first, second gen.DocumentID
	err := db.Tx(ctx, func(tx *gen.Tx) error {
		first = must(tx.ForTenant(1).CreateDoc(user, "first", "org", nil, nil).One(ctx)).ID
		second = must(tx.ForTenant(2).CreateDoc(user, "second", "org", nil, nil).One(ctx)).ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	err = one.Tx(ctx, func(tx *gen.TenantTx) error {
		if got := must(tx.GetDoc(first).One(ctx)); got.OrgID != 1 || got.Title != "first" {
			t.Errorf("%+v", got)
		}
		if _, err := tx.GetDoc(second).One(ctx); !errors.Is(err, gen.ErrNoRows) {
			t.Errorf("a document of another tenant: %v", err)
		}
		must(tx.CreateDoc(user, "x", "org", nil, nil).One(ctx))
		return stop
	})
	if err != stop {
		t.Fatal(err)
	}
	if n, m := len(must(one.AllDocs().All(ctx))), len(must(two.AllDocs().All(ctx))); n != 1 || m != 1 {
		t.Errorf("%d and %d documents, want one each", n, m)
	}
	// A lost ID is not a tenant without documents.
	if _, err := db.ForTenant(0).AllDocs().All(ctx); err == nil || errors.Is(err, gen.ErrNoRows) {
		t.Errorf("no tenant: %v", err)
	}
}

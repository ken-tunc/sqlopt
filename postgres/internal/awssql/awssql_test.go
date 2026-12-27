// Package awssql runs generated code on the AWS Advanced Go Wrapper, a driver
// around pgx. It has no Aurora cluster: a plugin plays the failover.
package awssql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	awsdriver "github.com/aws/aws-advanced-go-wrapper/awssql/v2/driver"
	"github.com/aws/aws-advanced-go-wrapper/awssql/v2/driver_infrastructure"
	"github.com/aws/aws-advanced-go-wrapper/awssql/v2/error_util"
	"github.com/aws/aws-advanced-go-wrapper/awssql/v2/plugins"
	"github.com/aws/aws-advanced-go-wrapper/awssql/v2/utils"
	"github.com/jackc/pgx/v5/stdlib"

	_ "github.com/ken-tunc/sqlopt/examples/postgres" // tested by TestSuites
	"github.com/ken-tunc/sqlopt/internal/property"
	"github.com/ken-tunc/sqlopt/postgres/internal/awssql/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

var ctx = context.Background()

// TestSuites runs the tests of other packages once more, with this driver in
// their generated code.
func TestSuites(t *testing.T) {
	if os.Getenv("SQLOPT_DSN") == "" {
		t.Skip("SQLOPT_DSN is not set")
	}
	tmp := t.TempDir()
	replace := map[string]string{}
	pkgs := []string{
		"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip",
		"github.com/ken-tunc/sqlopt/postgres/internal/rowsecurity",
		"github.com/ken-tunc/sqlopt/examples/postgres",
	}
	for i, file := range []string{"../roundtrip/gen/db.go", "../rowsecurity/gen/db.go", "../../../examples/postgres/db/gen/db.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(src)
		for _, c := range [][2]string{
			{`"github.com/jackc/pgx/v5/stdlib"`, `"github.com/aws/aws-advanced-go-wrapper/pgx-driver"`},
			{`sql.Open("pgx", dsn)`, `sql.Open("awssql-pgx", dsn)`},
		} {
			if strings.Count(text, c[0]) != 1 {
				t.Fatalf("%s: %s is not there once", file, c[0])
			}
			text = strings.Replace(text, c[0], c[1], 1)
		}
		abs, err := filepath.Abs(file)
		if err != nil {
			t.Fatal(err)
		}
		replace[abs] = filepath.Join(tmp, string(rune('a'+i))+".go")
		if err := os.WriteFile(replace[abs], []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	overlay, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(tmp, "overlay.json")
	if err := os.WriteFile(file, overlay, 0o644); err != nil {
		t.Fatal(err)
	}
	// TestReadOnly of the example expects the error of PostgreSQL; see TestReadOnly here.
	if out, err := exec.Command("go", append([]string{"test", "-overlay", file, "-skip", "^TestReadOnly$"}, pkgs...)...).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestTransactions(t *testing.T) {
	db, err := sql.Open("awssql-pgx", testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() }) // before the database is dropped
	property.Transactions(t, db, "$")
}

// withPlugins sets the plugins of the wrapper, or leaves its default if there are
// none. The DSN can have other settings already.
func withPlugins(t *testing.T, dsn, plugins string) string {
	t.Helper()
	if plugins == "" {
		return dsn
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("plugins", plugins)
	u.RawQuery = q.Encode()
	return u.String()
}

// TestReadOnly checks that a write in a read-only transaction fails. With its
// default plugins the wrapper takes that for a sign that the writer has changed. It
// returns an error of its own and, if there is no cluster, gives up the connection.
func TestReadOnly(t *testing.T) {
	dsn := testdb.New(t, "schema.sql")
	for _, plugins := range []string{"", "none"} {
		db, err := gen.Open(ctx, withPlugins(t, dsn, plugins))
		if err != nil {
			t.Fatal(err)
		}
		err = db.Tx(ctx, func(tx *gen.Tx) error {
			tx.AddNote("refused").Exec(ctx)
			return nil
		}, gen.ReadOnly)
		var state interface{ SQLState() string }
		if err == nil || plugins != "" && (!errors.As(err, &state) || state.SQLState() != "25006") {
			t.Errorf("%q: %v", plugins, err)
		}
		db.Close()
	}
	db, err := gen.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if rows, err := db.AllNotes().All(ctx); err != nil || len(rows) != 0 {
		t.Error(rows, err)
	}
}

// failover does what the failover plugin of the wrapper does after it has found
// the new writer: the connection continues on another server, outside of any
// transaction, and the call that noticed it returns an error.
type failover struct {
	plugins.BaseConnectionPlugin
	service driver_infrastructure.PluginService
	dsn     string
}

const failoverCode = "testFailover"

type failoverFactory struct{ dsn string }

func (f failoverFactory) ClearCaches() {}

func (f failoverFactory) GetInstance(c driver_infrastructure.ServicesContainer, _ *utils.RWMap[string, string]) (driver_infrastructure.ConnectionPlugin, error) {
	return &failover{service: c.GetPluginService(), dsn: f.dsn}, nil
}

func (f *failover) GetPluginCode() string { return failoverCode }

func (f *failover) GetSubscribedMethods() []string { return utils.NETWORK_BOUND_METHODS }

func (f *failover) Execute(_ driver.Conn, _ string, do driver_infrastructure.ExecuteFunc, _ ...any) (any, any, bool, error) {
	a, b, ok, err := do()
	if err == nil || !f.service.IsNetworkError(err) {
		return a, b, ok, err
	}
	conn, err := (&stdlib.Driver{}).Open(f.dsn)
	if err != nil {
		return nil, nil, false, err
	}
	host, err := f.service.GetCurrentHostInfo()
	if err != nil {
		return nil, nil, false, err
	}
	if err := f.service.SetCurrentConnection(conn, host, nil); err != nil {
		return nil, nil, false, err
	}
	return nil, nil, false, error_util.TransactionResolutionUnknownError
}

// TestFailover loses the connection in the middle of a transaction. What runs
// after that would be committed at once, on the new connection.
func TestFailover(t *testing.T) {
	dsn := testdb.New(t, "schema.sql")
	awsdriver.UsePluginFactory(failoverCode, failoverFactory{dsn})
	defer awsdriver.RemovePluginFactory(failoverCode)
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	lose := func() {
		t.Helper()
		var n int
		if err := admin.QueryRow("SELECT count(pg_terminate_backend(pid, 5000)) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()").Scan(&n); err != nil || n == 0 {
			t.Fatal(n, err)
		}
	}
	wrapped := withPlugins(t, dsn, failoverCode)

	// Without sqlopt, to see that the plugin does what it should.
	raw, err := sql.Open("awssql-pgx", wrapped)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	lose()
	if _, err := tx.Exec("INSERT INTO notes (body) VALUES ('lost')"); !errors.Is(err, error_util.TransactionResolutionUnknownError) {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO notes (body) VALUES ('escaped')"); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	raw.Close()

	db, err := gen.Open(ctx, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expect := func(want ...string) {
		t.Helper()
		rows, err := db.AllNotes().All(ctx)
		var got []string
		for _, r := range rows {
			got = append(got, r.Body)
		}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%v %v, want %v", got, err, want)
		}
	}
	expect("escaped")
	for name, end := range map[string]func(tx *gen.Tx){
		"a query": func(tx *gen.Tx) {
			tx.AddNote("noticed").Exec(ctx)
			if _, err := tx.AddNote("after").Exec(ctx); err == nil {
				t.Error("a query ran after the transaction was lost")
			}
		},
		"the commit": func(*gen.Tx) {},
	} {
		err := db.Tx(ctx, func(tx *gen.Tx) error {
			if _, err := tx.AddNote("before").Exec(ctx); err != nil {
				t.Error(err)
			}
			lose()
			end(tx)
			return nil
		})
		if !errors.Is(err, error_util.TransactionResolutionUnknownError) {
			t.Errorf("%s: %v", name, err)
		}
		expect("escaped")
	}
	if err := db.Tx(ctx, func(tx *gen.Tx) error { _, err := tx.AddNote("later").Exec(ctx); return err }); err != nil {
		t.Error(err)
	}
	expect("escaped", "later")
}

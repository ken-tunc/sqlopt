package rt

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// securityDB answers for each table with a role and three flags.
type securityDB struct {
	driver.Conn
	tables map[string][]driver.Value
}

func (f securityDB) Connect(context.Context) (driver.Conn, error) { return f, nil }
func (f securityDB) Driver() driver.Driver                        { return nil }
func (f securityDB) Close() error                                 { return nil }
func (f securityDB) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	row := f.tables[args[0].Value.(string)]
	if row == nil {
		return nil, errors.New("connection lost")
	}
	return &securityRows{row: row}, nil
}

type securityRows struct{ row []driver.Value }

func (r *securityRows) Columns() []string { return []string{"role", "exists", "active", "open"} }
func (r *securityRows) Close() error      { return nil }
func (r *securityRows) Next(dest []driver.Value) error {
	if r.row == nil {
		return io.EOF
	}
	copy(dest, r.row)
	r.row = nil
	return nil
}

func TestCheckRowSecurity(t *testing.T) {
	db := sql.OpenDB(securityDB{tables: map[string][]driver.Value{
		"good": {"app", true, true, false}, "missing": {"app", false, false, false}, "ignored": {"app", true, false, false}, "open": {"app", true, true, true},
	}})
	defer db.Close()
	if err := CheckRowSecurity(context.Background(), db, []string{"good", "good"}); err != nil {
		t.Error(err)
	}
	err := CheckRowSecurity(context.Background(), db, []string{"lost", "missing", "good", "ignored", "open"})
	if err == nil {
		t.Fatal("no error")
	}
	want := []string{"row-level security of lost: connection lost", "table missing does not exist", "row-level security of ignored does not apply to the role app;", "row-level security of open has a policy for the role app that is always true"}
	lines := strings.Split(err.Error(), "\n")
	for i := range max(len(want), len(lines)) {
		if i >= len(want) || i >= len(lines) || !strings.HasPrefix(lines[i], want[i]) {
			t.Fatalf("got %q, want %q", lines, want)
		}
	}
}

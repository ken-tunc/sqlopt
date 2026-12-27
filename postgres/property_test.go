package postgres

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/property"
)

func database(s *session) property.DB {
	return property.DB{Dialect: Dialect{}, Session: s, Run: func(sql string, args []any) ([][]string, error) {
		rows, err := s.conn.Query(ctx, sql, append([]any{pgx.QueryExecModeExec}, args...)...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]string, error) {
			v, err := row.Values()
			line := make([]string, len(v))
			for i, x := range v {
				if line[i] = fmt.Sprint(x); x == nil {
					line[i] = "NULL"
				}
			}
			return line, err
		})
	}}
}

func read(s *session, src string, require map[string]string) (*check.Result, error) {
	return database(s).Read(src, require)
}

func opener(t *testing.T) func(ddl string) property.DB {
	return func(ddl string) property.DB {
		s := open(t, ddl)
		// Compiling a query takes longer than running it on a few rows.
		if _, err := s.conn.Exec(ctx, "SET jit = off"); err != nil {
			t.Fatal(err)
		}
		return database(s)
	}
}

func TestConditions(t *testing.T)  { property.Conditions(t, opener(t)) }
func TestStatements(t *testing.T)  { property.Statements(t, opener(t)) }
func TestPermissions(t *testing.T) { property.Permissions(t, opener(t)) }
func TestWhole(t *testing.T)       { property.Whole(t, opener(t)) }
func TestNulls(t *testing.T)       { property.Nulls(t, opener(t)) }
func TestSmall(t *testing.T)       { property.Small(t, opener) }
func TestWrites(t *testing.T)      { property.Writes(t, opener) }
func TestFilters(t *testing.T)     { property.Filters(t, opener(t)) }
func TestUnconnected(t *testing.T) { property.Unconnected(t, opener(t)) }
func TestConnections(t *testing.T) { property.Connections(t, opener(t)) }
func TestChildren(t *testing.T)    { property.Children(t, opener(t), false) }

// TestGuardedChildren leaves the tenant of docs to row-level security.
func TestGuardedChildren(t *testing.T) {
	property.Children(t, func(ddl string) property.DB {
		d := opener(t)(ddl + `ALTER TABLE docs ENABLE ROW LEVEL SECURITY;
			CREATE POLICY tenant ON docs USING (org = 1);`)
		if table := d.Session.Catalog().Table("docs"); !table.Guarded {
			t.Fatal("docs is not guarded")
		}
		run := d.Run
		d.Run = func(sql string, args []any) ([][]string, error) {
			if _, err := run("SET ROLE pg_read_all_data", nil); err != nil { // superusers see everything
				return nil, err
			}
			rows, err := run(sql, args)
			_, reset := run("RESET ROLE", nil)
			return rows, errors.Join(err, reset)
		}
		return d
	}, true)
}
func TestChildWrites(t *testing.T) { property.ChildWrites(t, opener(t)) }

func open(t *testing.T, ddl string) *session {
	t.Helper()
	s, err := Dialect{DSN: dsn(t)}.Open(ctx, ddl)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s.(*session)
}

func TestTransactions(t *testing.T) {
	u, err := url.Parse(dsn(t))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + open(t, "CREATE TABLE unused (id int)").name
	driver, _, _ := Dialect{}.Driver()
	db, err := sql.Open(driver, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() }) // before the database is dropped
	property.Transactions(t, db, Dialect{}.Placeholder())
}

// Package rowsecurity runs generated code on tables that PostgreSQL protects
// itself, with row-level security.
package rowsecurity

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/postgres/internal/rowsecurity/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

var ctx = context.Background()

// member is a role that every server has. The tests connect as a superuser, for
// whom no policy counts, and take this role instead. It has no BYPASSRLS.
const member = "pg_monitor"

func setup(t *testing.T) (dsn string, admin *sql.DB) {
	dsn = testdb.New(t, "schema.sql")
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	run(t, admin, "GRANT ALL ON ALL TABLES IN SCHEMA public TO "+member)
	return dsn, admin
}

func run(t *testing.T, db *sql.DB, sql string) {
	t.Helper()
	if _, err := db.Exec(sql); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dsn, role string) *gen.DB {
	t.Helper()
	if role != "" {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("role", role)
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	db, err := gen.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestTenants(t *testing.T) {
	dsn, _ := setup(t)
	db := open(t, dsn, member)
	if err := db.Check(ctx); err != nil {
		t.Fatal(err)
	}
	as := func(org gen.OrgID, fn func(tx *gen.Tx) error) error {
		return db.Tx(ctx, func(tx *gen.Tx) error {
			if _, err := tx.SetOrg(int64(org)).One(ctx); err != nil {
				return err
			}
			return fn(tx)
		})
	}
	docs := map[gen.OrgID]gen.DocumentID{}
	for org := gen.OrgID(1); org <= 2; org++ {
		if err := as(org, func(tx *gen.Tx) error {
			d, err := tx.AddDocument(org, "a").One(ctx)
			if err != nil {
				return err
			}
			docs[org] = d.ID
			_, err = tx.AddAttachment(d.ID, "b").One(ctx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	for org := gen.OrgID(1); org <= 2; org++ {
		if err := as(org, func(tx *gen.Tx) error {
			d, err1 := tx.Documents().All(ctx)
			a, err2 := tx.Attachments().All(ctx)
			if len(d) != 1 || len(a) != 1 || d[0].ID != docs[org] || a[0].DocumentID != docs[org] {
				t.Errorf("tenant %d sees %v and %v", org, d, a)
			}
			return errors.Join(err1, err2)
		}); err != nil {
			t.Fatal(err)
		}
	}
	err := as(1, func(tx *gen.Tx) error {
		_, err := tx.AddAttachment(docs[2], "planted").One(ctx)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "null value in column \"document_id\"") {
		t.Errorf("an attachment for the document of another tenant: %v", err)
	}
	if d, err := db.Documents().All(ctx); err == nil {
		t.Errorf("without a tenant: %v", d)
	}
}

// TestCheck finds every way in which PostgreSQL ignores policies without a word.
func TestCheck(t *testing.T) {
	for _, c := range []struct{ name, role, change, want string }{
		{"superuser", "", "", `row-level security of documents does not apply to the role `},
		{"member", member, "", ""},
		{"owner", member, "ALTER TABLE documents OWNER TO " + member, "row-level security of documents does not apply to the role " + member},
		{"owner with FORCE", member, "ALTER TABLE documents OWNER TO " + member + "; ALTER TABLE documents FORCE ROW LEVEL SECURITY", ""},
		{"switched off", member, "ALTER TABLE documents DISABLE ROW LEVEL SECURITY", "does not apply"},
		{"always true", member, "CREATE POLICY more ON documents USING (true)", "row-level security of documents has a policy for the role " + member + " that is always true"},
		{"always true for writing", member, "CREATE POLICY more ON documents FOR INSERT WITH CHECK (true)", "is always true"},
		{"always true for this role", member, "CREATE POLICY more ON documents TO " + member + " USING (true)", "is always true"},
		{"always true for a role that this one belongs to", member, "CREATE POLICY more ON documents TO pg_read_all_stats USING (true)", "is always true"},
		{"always true for another role", member, "CREATE POLICY more ON documents TO pg_signal_backend USING (true)", ""},
		{"always true, but limited", member, "CREATE POLICY more ON documents USING (true); CREATE POLICY less ON documents AS RESTRICTIVE USING (org_id = 1)", ""},
		{"limited for writing only", member, "CREATE POLICY more ON documents USING (true); CREATE POLICY less ON documents AS RESTRICTIVE FOR UPDATE USING (org_id = 1)", "is always true"},
		{"limited for new rows only", member, "CREATE POLICY more ON documents USING (true); CREATE POLICY less ON documents AS RESTRICTIVE WITH CHECK (org_id = 1)", "is always true"},
		{"limited for old rows only", member, "CREATE POLICY more ON documents USING (true); CREATE POLICY less ON documents AS RESTRICTIVE USING (org_id = 1) WITH CHECK (true)", "is always true"},
		{"limited by nothing", member, "CREATE POLICY more ON documents USING (true); CREATE POLICY less ON documents AS RESTRICTIVE USING (true)", "is always true"},
		{"limited for another role", member, "CREATE POLICY more ON documents USING (true); CREATE POLICY less ON documents AS RESTRICTIVE TO pg_signal_backend USING (org_id = 1)", "is always true"},
		{"no table", member, "DROP TABLE documents CASCADE", "table documents does not exist"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dsn, admin := setup(t)
			if c.change != "" {
				run(t, admin, c.change)
			}
			err := open(t, dsn, c.role).Check(ctx)
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("got %v, want %q", err, c.want)
			}
		})
	}
}

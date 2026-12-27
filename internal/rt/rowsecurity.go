package rt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// rowSecurity asks whether the policies of a table choose the rows for the role
// of this connection. They do not for superusers, for roles with BYPASSRLS and,
// without FORCE ROW LEVEL SECURITY, for the owner of the table. A policy that is
// always true lets everything through, unless a restrictive one limits it.
const rowSecurity = `SELECT current_user::text, t.oid IS NOT NULL, coalesce(row_security_active(t.oid), false),
	EXISTS (SELECT 1 FROM mine WHERE polpermissive AND 'true' IN (used, checked))
		AND NOT EXISTS (SELECT 1 FROM mine WHERE NOT polpermissive AND polcmd = '*' AND used NOT IN ('', 'true') AND checked <> 'true')
	FROM (SELECT to_regclass($1)::oid AS oid) t`

const policies = `WITH mine AS (
	SELECT polpermissive, polcmd, coalesce(pg_get_expr(polqual, polrelid), '') AS used, coalesce(pg_get_expr(polwithcheck, polrelid), '') AS checked
	FROM pg_policy WHERE polrelid = to_regclass($1)
	AND EXISTS (SELECT 1 FROM unnest(polroles) r WHERE CASE WHEN r = 0 THEN true ELSE pg_has_role(r, 'USAGE') END)
) `

// CheckRowSecurity fails if one of the tables would show rows that its policies
// hide from others.
func CheckRowSecurity(ctx context.Context, db *sql.DB, tables []string) error {
	var errs []error
	for _, table := range tables {
		var role string
		var exists, active, open bool
		err := db.QueryRowContext(ctx, policies+rowSecurity, table).Scan(&role, &exists, &active, &open)
		switch {
		case err != nil:
			err = fmt.Errorf("row-level security of %s: %w", table, err)
		case !exists:
			err = fmt.Errorf("table %s does not exist", table)
		case !active:
			err = fmt.Errorf("row-level security of %s does not apply to the role %s; use a role that is no superuser, has no BYPASSRLS and does not own the table, or set FORCE ROW LEVEL SECURITY", table, role)
		case open:
			err = fmt.Errorf("row-level security of %s has a policy for the role %s that is always true", table, role)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

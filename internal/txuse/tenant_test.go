package txuse

import (
	"slices"
	"strings"
	"testing"
)

func TestTenants(t *testing.T) {
	const found = "ForTenant chooses the tenant, which only the packages under tenant_from may do; take a *TenantDB or *TenantTx as a parameter instead"
	src := header + `
type chooser interface{ ForTenant(int) *gen.TenantDB }
type inTx interface{ ForTenant(int) *gen.TenantTx }
type harmless interface{ ForTenant(int) (string, error) }
type mine struct{}
func (mine) ForTenant(int) *gen.TenantDB { return nil }
func ForTenant(int) *gen.TenantDB { return nil }
func f(tx *gen.Tx, c chooser, i inTx, h harmless, d struct{ *gen.DB }) {
	use(db.ForTenant(1)) // found
	use(tx.ForTenant(1)) // found
	use(db.ForTenant) // found
	use((*gen.DB).ForTenant) // found
	use(c.ForTenant(1)) // found
	use(i.ForTenant(1)) // found
	use(chooser.ForTenant) // found
	use(d.ForTenant(1)) // found
	h.ForTenant(1)
	use(mine{}.ForTenant(1), ForTenant(1))
	use(db.Get(1))
}
func g[T chooser](x T) *gen.TenantDB {
	return x.ForTenant(1) // found
}
type anyChooser[T any] interface{ ForTenant(int) T }
func h[T any](x anyChooser[T]) T {
	return x.ForTenant(1) // found
}
`
	var want []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasSuffix(line, "// found") {
			want = append(want, found)
		}
	}
	got := findWith(t, Tenants, src)
	lines := strings.Split(src, "\n")
	for i, g := range got {
		at, msg, _ := strings.Cut(g, ": ")
		n := 0
		for _, c := range at {
			n = 10*n + int(c-'0')
		}
		if !strings.HasSuffix(lines[n-1], "// found") {
			t.Errorf("%s: %s", g, lines[n-1])
		}
		got[i] = msg
	}
	if !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

// TestTenantTransactions checks that Find knows the types for one tenant.
func TestTenantTransactions(t *testing.T) {
	const outside = " runs outside the transaction; use tx"
	for _, c := range []struct{ body, want string }{
		{"use(tx.Get(1), tx.Doc())", ""},
		{"use(&tx.TenantQueries)", ""},
		{"use(org.Doc())", "org" + outside},
		{"use(org.Tx(nil))", "org" + outside},
		{"use(db.Get(1))", "db" + outside},
		{"use(alien.Doc())", "alien does not come from tx, so it can run outside the transaction"},
	} {
		src := header + "var alien *gen.TenantTx\nfunc do(org *gen.TenantDB) error {\nreturn org.Tx(func(tx *gen.TenantTx) error {\n" + c.body + "\nreturn nil })\n}\n"
		got := find(t, src)
		if c.want == "" && len(got) > 0 || c.want != "" && (len(got) != 1 || !strings.HasSuffix(got[0], ": "+c.want)) {
			t.Errorf("%s\n got %q\nwant %q", c.body, got, c.want)
		}
	}
	src := header + "func do() error {\nreturn db.Tx(func(tx *gen.Tx) error {\norg := tx.ForTenant(1)\nuse(org.Doc())\nuse(db.ForTenant(1).Doc())\nreturn nil })\n}\n"
	if got := find(t, src); len(got) != 1 || !strings.HasSuffix(got[0], ": db"+outside) {
		t.Errorf("%q", got)
	}
}

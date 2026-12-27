package property

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/model"
)

// Nulls runs queries with outer joins in any order and nesting on tables without
// NULLs. A result column that is not said to be a pointer must never be NULL. The
// theorem about this is in proofs/Nulls.lean. This shows that databases join in the
// way that its model does, and that they accept its SQL.
func Nulls(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	r := rand.New(rand.NewSource(12))
	worlds, n := 10, 150
	if testing.Short() {
		worlds, n = 1, 60
	}
	accepted, notNull, nulls := 0, 0, 0
	for range worlds {
		d := open(model.NullSchema(r))
		lite := d.Dialect.Lex().BareColumns
		for range n {
			src := model.NewNulls(r, lite).SQL
			if strings.Count(src, "@opt") > 5 {
				continue // too many combinations to prepare
			}
			res, err := d.Read(src, nil)
			if err != nil {
				if !strings.Contains(err.Error(), "marker") && !strings.Contains(err.Error(), "cannot tell the type") {
					t.Fatalf("%v\n%s", err, src)
				}
				continue
			}
			accepted++
			q := res.Template(d.Dialect.Placeholder())
			for range len(q.Frags) {
				on, _ := shape(r, q)
				for _, line := range d.execute(t, q, on, nil, nil) {
					for i, v := range line {
						switch {
						case v == "NULL" && res.Columns[i].NotNull:
							t.Fatalf("column %d is NULL\n%s", i, src)
						case v == "NULL":
							nulls++
						case res.Columns[i].NotNull:
							notNull++
						}
					}
				}
			}
		}
	}
	t.Logf("%d accepted, %d values said to be never NULL, %d NULL", accepted, notNull, nulls)
	if accepted < worlds*n/2 || notNull < accepted || nulls < accepted/4 {
		t.Error("the queries show too little")
	}
}

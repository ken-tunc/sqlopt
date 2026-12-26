package property

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/model"
)

// Whole runs the queries of package model on two databases that differ only in
// rows of other tenants. The theorems about whole queries say:
//   - G7: the results are the same;
//   - G3 to G5: forgetting a name that marks conditions of an OR adds no row.
//
// It also shows that the databases accept the SQL which the model stands for.
func Whole(t *testing.T, open func(ddl string) DB) {
	parallel(t)
	r := rand.New(rand.NewSource(4))
	worlds, n := 4, 1000
	if testing.Short() {
		worlds, n = 1, 60
	}
	accepted, rows, forgotten, gone := 0, 0, 0, 0
	for range worlds {
		all, own := model.Rows(r)
		d, alone := open(all), open(own)
		for range n {
			w := model.NewWhole(r, true)
			if strings.Count(w.SQL, "@opt") > 8 {
				continue // too many combinations to prepare
			}
			res, err := d.Read(w.SQL, model.Listed)
			if err != nil {
				if strings.Contains(err.Error(), "the database") || strings.Contains(err.Error(), "invalid with") {
					t.Fatalf("%v\n%s", err, w.SQL)
				}
				continue
			}
			accepted++
			q := res.Template(d.Dialect.Placeholder())
			run := func(d DB, on []bool) []string {
				var out []string
				for _, line := range d.execute(t, q, on, nil, map[string]any{"org": 1}) {
					out = append(out, strings.Join(line, " "))
				}
				slices.Sort(out)
				return out
			}
			on, _ := shape(r, q)
			full := run(d, on)
			rows += len(full)
			if got := run(alone, on); !slices.Equal(got, full) {
				t.Fatalf("rows of others matter: %v with them, %v without\n%s\n%s", full, got, w.SQL, all)
			}
			if w.Limited || w.Counted {
				continue
			}
			for i := range on {
				if !on[i] || !slices.Contains(w.Or, q.Frags[i].Name[1:]) {
					continue
				}
				less := slices.Clone(on)
				less[i] = false
				for j := range less { // parents come first
					less[j] = less[j] && (q.Frags[j].Parent == 0 || less[q.Frags[j].Parent])
				}
				forgotten++
				fewer := run(d, less)
				gone += len(full) - len(fewer)
				for _, line := range fewer {
					if !slices.Contains(full, line) {
						t.Fatalf("without %s, the row %s appears\n%s\n%s", q.Frags[i].Name, line, w.SQL, all)
					}
				}
			}
		}
	}
	t.Logf("%d accepted, %d rows; %d names forgotten, %d rows gone", accepted, rows, forgotten, gone)
	if accepted < worlds*n/20 || rows < accepted/4 || forgotten < accepted/20 || !testing.Short() && gone == 0 {
		t.Error("the queries show too little")
	}
}

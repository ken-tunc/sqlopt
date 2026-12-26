package query_test

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/model"
	"github.com/ken-tunc/sqlopt/internal/query"
)

// TestAgainstModelOfQueries compares the rules for whole queries with those that
// proofs/Query.lean is about. G7 has to agree in both directions. A query that
// passes the other rules must be one for which forgetting a condition of an OR
// never adds rows; the other way round, sqlopt may reject more.
func TestAgainstModelOfQueries(t *testing.T) {
	has := func(table, column string) bool { return model.Listed[table] == column || column == "a" }
	model.Compare(t, 20000, func(r *rand.Rand) (line, got string, ok bool) {
		w := model.NewWhole(r, false)
		read := func(require map[string]string) (*query.Query, error) {
			qs, err := query.Parse("q.sql", "-- name: Q :many\n"+w.SQL, query.Options{Require: require})
			if err != nil {
				return nil, err
			}
			return qs[0], nil
		}
		q, err := read(nil)
		if err != nil || q.Aggregates(map[string]bool{"count": true, "max": true}, has) != nil {
			return "", "", false
		}
		_, err = read(model.Listed)
		if err != nil && !strings.Contains(err.Error(), "needs the condition") {
			t.Fatalf("%v\n%s", err, w.SQL)
		}
		return "Q|" + strings.Join(w.Or, " ") + "|" + strings.TrimSpace(w.Tree) + "|" + strings.ReplaceAll(w.SQL, "\n", " "), fmt.Sprintf("%v true", err == nil), true
	})
}

package query

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

var reParam = regexp.MustCompile(`:[a-z]+[0-9]*`)

// FuzzParse feeds arbitrary text. Parse must not panic, and what it accepts
// must render, keep every token when everything is selected, and pass every
// check again for any selection.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		sql(docs, "@opt A", "AND (d.a = :a", "@opt B", "OR EXISTS (SELECT 1 FROM u))"),
		sql("WITH w AS (SELECT 1 FROM t", "@opt J", "JOIN u ON u.id = t.id", "@opt K", "AND u.a = 1 WHERE t.a) SELECT 1 FROM w ORDER BY", "@sort S", "w.a DESC NULLS LAST, w.b"),
		sql("UPDATE t SET", "@opt A", "a = 1,", "@opt B", "b = $$x$$ WHERE t.id = :id AND t.a BETWEEN 1 AND 2"),
		"INSERT INTO docs AS d (id) VALUES (E'\\'') ON CONFLICT (id) DO UPDATE SET x = 1 WHERE d.org_id = excluded.org_id",
		"DELETE FROM t USING u WHERE t.id = :id /* c */ -- c",
		sql("SELECT x.count FROM (SELECT count(*) FROM t WHERE", "@opt A", "t.a", "@opt B", "OR t.b) x"),
		"SELECT 1 FROM (a.(b))", "SELECT 1 FROM (f(1) WITH (a))",
		"SELECT CASE WHEN a THEN b END, x[1] FROM (t NATURAL JOIN u) EXCEPT ALL (VALUES (1));",
	} {
		f.Add(s, int64(1))
	}
	f.Fuzz(func(t *testing.T, src string, seed int64) {
		// No crash in the other dialect either.
		lite := LexOptions{Backticks: true, Brackets: true, QuestionParams: true, FoldQuoted: true, BareColumns: true}
		if qs, err := Parse("q.sql", "-- name: Q :many\n"+src, Options{Lex: lite, Require: pg.Require}); err == nil {
			for _, q := range qs {
				q.Uses(func(table, column string) bool { return len(table) < len(column) })
				q.ResultTypes(2)
				q.MayBeNull("t", anyColumn)
				q.Aggregates(testAggregates, anyColumn)
				q.Connected(someColumns)
			}
		}
		q, err := parse(src)
		if err != nil {
			if _, ok := err.(*Error); !ok {
				t.Fatalf("error without a position: %v", err)
			}
			return
		}
		// No crash, whatever the text. facts_test.go checks the answers.
		q.Uses(func(table, column string) bool { return len(table) < len(column) })
		q.NeverNull(2)
		q.ResultTypes(2)
		q.MayBeNull("t", anyColumn)
		q.Aggregates(testAggregates, anyColumn)
		q.Connected(someColumns)
		sorts := false
		all := make([]bool, len(q.Frags))
		for i, f := range q.Frags {
			all[i] = !f.Sort
			sorts = sorts || f.Sort
		}
		text, _, err := rt.Render(q.Template(":p"), all, nil)
		if err != nil {
			t.Fatalf("everything selected: %v", err)
		}
		if a, b := tokens(t, text), tokens(t, q.Written(":p")); !sorts && a != b {
			t.Fatalf("cut changed the statement\ngot  %s\nwant %s", a, b)
		}
		r := rand.New(rand.NewSource(seed))
		for i := 0; i < 3; i++ {
			text, _, err := rt.Render(q.Template(":p"), selection(r, q), nil)
			if err != nil {
				if strings.Contains(err.Error(), "at least one value to set") {
					continue
				}
				t.Fatal(err)
			}
			if _, err := parse(text); err != nil {
				t.Fatalf("a selection breaks a rule: %v\n%s", err, text)
			}
		}
	})
}

func someColumns(table string) []string {
	return map[string][]string{"t": {"a", "id"}, "u": {"b", "id"}}[table]
}

// tokens returns the statement in a form that ignores blanks and the case of
// keywords.
func tokens(t *testing.T, s string) string {
	raws, err := lexFile("q.sql", "-- name: Q :many\n"+s, pg.Lex)
	if err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	var b strings.Builder
	for _, tok := range raws[0].toks {
		if tok.kind == tWord {
			b.WriteString(tok.id)
		} else {
			b.WriteString(tok.text)
		}
		b.WriteByte(' ')
	}
	return b.String()
}

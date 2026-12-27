package roundtrip

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

// TestReceivedText asks PostgreSQL for the text that it has received. For each
// selection there is one text, whatever the values are. That needs a driver that
// sends values apart from the text, which the proof of P11 takes for granted.
func TestReceivedText(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := rand.New(rand.NewSource(1))
	row := fill[gen.Required](r, false)
	row.AText, row.AMood = "row", gen.MoodSad
	if _, err := call(db.AddRequired, row).Interface().(*gen.AddRequiredQuery).One(ctx); err != nil {
		t.Fatal(err)
	}
	hostile := func() string {
		return pick(r, "' OR TRUE --", "'; DROP TABLE required; --", `\' OR 1=1 /*`, "$1", "$$; SELECT 1; $$", "-1", "%", text(r, 40))
	}
	type choice struct{ like, mood, always, byText, byID, textFirst, desc bool }
	texts := map[choice]string{}
	for range 2000 {
		yes := func() bool { return r.Intn(2) == 0 }
		c := choice{yes(), yes(), yes(), yes(), yes(), yes(), yes()}
		v, list := hostile(), []string{hostile(), hostile()}
		q := db.Received(v, list, hostile(), hostile(), 1+r.Int63n(100))
		if c.like {
			q.Like("x" + hostile())
		}
		if c.mood {
			q.Mood(pick(r, gen.MoodSoSo, gen.MoodAQuotedOne))
		}
		if c.always {
			q.Always(hostile())
		}
		var orders []gen.ReceivedOrder
		if c.byText {
			o := q.Sort.Text.Asc()
			if c.desc {
				o = q.Sort.Text.Desc()
			}
			orders = append(orders, o)
		}
		if c.byID {
			orders = append(orders, q.Sort.ID.Asc())
		}
		if c.textFirst {
			slices.Reverse(orders)
		}
		q.OrderBy(orders...)
		rows, err := q.All(ctx)
		if err != nil {
			t.Fatalf("%q %v: %v", v, c, err)
		}
		if !c.mood && !c.always { // no permission, no row
			if len(rows) != 0 {
				t.Fatalf("%q: %v", v, rows)
			}
			continue
		}
		if len(rows) != 1 || rows[0].Text == nil || *rows[0].Text != v || !slices.Equal(rows[0].List, list) {
			t.Fatalf("sent %q and %q, got %+v", v, list, rows)
		}
		got := rows[0].SQL
		if got == nil {
			t.Fatal("no text")
		}
		if old, ok := texts[c]; ok && old != *got {
			t.Fatalf("the text depends on the values:\n%s\n%s", old, *got)
		}
		texts[c] = *got
	}
	if len(texts) < 90 {
		t.Errorf("only %d selections", len(texts))
	}
}

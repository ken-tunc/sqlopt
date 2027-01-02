package roundtrip

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/sqlite/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/sqlite/internal/testdb"
)

// TestFullText changes random entries and searches them, with the same result as
// looking at every text in Go.
func TestFullText(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Check(ctx); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(1))
	// Words of the query language of FTS5 must be text like any other.
	words := []string{"ab", "cab", " ", `"`, "'", "*", " OR ", " NOT ", "body:", "(", "-", "検索", "文"}
	text := func(n int) string {
		out := ""
		for range 1 + r.Intn(n) {
			out += words[r.Intn(len(words))]
		}
		return out
	}
	bodies := map[gen.EntryID]string{}
	sizes := map[gen.EntryID]int64{}
	hits := 0
	for range 400 {
		switch ids := slices.Collect(func(yield func(gen.EntryID) bool) {
			for id := range bodies {
				if !yield(id) {
					return
				}
			}
		}); {
		case len(ids) < 20 || r.Intn(3) == 0:
			body, size := text(9), r.Int63n(3)
			row, err := db.AddEntry(body, size, nil).One(ctx)
			if err != nil {
				t.Fatal(err)
			}
			bodies[row.ID], sizes[row.ID] = body, size
		case r.Intn(2) == 0:
			id := slices.Min(ids)
			bodies[id] = text(9)
			if _, err := db.SetBody(bodies[id], id).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		default:
			id := slices.Max(ids)
			delete(bodies, id)
			if _, err := db.DropEntry(id).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		find, least := text(3), r.Int63n(3)
		if len([]rune(find)) < 3 {
			continue // the trigram tokenizer finds nothing
		}
		q := db.SearchEntries(find)
		q.MinSize(least)
		if r.Intn(2) == 0 {
			q.OrderBy(q.Sort.Best.Asc())
		}
		rows, err := q.All(ctx)
		if err != nil {
			t.Fatalf("%q: %v", find, err)
		}
		var got, want []gen.EntryID
		for _, row := range rows {
			got = append(got, row.ID)
			if row.Hit == nil || !strings.Contains(*row.Hit, "["+find) {
				t.Errorf("%q: the hit in %q is %v", find, row.Body, row.Hit)
			}
		}
		for id, body := range bodies {
			if strings.Contains(body, find) && sizes[id] >= least {
				want = append(want, id)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%q: got %v, want %v", find, got, want)
		}
		hits += len(got)
	}
	if hits < 100 {
		t.Errorf("only %d hits", hits)
	}
}

// TestFullTextColumns reads the columns of an index, which have the types of the
// table behind it.
func TestFullTextColumns(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	when := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	added, err := db.AddEntry("hello", 7, &when).One(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.RebuildEntries().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := db.MatchEntries("hello").All(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if e := rows[0]; e.Rowid != added.ID || *e.Body != "hello" || *e.Size != 7 || !e.Day.Equal(when) || *e.Done || *e.Rank >= 0 {
		t.Errorf("%+v", e)
	}
	title := "a title"
	if _, err := db.AddNote(5, &title, nil).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	notes, err := db.FindNotes("title").All(ctx)
	if err != nil || len(notes) != 1 || *notes[0].Title != title || notes[0].Body != nil {
		t.Errorf("%v %v", notes, err)
	}
	if _, err := db.FindNotes(`"`).All(ctx); err == nil {
		t.Error("a wrong search is no error")
	}
}

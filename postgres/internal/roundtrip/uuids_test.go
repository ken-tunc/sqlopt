package roundtrip

import (
	"database/sql"
	"encoding/json/v2"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

// TestUUIDKeys sends keys that are UUIDs to every place where one can be.
func TestUUIDKeys(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Check(ctx); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(5))
	key := func() (u uuid.UUID) { r.Read(u[:]); return u }
	stored := map[gen.OrgID][]gen.Paper{}
	orgs := []gen.OrgID{gen.OrgID(key()), gen.OrgID(uuid.Max())}
	for i := range 100 {
		p := gen.Paper{ID: gen.PaperID(key()), OrgID: orgs[i%2]}
		if i == 0 {
			p.ID = gen.PaperID(uuid.Nil())
		}
		if old := stored[p.OrgID]; len(old) > 0 && r.Intn(2) == 0 {
			p.UpID = new(old[r.Intn(len(old))].ID)
		}
		if r.Intn(2) == 0 {
			p.Batch = new(key())
		}
		got, err := db.ForTenant(p.OrgID).AddPaper(p.ID, p.UpID, p.Batch).One(ctx)
		if err != nil || !reflect.DeepEqual(got, p) {
			t.Fatalf("%v\nsent %+v\ngot  %+v", err, p, got)
		}
		stored[p.OrgID] = append(stored[p.OrgID], p)
	}
	for _, org := range orgs {
		mine, all := db.ForTenant(org), stored[org]
		// PostgreSQL and Go sort in the same way.
		slices.SortFunc(all, func(a, b gen.Paper) int { return uuid.UUID(a.ID).Compare(uuid.UUID(b.ID)) })
		find := func(what string, choose func(*gen.FindPapersQuery), want func(gen.Paper) bool) {
			t.Helper()
			q := mine.FindPapers()
			choose(q)
			got, err := q.All(ctx)
			expected := slices.DeleteFunc(slices.Clone(all), func(p gen.Paper) bool { return !want(p) })
			if err != nil || len(expected) == 0 || !reflect.DeepEqual(got, expected) {
				t.Fatalf("%s: %v, %d rows instead of %d, or other values", what, err, len(got), len(expected))
			}
		}
		find("all", (*gen.FindPapersQuery).Everything, func(gen.Paper) bool { return true })
		ids := []gen.PaperID{all[3].ID, all[7].ID, gen.PaperID(key())}
		find("= ANY(keys)", func(q *gen.FindPapersQuery) { q.In(ids) }, func(p gen.Paper) bool { return slices.Contains(ids, p.ID) })
		for _, p := range all {
			if p.UpID != nil {
				find("one key", func(q *gen.FindPapersQuery) { q.Below(*p.UpID) }, func(o gen.Paper) bool { return o.UpID != nil && *o.UpID == *p.UpID })
			}
			if p.Batch != nil {
				find("= ANY(uuids)", func(q *gen.FindPapersQuery) { q.InBatches([]uuid.UUID{key(), *p.Batch}) }, func(o gen.Paper) bool { return o.Batch != nil && *o.Batch == *p.Batch })
			}
			got, err := mine.PaperByText(p.ID.String()).One(ctx)
			if err != nil || got.ID != p.ID || *got.Shown != p.ID.String() {
				t.Fatalf("%v: %v %+v", p.ID, err, got)
			}
		}
		list, err := mine.PaperIDs().One(ctx)
		if err != nil || len(list.Ids) != len(all) {
			t.Fatal(err, list)
		}
		for i, id := range list.Ids {
			if gen.PaperID(id) != all[i].ID {
				t.Fatalf("%d: %v, want %v", i, id, all[i].ID)
			}
		}
	}
	if _, err := db.ForTenant(gen.OrgID{}).FindPapers().All(ctx); err == nil || !strings.Contains(err.Error(), "the tenant is not set") {
		t.Error(err)
	}
}

// TestUUIDKeyType checks that a type for keys can do what uuid.UUID can.
func TestUUIDKeyType(t *testing.T) {
	const text = "f81d4fae-7dec-11d0-a765-00a0c91e6bf6"
	id := gen.PaperID(uuid.MustParse(text))
	paper := gen.Paper{ID: id, UpID: &id}
	b, err := json.Marshal(paper)
	if want := `{"ID":"` + text + `","OrgID":"00000000-0000-0000-0000-000000000000","UpID":"` + text + `","Batch":null}`; err != nil || string(b) != want {
		t.Errorf("%v %s", err, b)
	}
	var back gen.Paper
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back, paper) {
		t.Errorf("%v %+v", err, back)
	}
	if err := json.Unmarshal([]byte(`{"ID":"x"}`), &back); err == nil {
		t.Error("x is no UUID")
	}
	for _, c := range []struct {
		src any
		ok  bool
	}{{text, true}, {[]byte(text), true}, {id[:], true}, {nil, false}, {"", false}, {"x", false}, {int64(1), false}} {
		var got gen.PaperID
		if err := sql.Scanner(&got).Scan(c.src); (err == nil) != c.ok || c.ok && got != id {
			t.Errorf("%v became %v: %v", c.src, got, err)
		}
	}
}

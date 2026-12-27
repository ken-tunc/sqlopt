package roundtrip

import (
	"encoding/json/v2"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/testdoc"
	"github.com/ken-tunc/sqlopt/postgres/internal/roundtrip/gen"
	"github.com/ken-tunc/sqlopt/postgres/internal/testdb"
)

func maybe(r *rand.Rand) *testdoc.Doc {
	if r.Intn(3) == 0 {
		return nil
	}
	d := testdoc.Random(r)
	return &d
}

// TestDocuments sends random documents to every place where a value can be stored,
// and reads them in every way.
func TestDocuments(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := rand.New(rand.NewSource(4))
	sent := func(what string, want, got any, err error) {
		t.Helper()
		if err != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("%s: %v\nsent %+v\ngot  %+v", what, err, want, got)
		}
	}
	for i := range 300 {
		id := gen.DocumentID(2 * i)
		a := gen.Document{ID: id, AJSON: testdoc.Random(r), AJsonb: testdoc.Random(r), OtherJSON: maybe(r), OtherJsonb: maybe(r)}
		got, err := db.AddDocument(a.ID, a.AJSON, a.AJsonb, a.OtherJSON, a.OtherJsonb, a.Plain).One(ctx)
		sent("INSERT", a, got, err)

		b := gen.PutDocumentRow{ID: id, Renamed: a.AJSON, OtherJSON: maybe(r), OtherJsonb: maybe(r)}
		if b.OtherJsonb == nil {
			b.OtherJsonb = &a.AJsonb
		}
		put, err := db.PutDocument(id, testdoc.Random(r), *b.OtherJsonb, b.OtherJSON).One(ctx)
		sent("ON CONFLICT", b, put, err)

		c, other := testdoc.Random(r), maybe(r)
		change := db.ChangeDocument(id)
		change.Always(c)
		change.Maybe(other)
		if n, err := change.Exec(ctx); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		one, err := db.GetDocument(id).One(ctx)
		sent("UPDATE", gen.GetDocumentRow{AJsonb: c}, one, err)
	}
}

// TestDocumentConditions checks that a condition takes any JSON, and that a
// document from an outer join is nil if there is none.
func TestDocumentConditions(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := rand.New(rand.NewSource(5))
	var all [4]testdoc.Doc
	for i := range all {
		all[i] = testdoc.Random(r)
		if _, err := db.AddDocument(gen.DocumentID(i), all[i], all[i], nil, nil, []byte(`{"any":1}`)).One(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for i := range all {
		whole, err := json.Marshal(all[i], json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		found, err := db.FindDocument(whole).All(ctx)
		if err != nil || len(found) != 1 || !reflect.DeepEqual(found[0].AJsonb, &all[i]) {
			t.Fatalf("%v\n%+v", err, found)
		}
		if i+1 == len(all) {
			if found[0].AJSON != nil || found[0].Plain != nil {
				t.Errorf("nothing was joined, but got %+v", found[0])
			}
		} else if !reflect.DeepEqual(found[0].AJSON, &all[i+1]) || string(found[0].Plain) != `{"any": 1}` {
			t.Errorf("%+v", found[0])
		}
		title, err := json.Marshal(all[2].Title)
		if err != nil {
			t.Fatal(err)
		}
		q := db.FindDocument(whole)
		q.Part([]byte(`{"title": ` + string(title) + `}`))
		if found, err := q.All(ctx); err != nil || (len(found) == 1) != (all[i].Title == all[2].Title) {
			t.Error(i, found, err)
		}
	}
}

// TestUnknownFields stores documents with one field too many. Reading them must
// fail, and name the query and the field.
func TestUnknownFields(t *testing.T) {
	db, err := gen.Open(ctx, testdb.New(t, "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := rand.New(rand.NewSource(6))
	d := testdoc.Random(r)
	if _, err := db.AddDocument(1, d, d, nil, nil, nil).One(ctx); err != nil {
		t.Fatal(err)
	}
	read := func(text string, want ...string) {
		t.Helper()
		if _, err := db.SetDocumentUnchecked([]byte(text), 1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		_, err := db.GetDocument(1).One(ctx)
		for _, w := range want {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s\nwant an error with %q, got %v", text, w, err)
			}
		}
	}
	for range 200 {
		text, field := testdoc.Unknown(r)
		read(text, "GetDocument: ", `name "a_jsonb"`, field)
	}
	for _, w := range testdoc.Wrong {
		if w[0][0] != '{' {
			continue // the domain of the column refuses it
		}
		read(w[0], "GetDocument: ", w[1])
	}
}

package app

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ken-tunc/sqlopt/examples/postgres/db/gen"
	"github.com/ken-tunc/sqlopt/examples/postgres/internal/testdb"
)

var ctx = context.Background()

func open(t *testing.T) *gen.DB {
	db, err := gen.Open(ctx, testdb.New(t, "db/schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

type share struct {
	doc  gen.DocumentID
	user gen.UserID
}

type favorite struct {
	folder gen.FolderID
	doc    gen.DocumentID
}

type world struct {
	docs   []gen.Document
	users  []gen.UserID
	shares map[share]bool
	favs   map[favorite]time.Time
}

func seed(t *testing.T, db *gen.DB, r *rand.Rand, t0 time.Time) *world {
	w := &world{shares: map[share]bool{}, favs: map[favorite]time.Time{}}
	statuses := []gen.DocStatus{gen.DocStatusDraft, gen.DocStatusPublished, gen.DocStatusArchived}
	err := db.Tx(ctx, func(tx *gen.Tx) error {
		for _, name := range []string{"ann", "bob", "eve"} {
			w.users = append(w.users, must(tx.AddUser(name).One(ctx)).ID)
		}
		for i := 0; i < 80; i++ {
			title := string([]byte{byte('a' + r.Intn(4)), byte('a' + r.Intn(4))})
			vis := []string{"private", "org"}[r.Intn(2)]
			var due *time.Time
			if r.Intn(4) > 0 {
				at := t0.Add(time.Duration(r.Intn(5)) * time.Hour)
				due = &at
			}
			d := must(tx.ForTenant(gen.OrgID(1+r.Intn(2))).AddDoc(w.users[r.Intn(3)], title, statuses[r.Intn(3)], vis,
				due, t0.Add(time.Duration(r.Intn(5))*time.Hour)).One(ctx))
			w.docs = append(w.docs, d)
			for _, u := range w.users {
				if r.Intn(4) == 0 {
					must(tx.ForTenant(d.OrgID).AddShare(d.ID, u).Exec(ctx))
					w.shares[share{d.ID, u}] = true
				}
			}
			for f := gen.FolderID(1); f <= 2; f++ {
				if r.Intn(2) == 0 {
					at := t0.Add(time.Duration(r.Intn(5)) * time.Hour)
					must(tx.ForTenant(d.OrgID).AddFavorite(f, d.ID, at).Exec(ctx))
					w.favs[favorite{f, d.ID}] = at
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// TestSearchAgainstModel runs every @opt combination, each with random sort
// keys, and compares the rows and their order with a plain Go implementation.
func TestSearchAgainstModel(t *testing.T) {
	db := open(t)
	r := rand.New(rand.NewSource(1))
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := seed(t, db, r, t0)
	n, nonEmpty := 0, 0
	for mask := 0; mask < 1<<9; mask++ {
		has := func(b int) bool { return mask>>b&1 == 1 }
		inFolder, addedSince := has(0), has(4)
		if addedSince && !inFolder {
			continue
		}
		for round := 0; round < 3; round++ {
			org, viewer, folder := gen.OrgID(1+r.Intn(2)), w.users[r.Intn(3)], gen.FolderID(1+r.Intn(2))
			ch := string([]byte{byte('a' + r.Intn(4))})
			sts := []gen.DocStatus{gen.DocStatusDraft, gen.DocStatusArchived}[:1+r.Intn(2)]
			from, to, since := t0.Add(time.Hour), t0.Add(3*time.Hour), t0.Add(2*time.Hour)
			limit := int64(5 + r.Intn(100))

			q := db.ForTenant(org).SearchDocs(viewer, limit)
			var in *gen.SearchDocsInFolder
			if inFolder {
				in = q.InFolder(folder)
			}
			if has(1) {
				q.TitleLike("%" + ch + "%")
			}
			if has(2) {
				q.Statuses(sts)
			}
			if has(3) {
				q.UpdatedBetween(from, to)
			}
			if addedSince {
				in.AddedSince(since)
			}
			if has(5) {
				q.Own()
			}
			if has(6) {
				q.OrgWide()
			}
			if has(7) {
				q.Shared()
			}
			if has(8) {
				q.Everyone()
			}

			if !has(0) && !has(1) && !has(2) && !has(3) {
				if _, err := q.All(ctx); err == nil || !strings.Contains(err.Error(), "no filter was chosen") {
					t.Fatalf("mask %d: %v", mask, err)
				}
				q.Everything()
			}

			type cmp func(a, b gen.Document) int
			var cmps []cmp
			keys := []int{0, 1, 2}
			if inFolder {
				keys = append(keys, 3)
			}
			r.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
			for _, k := range keys[:r.Intn(len(keys)+1)] {
				desc := r.Intn(2) == 0
				dir := func(k gen.SearchDocsSortKey, f cmp) {
					if desc {
						q.OrderBy(k.Desc())
						cmps = append(cmps, func(a, b gen.Document) int { return f(b, a) })
					} else {
						q.OrderBy(k.Asc())
						cmps = append(cmps, f)
					}
				}
				switch k {
				case 0:
					dir(q.Sort.Title, func(a, b gen.Document) int { return strings.Compare(a.Title, b.Title) })
				case 1:
					dir(q.Sort.UpdatedAt, func(a, b gen.Document) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
				case 2:
					q.OrderBy(q.Sort.DueAt)
					cmps = append(cmps, func(a, b gen.Document) int {
						switch { // NULLS LAST
						case a.DueAt == nil && b.DueAt == nil:
							return 0
						case a.DueAt == nil:
							return 1
						case b.DueAt == nil:
							return -1
						}
						return a.DueAt.Compare(*b.DueAt)
					})
				case 3:
					dir(in.Sort.AddedAt, func(a, b gen.Document) int {
						return w.favs[favorite{folder, a.ID}].Compare(w.favs[favorite{folder, b.ID}])
					})
				}
			}

			var want []gen.Document
			for _, d := range w.docs {
				at, fav := w.favs[favorite{folder, d.ID}]
				ok := d.OrgID == org &&
					(!inFolder || fav) &&
					(!has(1) || strings.Contains(d.Title, ch)) &&
					(!has(2) || slices.Contains(sts, d.Status)) &&
					(!has(3) || !d.UpdatedAt.Before(from) && !d.UpdatedAt.After(to)) &&
					(!addedSince || !at.Before(since)) &&
					(has(5) && d.OwnerID == viewer || has(6) && d.Visibility == "org" ||
						has(7) && w.shares[share{d.ID, viewer}] || has(8))
				if ok {
					want = append(want, d)
				}
			}
			slices.SortFunc(want, func(a, b gen.Document) int {
				for _, f := range cmps {
					if c := f(a, b); c != 0 {
						return c
					}
				}
				return int(a.ID - b.ID)
			})
			if int64(len(want)) > limit {
				want = want[:limit]
			}
			got, err := q.All(ctx)
			if err != nil {
				t.Fatalf("mask %b: %v", mask, err)
			}
			var g, wn []gen.DocumentID
			for _, d := range got {
				g = append(g, d.ID)
			}
			for _, d := range want {
				wn = append(wn, d.ID)
			}
			if !slices.Equal(g, wn) {
				t.Fatalf("mask %b\n got %v\nwant %v", mask, g, wn)
			}
			n++
			if len(g) > 0 {
				nonEmpty++
			}
		}
	}
	t.Logf("%d searches compared, %d with rows", n, nonEmpty)
}

func TestSafety(t *testing.T) {
	db := open(t)
	w := seed(t, db, rand.New(rand.NewSource(2)), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	t.Run("no permission selected gives no rows", func(t *testing.T) {
		q := db.ForTenant(1).SearchDocs(1, 100)
		q.Everything()
		if got := must(q.All(ctx)); len(got) != 0 {
			t.Fatalf("%d rows", len(got))
		}
	})
	t.Run("a forgotten filter archives nothing", func(t *testing.T) {
		archived := func() (n int) {
			for _, d := range must(db.ForTenant(1).AllDocs().All(ctx)) {
				if d.Status == gen.DocStatusArchived {
					n++
				}
			}
			return n
		}
		before := archived()
		if n, err := db.ForTenant(1).ArchiveDocs().Exec(ctx); err == nil || !strings.Contains(err.Error(), "select one of OwnedBy, NotTouchedSince") {
			t.Fatalf("%d rows, %v", n, err)
		}
		if after := archived(); after != before {
			t.Fatalf("%d documents are archived, %d before", after, before)
		}
	})
	t.Run("values are never SQL", func(t *testing.T) {
		q := db.ForTenant(1).SearchDocs(1, 100)
		q.Everyone()
		q.TitleLike("' OR TRUE; DROP TABLE documents; --")
		if got := must(q.All(ctx)); len(got) != 0 {
			t.Fatalf("%d rows", len(got))
		}
		if len(must(db.ForTenant(1).AllDocs().All(ctx)))+len(must(db.ForTenant(2).AllDocs().All(ctx))) != len(w.docs) {
			t.Fatal("documents changed")
		}
	})
	bad := func(name, want string, q *gen.SearchDocsQuery) {
		t.Run(name, func(t *testing.T) {
			if _, err := q.All(ctx); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	q := db.ForTenant(1).SearchDocs(1, 100)
	q.OrderBy(q.Sort.Title.Asc(), q.Sort.Title.Desc())
	bad("same key twice", "chosen twice", q)
	q = db.ForTenant(1).SearchDocs(1, 100)
	q.TitleLike("a")
	q.TitleLike("b")
	bad("same fragment twice", "selected twice", q)
	q = db.ForTenant(1).SearchDocs(1, 100)
	q.OrderBy(func(other *gen.SearchDocsQuery) gen.SearchDocsOrder {
		return other.InFolder(1).Sort.AddedAt.Desc()
	}(db.ForTenant(1).SearchDocs(1, 100)))
	bad("sort key of another query", "another query", q)
	q = db.ForTenant(1).SearchDocs(1, 100)
	q.OrderBy(gen.SearchDocsOrder{})
	bad("empty sort key", "empty", q)
	bad("empty query", "constructor", &gen.SearchDocsQuery{})
	t.Run("empty handle panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("a lost condition went unnoticed")
			}
		}()
		new(gen.SearchDocsInFolder).AddedSince(time.Now())
	})
	t.Run("one", func(t *testing.T) {
		if _, err := db.ForTenant(1).GetDoc(-1).One(ctx); !errors.Is(err, gen.ErrNoRows) {
			t.Fatal(err)
		}
	})
	t.Run("rollback", func(t *testing.T) {
		before := len(must(db.ForTenant(1).AllDocs().All(ctx)))
		_ = db.Tx(ctx, func(tx *gen.Tx) error {
			must(tx.ForTenant(1).CreateDoc(w.users[0], "x", "org", nil, nil).One(ctx))
			return errors.New("stop")
		})
		if after := len(must(db.ForTenant(1).AllDocs().All(ctx))); after != before {
			t.Fatal("not rolled back")
		}
	})
	t.Run("counts", func(t *testing.T) {
		for _, c := range must(db.ForTenant(1).CountByStatus().All(ctx)) {
			if c.Total == 0 {
				t.Fatal(c)
			}
		}
	})
}

// TestSearchApp checks that the function in search.go cannot show more when
// it is not told about a permission.
func TestSearchApp(t *testing.T) {
	db := open(t)
	w := seed(t, db, rand.New(rand.NewSource(3)), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for _, user := range w.users {
		mine := len(must(Search(ctx, db.ForTenant(1), Viewer{ID: user}, Filter{})))
		all := len(must(Search(ctx, db.ForTenant(1), Viewer{ID: user, Admin: true}, Filter{})))
		if mine == 0 || mine >= all {
			t.Fatalf("%d of %d documents", mine, all)
		}
	}
}

func TestUpdate(t *testing.T) {
	db := open(t)
	w := seed(t, db, rand.New(rand.NewSource(4)), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	d := w.docs[0]
	if _, err := db.ForTenant(d.OrgID).UpdateDoc(d.ID).Exec(ctx); err != nil {
		t.Fatal(err) // updated_at is always set
	}
	q := db.ForTenant(d.OrgID).UpdateDoc(d.ID)
	q.Title("new")
	q.DueAt(nil)
	if n := must(q.Exec(ctx)); n != 1 {
		t.Fatalf("%d rows", n)
	}
	if got := must(db.ForTenant(d.OrgID).GetDoc(d.ID).One(ctx)); got.Title != "new" || got.DueAt != nil {
		t.Fatalf("%+v", got)
	}
	other := db.ForTenant(3 - d.OrgID).UpdateDoc(d.ID)
	other.Title("stolen")
	if n := must(other.Exec(ctx)); n != 0 {
		t.Fatal("changed a document of another organization")
	}
	d = must(db.ForTenant(1).CreateDoc(w.users[0], "x", "org", []string{`a "b"`, `c\d`, "", "NULL", "ü,{}"}, nil).One(ctx))
	if !slices.Equal(d.Tags, []string{`a "b"`, `c\d`, "", "NULL", "ü,{}"}) {
		t.Fatalf("%q", d.Tags)
	}
}

func TestSchemaCheck(t *testing.T) {
	db := open(t)
	if err := db.Check(ctx); err != nil {
		t.Fatal(err)
	}
	old, err := gen.Open(ctx, testdb.New(t, "testdata/old_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if err := old.Check(ctx); err == nil || !strings.Contains(err.Error(), "UpdateDoc") || strings.Contains(err.Error(), "AddUser") {
		t.Fatal(err)
	}
}

// TestDoesNotCompile checks the mistakes that the Go types must reject.
func TestDoesNotCompile(t *testing.T) {
	cases := map[string][2]string{
		"raw SQL query":            {`db.Query("SELECT 1")`, "db.Query undefined"},
		"reach into the pool":      {`_ = db.pool`, "undefined"},
		"condition as text":        {`q.TitleLike("a", "OR TRUE")`, "too many arguments"},
		"column name as text":      {`q.OrderBy("title")`, "cannot use"},
		"condition without JOIN":   {`q.AddedSince(time.Now())`, "q.AddedSince undefined"},
		"sort without JOIN":        {`q.OrderBy(q.Sort.AddedAt.Desc())`, "AddedAt undefined"},
		"sort key of other query":  {`q.OrderBy(db.Other)`, "undefined"},
		"direction of fixed key":   {`q.OrderBy(q.Sort.DueAt.Desc())`, "undefined"},
		"key without direction":    {`q.OrderBy(q.Sort.Title)`, "cannot use"},
		"swapped keys":             {`db.ForTenant(user).SearchDocs(org, 3)`, "cannot use user"},
		"key as a number":          {`db.ForTenant(n).SearchDocs(user, 3)`, "cannot use n"},
		"key of another table":     {`db.ForTenant(org).GetDoc(user)`, "cannot use user"},
		"forgotten required value": {`db.ForTenant(1).SearchDocs(2)`, "not enough arguments"},
		"query without a tenant":   {`db.GetDoc(1)`, "db.GetDoc undefined"},
		"tenant of the caller":     {`db.ForTenant(1).GetDoc(2, 1)`, "too many arguments"},
		"change of the tenant":     {`db.ForTenant(1).ForTenant(2)`, "ForTenant undefined"},
		"tenant in a transaction":  {`db.ForTenant(1).Tx(nil, func(tx *gen.TenantTx) error { tx.ForTenant(2); return nil })`, "ForTenant undefined"},
		"option of database/sql":   {`db.Tx(nil, nil, &sql.TxOptions{ReadOnly: true})`, "undefined: sql"},
		"option as a flag":         {`db.Tx(nil, nil, true)`, "cannot use true"},
		"level without effect":     {`db.Tx(nil, nil, gen.ReadUncommitted)`, "undefined: gen.ReadUncommitted"},
		"option of SQLite":         {`db.Tx(nil, nil, gen.Exclusive)`, "undefined: gen.Exclusive"},
		"wrong value type":         {`q.InFolder("1")`, "cannot use"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out := build(t, `import ("time"; "github.com/ken-tunc/sqlopt/examples/postgres/db/gen")
var _ = time.Now
func f(db *gen.DB, org gen.OrgID, user gen.UserID, n int64) { q := db.ForTenant(1).SearchDocs(2, 3); _ = q; `+c[0]+` }`)
			if !strings.Contains(out, c[1]) {
				t.Fatalf("want an error with %q, got:\n%s", c[1], out)
			}
		})
	}
	t.Run("runtime package", func(t *testing.T) {
		out := buildOutside(t)
		if !strings.Contains(out, "use of internal package") {
			t.Fatal(out)
		}
	})
	t.Run("control", func(t *testing.T) {
		if out := build(t, `import "github.com/ken-tunc/sqlopt/examples/postgres/db/gen"
func f(db *gen.DB) { q := db.ForTenant(1).SearchDocs(2, 3); q.OrderBy(q.InFolder(1).Sort.AddedAt.Desc()) }`); out != "" {
			t.Fatal(out)
		}
	})
}

func build(t *testing.T, src string) string {
	dir, err := os.MkdirTemp(".", "zz_compile_")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte("package x\n"+src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "build", "./"+dir).CombinedOutput()
	if err == nil {
		return ""
	}
	return fmt.Sprint(string(out))
}

func buildOutside(t *testing.T) string {
	return build(t, `import _ "github.com/ken-tunc/sqlopt/examples/postgres/db/gen/internal/rt"`)
}

package txuse

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestForgotten(t *testing.T) {
	const never = " never runs; call One on it"
	ignored := func(call string) string { return "the error of " + call + " is ignored; check it, or assign it to _" }
	for _, c := range []struct {
		body string // of a function
		want string // "" if it is right
	}{
		// Queries that never run.
		{"db.Get(1)", "db.Get(1)" + never},
		{"(db.Get(1))", "db.Get(1)" + never},
		{"go db.Get(1)", "db.Get(1)" + never},
		{"defer db.Get(1)", "db.Get(1)" + never},
		{"_ = db.Get(1)", "db.Get(1)" + never},
		{"_, _ = 1, db.Get(1)", "db.Get(1)" + never},
		{"var _ = db.Get(1)", "db.Get(1)" + never},
		{"db.Get(1).Title(\"a\")", "db.Get(1)" + never},
		{"db.Get(1).Folder(1).Since(2)", "db.Get(1)" + never},
		{"use(db.Get(1).Sort.ID.Asc())", "db.Get(1)" + never},
		{"use(db.Get(1) == nil)", "db.Get(1)" + never},
		{"s.repo.Get(1)", "s.repo.Get(1)" + never},
		{"(*gen.Queries).Get(s.q, 1)", "(*gen.Queries).Get(s.q, 1)" + never},
		{"q := db.Get(1); q.Title(\"a\")", "db.Get(1)" + never},
		{"q := db.Get(1); (*q).Title(\"a\")", "db.Get(1)" + never},
		{"q := db.Get(1); _ = q", "db.Get(1)" + never},
		{"q := (db.Get(1)); if (q) != nil { q.Title(\"a\") }", "db.Get(1)" + never},
		{"var q = db.Get(1); f := q.Folder(1); f.Since(2)", "db.Get(1)" + never},
		{"var a, q = 1, db.Get(1); use(a); q.Title(\"a\")", "db.Get(1)" + never},
		{"a, q := db.Get(1), db.Get(2); use(a); q.Title(\"a\")", "db.Get(2)" + never},
		{"a, q := db.Get(1), db.Get(2); use(q); a.Title(\"a\")", "db.Get(1)" + never},
		{"q := db.Get(1); func() { q.Title(\"a\") }()", "db.Get(1)" + never},
		{"q := db.Get(1); q2 := q; q2.Title(\"a\")", "db.Get(1)" + never},
		{"q := db.Get(1); q2 := *q; q2.Title(\"a\")", "db.Get(1)" + never},
		{"q := db.Get(1); q2 := q; q = q2", "db.Get(1)" + never},
		{"var q *gen.GetQuery; if s.any == nil { q = db.Get(1) } else { q = db.Get(2) }; q.Title(\"a\")", "db.Get(1)" + never + "|db.Get(2)" + never},
		{"func(q *gen.GetQuery) { q = db.Get(1); q.Title(\"a\") }(nil)", "db.Get(1)" + never},
		{"q := db.Get(1); { q := db.Get(2); use(q.One()) }; q.Title(\"a\")", "db.Get(1)" + never},

		{"db.ForTenant(1).Doc()", "db.ForTenant(1).Doc()" + never},
		{"org := db.ForTenant(1); org.Doc()", "org.Doc()" + never},

		// Errors that are ignored.
		{"db.ForTenant(1).Doc().One()", ignored("db.ForTenant(1).Doc().One")},
		{"db.ForTenant(1).Tx(nil)", ignored("db.ForTenant(1).Tx")},
		{"db.Get(1).One()", ignored("db.Get(1).One")},
		{"(db.Get(1).One())", ignored("db.Get(1).One")},
		{"go db.Get(1).One()", ignored("db.Get(1).One")},
		{"defer (db.Get(1)).One()", ignored("(db.Get(1)).One")},
		{"q := db.Get(1); q.One()", ignored("q.One")},
		{"(*gen.GetQuery).One(db.Get(1))", ignored("(*gen.GetQuery).One")},
		{"db.Tx(func(tx *gen.Tx) error { tx.Get(1).One(); return nil })", ignored("db.Tx") + "|" + ignored("tx.Get(1).One")},
		{"db.Check()", ignored("db.Check")},
		{"s.pool.Check()", ignored("s.pool.Check")},

		// What is right.
		{"_, _ = db.Get(1).One()", ""},
		{"_, _ = db.ForTenant(1).Doc().One()", ""},
		{"org := db.ForTenant(1); use(org.Doc().One())", ""},
		{"_ = db.ForTenant(1)", ""},
		{"_, err := db.Get(1).One(); use(err)", ""},
		{"_ = db.Tx(func(tx *gen.Tx) error { return nil })", ""},
		{"use(db.Get(1).One())", ""},
		{"if err := db.Check(); err != nil { }", ""},
		{"defer db.Close()", ""},
		{"db.Close()", ""},
		{"q := db.Get(1); q.Title(\"a\"); use(q.One())", ""},
		{"q := db.Get(1); use(q.One()); q.Title(\"a\")", ""},
		{"q := db.Get(1); func() { use(q.One()) }()", ""},
		{"f := db.Get(1).One; f()", ""},
		{"q := db.Get(1); defer func() { use(q.One()) }()", ""},
		{"q := db.Get(1); q2 := q; q3 := q2; use(q3.One())", ""},
		{"q := db.Get(1); q2 := *q; use(q2.One())", ""},
		{"var q *gen.GetQuery; q = db.Get(1); use(q.One())", ""},
		{"q := db.Get(1); shown(q)", ""},
		{"q := db.Get(1); use(&q)", ""},
		{"q := db.Get(1); s.list = append(s.list, q)", ""},
		{"s.list[0] = db.Get(1)", ""},
		{"q := db.Get(1); s.list[0] = q", ""},
		{"global = db.Get(1)", ""},
		{"var q any = db.Get(1); use(q.(*gen.GetQuery).One())", ""},
		{"var r interface{ One() (gen.Doc, error) } = db.Get(1); r.One()", ""},
		{"use([]*gen.GetQuery{db.Get(1)}, struct{ q *gen.GetQuery }{q: db.Get(2)})", ""},
		{"c := make(chan *gen.GetQuery, 1); c <- db.Get(1)", ""},
		{"use(func() *gen.GetQuery { return db.Get(1) })", ""},
		{"use(func() (q *gen.GetQuery) { q = db.Get(1); return })", ""},
		{"for _, q := range s.list { q.Title(\"a\") }", ""},
		{"s.list[0].Title(\"a\")", ""},
		{"filter := func(q *gen.GetQuery) { q.Title(\"a\") }; use(filter)", ""},

		// Another package has the same names, or does not matter.
		{"s.other.Get(1)", ""},
		{"d := s.other.Get(1); d.Get(2)", ""},
		{"shared(s.q); errors(1)", ""},
		{"func() {}()", ""},
		{"var err error; use(err.Error())", ""}, // a method of no package
	} {
		var want []string
		if c.want != "" {
			want = strings.Split(c.want, "|")
		}
		src := header + "var global *gen.GetQuery\nfunc shown(...*gen.GetQuery) {}\nfunc errors(int) error { return nil }\nfunc do() {\n" + c.body + "\n}\n"
		got := findWith(t, Forgotten, src)
		for i, g := range got {
			_, got[i], _ = strings.Cut(g, ": ")
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s\n got %q\nwant %q", c.body, got, want)
		}
	}
}

func TestForgottenOutsideFunctions(t *testing.T) {
	src := header + `var kept = db.Get(1)
var _ = db.Get(2)
var fn = func() { q := db.Get(3); q.Title("a") }
`
	line := strings.Count(header, "\n") + 1
	want := []string{fmt.Sprintf("%d: db.Get(2) never runs; call One on it", line+1), fmt.Sprintf("%d: db.Get(3) never runs; call One on it", line+2)}
	if got := findWith(t, Forgotten, src); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

// TestForgottenAgainstRunning runs random functions and sees which of their
// queries ran. If a variable never gets another query, what lint reports must be
// exactly the others. If it does, lint may miss some, but may not report one that
// ran.
func TestForgottenAgainstRunning(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a program")
	}
	const cases = 800
	src := `package main

import "example.com/app/gen"

var db = gen.Open()

type holder struct{ q *gen.GetQuery }

func run(q *gen.GetQuery) { _, _ = q.One() }
func give(q *gen.GetQuery) *gen.GetQuery { return q }
func main() {
`
	seed := rand.Uint64()
	r := rand.New(rand.NewPCG(seed, 0))
	first := strings.Count(src, "\n") + 1
	var bodies []string // the n-th line of all of them makes query n, if any
	var again []bool
	line := 0
	for range cases {
		var vars []string
		one := func() string { return vars[r.IntN(len(vars))] }
		var b strings.Builder
		assigned := false
		b.WriteString("{\n")
		line++
		for i := range 2 + r.IntN(6) {
			get := fmt.Sprintf("db.Get(%d)", line)
			line++
			if len(vars) == 0 || r.IntN(4) == 0 {
				v := fmt.Sprintf("v%d", i)
				if r.IntN(3) > 0 || len(vars) == 0 {
					fmt.Fprintf(&b, "%s := %s; _ = %s\n", v, get, v)
				} else {
					fmt.Fprintf(&b, "%s := %s; _ = %s\n", v, one(), v)
				}
				vars = append(vars, v)
				continue
			}
			k := r.IntN(17)
			if k >= 15 {
				assigned = true
			}
			fmt.Fprintln(&b, []string{
				get + ".Title(\"a\")",
				"_, _ = " + get + ".One()",
				"_ = " + get,
				"run(" + get + ")",
				"_ = " + get + " == " + one(),
				one() + ".Title(\"a\")",
				one() + ".Folder(1).Since(1)",
				"_ = " + one() + ".Sort.ID.Asc()",
				"if " + one() + " != nil { " + one() + ".Title(\"b\") }",
				"_, _ = " + one() + ".One()",
				"func() { _, _ = (*" + one() + ").One() }()",
				"run(" + one() + ")",
				"{ f := " + one() + ".One; f() }",
				"{ h := holder{" + one() + "}; _, _ = h.q.One() }",
				"_, _ = give(" + one() + ").One()",
				one() + " = " + get,
				one() + " = " + one(),
			}[k])
		}
		b.WriteString("}\n")
		line++
		src += b.String()
		bodies, again = append(bodies, b.String()), append(again, assigned)
	}
	src += "for _, id := range gen.Ran { println(id) }\n}\n"
	ran := map[int]bool{}
	for _, id := range strings.Fields(goRun(t, src)) {
		n, err := strconv.Atoi(id)
		if err != nil {
			t.Fatal(id)
		}
		ran[n] = true
	}
	reported := map[int]bool{}
	for _, f := range findWith(t, Forgotten, src) {
		at, msg, _ := strings.Cut(f, ": ")
		n, _ := strconv.Atoi(at)
		if n -= first; !strings.Contains(msg, fmt.Sprintf("db.Get(%d) never runs", n)) {
			t.Fatalf("line %d: %s", n, f)
		}
		reported[n] = true
	}
	n, missed := 0, 0
	for i, b := range bodies {
		for l := range strings.Lines(b) {
			if strings.Contains(l, "db.Get(") {
				if reported[n] && ran[n] || !reported[n] && !ran[n] && !again[i] {
					t.Errorf("seed %d: query %d: reported %v, ran %v\n%s", seed, n, reported[n], ran[n], b)
				}
				if !reported[n] && !ran[n] {
					missed++
				}
			}
			n++
		}
	}
	t.Logf("%d ran, %d reported, %d missed", len(ran), len(reported), missed)
	if len(ran) < cases/4 || len(reported) < cases/4 || missed > len(reported)/4 {
		t.Error("the functions show too little")
	}
}

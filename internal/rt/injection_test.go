package rt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/model"
)

// This file is about P11: values never get into the SQL text. The queries and
// calls are random, also such as the generator would not make.

func hexed(s string) string { return fmt.Sprintf("x%x", s) }

// statementGen makes a query and writes it for proofs/Oracle.lean as well.
type statementGen struct {
	r     *rand.Rand
	b     strings.Builder
	frags int // names of @opt; those of @sort come after them
	sorts int
	keys  []int
}

// hostile is text that would do harm if it got into a statement, or be lost.
var hostile = []string{"", "' OR TRUE --", "'; DROP TABLE docs; --", `\' OR 1=1 /*`, "$1", "?1", "$$", "x\x00y", "\n ", "日本語’", `"`, "1", "-1", "NULL", " ASC"}

// pieces are parts of statements, whether they make sense or not.
var pieces = []string{"", " ", "\n", "SELECT 1", " AND ", ", ", "WHERE ", "x = ", "(", ")", "'", "FALSE", "語", " DESC", "$", "\t"}

func (g *statementGen) one(list []string) string {
	s := list[g.r.Intn(len(list))]
	fmt.Fprintf(&g.b, " %s", hexed(s))
	return s
}

func (g *statementGen) yes(oneIn int) bool {
	yes := g.r.Intn(oneIn) == 0
	fmt.Fprintf(&g.b, " %d", map[bool]int{true: 1}[yes])
	return yes
}

func (g *statementGen) frag(min int) int {
	f := min + g.r.Intn(g.frags+1-min)
	fmt.Fprintf(&g.b, " %d", f)
	return f
}

func (g *statementGen) nodes(depth int) []Node {
	n := g.r.Intn(4)
	fmt.Fprintf(&g.b, " %d", n)
	var ns []Node
	for range n {
		switch k := g.r.Intn(6); {
		case k < 2:
			g.b.WriteString(" t")
			ns = append(ns, Node{Kind: Text, Text: g.one(pieces)})
		case k < 4 || depth == 0:
			p := g.r.Intn(5)
			fmt.Fprintf(&g.b, " p %d", p)
			ns = append(ns, Node{Kind: Param, Param: p})
		case k == 4 && g.frags > 0:
			g.b.WriteString(" o")
			f := g.frag(1)
			ns = append(ns, Node{Kind: Opt, Frag: f, Nodes: g.nodes(depth - 1)})
		default:
			ns = append(ns, g.list(depth-1))
		}
	}
	return ns
}

func (g *statementGen) list(depth int) Node {
	g.b.WriteString(" l")
	l := Node{Kind: List, Prefix: g.one(pieces), Sep: g.one(pieces), Empty: g.one(pieces), Needed: g.yes(8)}
	n := g.r.Intn(5)
	fmt.Fprintf(&g.b, " %d", n)
	for range n {
		if len(g.keys) < g.sorts && g.r.Intn(3) == 0 {
			f := g.frags + 1 + len(g.keys)
			g.keys = append(g.keys, f)
			fmt.Fprintf(&g.b, " s %d", f)
			k := Node{Kind: Sort, Frag: f, Fixed: g.yes(3), Text: g.one(pieces)}
			k.Nodes = g.nodes(depth)
			l.Nodes = append(l.Nodes, k)
			continue
		}
		g.b.WriteString(" i")
		it := Node{Kind: Item, Frag: g.frag(0)}
		it.Nodes = g.nodes(depth)
		l.Nodes = append(l.Nodes, it)
	}
	return l
}

func (g *statementGen) query() *Query {
	g.frags, g.sorts = g.r.Intn(5), g.r.Intn(4)
	q := &Query{Name: "Q", Params: []string{"a", "b", "c", "d", "e"}, Frags: []Frag{{}}}
	q.Placeholder = g.one([]string{"$", "?"})
	all := g.frags + g.sorts
	fmt.Fprintf(&g.b, " %d 0", all+1)
	for i := 1; i <= all; i++ {
		f := Frag{Name: fmt.Sprint("F", i), Sort: i > g.frags}
		if up := min(i-1, g.frags); up > 0 && g.r.Intn(4) == 0 {
			f.Parent = 1 + g.r.Intn(up)
		}
		fmt.Fprintf(&g.b, " %d", f.Parent)
		q.Frags = append(q.Frags, f)
	}
	filters := 0
	if g.frags > 0 && g.r.Intn(4) == 0 {
		filters = 1 + g.r.Intn(2)
	}
	fmt.Fprintf(&g.b, " %d", filters)
	for range filters {
		n := 1 + g.r.Intn(3)
		fmt.Fprintf(&g.b, " %d", n)
		var list []int
		for range n {
			list = append(list, g.frag(1))
		}
		q.Filters = append(q.Filters, list)
	}
	q.Body = g.nodes(3)
	return q
}

// call is one call of a generated method, without the value.
type call struct {
	kind  string // v: value, f: fragment, k: sort key, a: Everything
	n     int
	desc  bool
	alien bool // a sort key of another query
}

func (g *statementGen) calls() (cs []call) {
	for p := range 5 {
		if g.r.Intn(10) > 0 {
			cs = append(cs, call{kind: "v", n: p})
		}
	}
	for _, i := range g.r.Perm(g.frags) {
		if g.r.Intn(2) == 0 {
			cs = append(cs, call{kind: "f", n: i + 1})
		}
	}
	for _, i := range g.r.Perm(g.sorts) {
		if g.r.Intn(2) == 0 {
			cs = append(cs, call{kind: "k", n: g.frags + 1 + i, desc: g.r.Intn(2) == 0, alien: g.r.Intn(40) == 0})
		}
	}
	if g.r.Intn(3) == 0 {
		cs = append(cs, call{kind: "a"})
	}
	if len(cs) > 0 && g.r.Intn(8) == 0 { // twice, which is an error except for values
		cs = append(cs, cs[g.r.Intn(len(cs))])
	}
	g.r.Shuffle(len(cs), func(i, j int) { cs[i], cs[j] = cs[j], cs[i] })
	return cs
}

// make runs the calls as generated code does, with a new value for each v. A value
// that starts with "!" stands for one that a setter refuses.
func (g *statementGen) make(db Execer, q *Query, cs []call) (s *State, line string, values []string) {
	s = New(db, q)
	line = fmt.Sprint(len(cs))
	values = make([]string, len(q.Params))
	for _, c := range cs {
		switch c.kind {
		case "v":
			v := hostile[g.r.Intn(len(hostile))] + fmt.Sprint(g.r.Intn(3))
			if g.r.Intn(50) == 0 {
				v = "!" + v
				s.fail(errors.New("refused"))
			} else {
				s.Set(c.n, v)
			}
			values[c.n] = v
			line += fmt.Sprintf(" v %d %s", c.n, hexed(v))
		case "f":
			s.Select(c.n)
			line += fmt.Sprintf(" f %d", c.n)
		case "k":
			o := NewOrder(s, c.n, c.desc)
			if c.alien {
				o = NewOrder(New(nil, q), c.n, c.desc)
			}
			s.OrderBy(o)
			line += fmt.Sprintf(" k %d %d %d", c.n, map[bool]int{true: 1}[c.desc], map[bool]int{false: 1}[c.alien])
		case "a":
			s.Everything()
			line += " a"
		}
	}
	return s, line, values
}

// TestAgainstModelStatement compares the text and the values, byte by byte,
// with Injection.Query.sql in proofs/Injection.lean.
func TestAgainstModelStatement(t *testing.T) {
	model.Compare(t, 100000, func(r *rand.Rand) (string, string, bool) {
		g := &statementGen{r: r}
		q := g.query()
		s, calls, _ := g.make(nil, q, g.calls())
		got := "error"
		if text, args, err := s.SQL(); err == nil {
			got = hexed(text)
			for _, a := range args {
				if a == nil {
					got += " nil"
				} else {
					got += " " + hexed(a.(string))
				}
			}
		}
		return "I|" + strings.TrimSpace(g.b.String()) + "|" + calls, got, true
	})
}

// TestValuesStayOutOfTheText looks at what the driver receives. The same calls
// with other values must give the same text.
func TestValuesStayOutOfTheText(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	sent := 0
	for range 5000 {
		g := &statementGen{r: r}
		q := g.query()
		cs := g.calls()
		var texts []string
		for range 3 {
			f := &fakeDB{}
			db := sql.OpenDB(f)
			s, _, values := g.make(db, q, cs)
			if _, err := Exec(context.Background(), s); err == nil {
				texts = append(texts, f.text)
				_, params, err := Render(q, s.on, picksOf(s))
				if err != nil || len(params) != len(f.args) {
					t.Fatal(params, f.args, err)
				}
				for i, p := range params {
					if v := f.args[i].Value; v != nil && v != values[p] || v == nil && values[p] != "" {
						t.Fatalf("value %d is %v, want %q", i+1, v, values[p])
					}
				}
			} else if f.text != "" {
				t.Fatalf("%v, but this was sent: %s", err, f.text)
			}
			db.Close()
		}
		if len(slices.Compact(texts)) > 1 {
			t.Fatalf("the text depends on the values:\n%s", strings.Join(texts, "\n"))
		}
		sent += len(texts)
	}
	if sent < 5000 {
		t.Errorf("only %d statements were sent", sent)
	}
}

func picksOf(s *State) (out []Pick) {
	for _, o := range s.order {
		out = append(out, Pick{o.frag, o.desc})
	}
	return out
}

package query

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

func TestTokens(t *testing.T) {
	kinds := map[tokKind]string{tWord: "w", tQuoted: "q", tString: "s", tNumber: "n", tParam: "p", tOp: "o", tPunct: "."}
	lite := LexOptions{Backticks: true, Brackets: true, QuestionParams: true}
	for _, c := range []struct {
		o         LexOptions
		sql, want string // kind:text, with _ or ~ in front for a blank or a new line
	}{
		{pg.Lex, "a Zz _x é\x80 a$1 aZ", "w:a _w:Zz _w:_x _w:é\x80 _w:a$1 _w:aZ"},
		{pg.Lex, "a\t\f\v b \n c\n\td", "w:a _w:b ~w:c ~w:d"},
		{pg.Lex, "a-- x\nb --y", "w:a ~w:b"},
		{pg.Lex, "a - -b", "w:a _o:- _o:- _w:b"},
		{pg.Lex, "a/* x\n*/b / * c", "w:a _w:b _o:/ _o:* _w:c"},
		{pg.Lex, "a /**/b\n/**/c /* /**/ */ d", "w:a _w:b ~w:c _w:d"},
		{lite, "a /* /* */b", "w:a _w:b"},
		{pg.Lex, "a+/*x*/b*--y\nc", "w:a o:+ _w:b o:* ~w:c"},
		{pg.Lex, "'' 'a''b' '''' 'a\\' c", "s:'' _s:'a''b' _s:'''' _s:'a\\' _w:c"},
		{pg.Lex, `E'\'' e'a''\\' b'0'`, `w:E s:'\'' _w:e s:'a''\\' _w:b s:'0'`},
		{pg.Lex, `'\'`, `s:'\'`},
		{pg.Lex, `e/**/'\'`, `w:e _s:'\'`},
		{pg.Lex, `ae'\'`, `w:ae s:'\'`},
		{pg.Lex, "a:b LIMIT:n (:c)", "w:a _p::b _w:LIMIT _p::n _.:( p::c .:)"},
		{pg.Lex, "0xe--1\n2", "n:0xe ~n:2"},
		{lite, `e'\'`, `w:e s:'\'`},
		{pg.Lex, `"a""b"."c d"`, `q:"a""b" .:. q:"c d"`},
		{lite, "`a``b` [] [c d]e", "q:`a``b` _q:[] _q:[c d] _w:e"},
		{pg.Lex, "a[1]", "w:a .:[ n:1 .:]"},
		{pg.Lex, "$$$$ $$a$b$$c $x_1$ $$ $x_1$", "s:$$$$ _s:$$a$b$$ _w:c _s:$x_1$ $$ $x_1$"},
		{pg.Lex, "1 1.5 .5 1. 1e5 1E+5 1.5e-3 1-2 1+2 0xff 1_000", "n:1 _n:1.5 _n:.5 _n:1. _n:1e5 _n:1E+5 _n:1.5e-3 _n:1 o:- n:2 _n:1 o:+ n:2 _n:0xff _n:1_000"},
		{pg.Lex, ":a :a_1b ::a a::b a := b a[b:1] :a$", ""},
		{pg.Lex, ":a :a_1b ::a a::b a := b a[b:1]", "p::a _p::a_1b _o::: _w:a _w:a o::: _w:b _w:a _o::= _w:b _w:a .:[ w:b .:: n:1 .:]"},
		{pg.Lex, "(a,b);", ".:( w:a .:, _w:b .:) .:;"},
		{pg.Lex, "a<=b <> c || d->>e @> f ?| g ? h # i & j ~* k ! l % m ^ n", "w:a o:<= _w:b _o:<> _w:c _o:|| _w:d o:->> _w:e _o:@> _w:f _o:?| _w:g _o:? _w:h _o:# _w:i _o:& _w:j _o:~* _w:k _o:! _w:l _o:% _w:m _o:^ _w:n"},
		{lite, "a<=b", "w:a o:<= _w:b"},
		{pg.Lex, "f @? g *+ h", "w:f _o:@? _w:g _o:*+ _w:h"},
		{pg.Lex, "a /* / * */ b", "w:a _w:b"},
		{pg.Lex, "(0xe)a 'b'c \"d\"e :f\"g\" (h)'i' (1)(2) j[1]k l=m .n", ".:( n:0xe .:) _w:a _s:'b' _w:c _q:\"d\" _w:e _p::f q:\"g\" _.:( w:h .:) s:'i' _.:( n:1 .:) .:( n:2 .:) _w:j .:[ n:1 .:] _w:k _w:l o:= _w:m _.:. w:n"},
		{pg.Lex, `"a\" b`, `q:"a\" _w:b`},
		{pg.Lex, "'a' b", "s:'a' _w:b"},
		{pg.Lex, "$a", ""},
		{pg.Lex, "$1$ x $1$", ""},
		{pg.Lex, "$a b$ c $a b$", ""},
	} {
		raws, err := lexFile("q.sql", "-- name: Q :many\n"+c.sql, c.o)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: accepted", c.sql)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.sql, err)
			continue
		}
		var got []string
		for i, tok := range raws[0].toks {
			gap := map[string]string{"": "", " ": "_", "\n": "~"}[tok.gap]
			if i == 0 {
				gap = ""
			}
			got = append(got, gap+kinds[tok.kind]+":"+tok.text)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, g, c.want)
		}
	}
}

func TestIdentifiers(t *testing.T) {
	raws, err := lexFile("q.sql", "-- name: Q :many\nAbC \"AbC\" \"a\"\"b\" `a``B` [c D] :AbC", LexOptions{Backticks: true, Brackets: true})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, tok := range raws[0].toks {
		got += tok.id + "|"
	}
	if want := "abc|AbC|a\"b|a`B|c D|AbC|"; got != want {
		t.Errorf("got %s", got)
	}
}

// TestRelations pins what later steps build on: which relations a SELECT
// reads, which of them can be NULL, and what filters them.
func TestRelations(t *testing.T) {
	for _, c := range []struct{ sql, want string }{
		{"SELECT 1 FROM a, s.b AS c, \"D\" d, e x", "[a b:c D:d e:x]"},
		{"SELECT 1 FROM a JOIN b ON b.x = a.x LEFT OUTER JOIN c y ON y.x, d", "[a b{b.x=a.x} c:y?{y.x} d?]"},
		{"SELECT 1 FROM a RIGHT JOIN b ON x JOIN c ON y", "[a? b!{x} c{y}]"},
		{"SELECT 1 FROM a FULL OUTER JOIN b ON x", "[a? b?!{x}]"},
		{"SELECT 1 FROM z, a LEFT JOIN b ON x", "[z a b?{x}]"},
		{"SELECT 1 FROM a NATURAL INNER JOIN b CROSS JOIN c JOIN d USING (x) WHERE w", "[a b c d] where w"},
		{"SELECT 1 FROM a LEFT JOIN (b JOIN c ON y) ON x", "[a b?{x} c?{y}]"},
		{"SELECT 1 FROM (a LEFT JOIN b ON y) JOIN c ON x", "[a b?{y} c{x}]"},
		{"SELECT 1 FROM f(1) WITH ORDINALITY AS g(a, b), h(2), ONLY i j, LATERAL k(3) l", "[(f):g (h) i:j (k):l]"},
		{"SELECT 1 FROM (SELECT 1 FROM b) x, (VALUES (1)) AS y(z) WHERE q = (SELECT 2 FROM c)", "[():x ():y] where q=(select2fromc) | [b] | [] | [c] cond"},
		{"SELECT 1 FROM a TABLESAMPLE system (1) JOIN b ON EXISTS (SELECT 1 FROM c)", "[a b{exists(select1fromc)}] | [c] cond"},
		{"SELECT (SELECT 1 FROM b) FROM a GROUP BY (SELECT 1 FROM c) HAVING (SELECT true FROM d) ORDER BY (SELECT 1 FROM e)", "[a] | [b] | [c] | [d] cond | [e]"},
		{"SELECT 1 FROM \"only\" x, \"lateral\"", "[only:x lateral]"},
		{"SELECT 1 FROM f(1) WITH ORDINALITY g", "[(f):g]"},
		{"SELECT 1 FROM f(1) AS ordinality", "[(f):ordinality]"},
		{"SELECT 1 FROM s.+", "[s]"},
		{"SELECT 1 FROM (a.(b)) JOIN c ON x", "[a c{x}]"},
		{"SELECT 1 FROM f(1) WITH (a), b", "[(f):with b]"},
		{"SELECT 1 FROM a JOIN b ON (SELECT 1 FROM c) JOIN d ON y", "[a b{(select1fromc)} d{y}] | [c] cond"},
		{"SELECT 1 FROM a JOIN (SELECT 1 FROM c) b ON y", "[a ():b{y}] | [c]"},
		{"SELECT 1 FROM a UNION ALL SELECT 1 FROM b INTERSECT SELECT 1 FROM c", "[a] | [b] | [c]"},
		{"SELECT 1 FROM a EXCEPT SELECT 1 FROM b WHERE w UNION SELECT 1 FROM c", "[a] | [b] where w except | [c] except"},
		{"SELECT 1 WHERE x IN (SELECT 1 FROM a UNION SELECT 1 FROM b)", "[] where xin(select1fromaunionselect1fromb) | [a] cond | [b] cond"},
		{"SELECT 1 FROM a JOIN b ON y, (SELECT 1 FROM c) d", "[a b{y} ():d] | [c]"},
		{"SELECT 1 FROM ((SELECT 1 FROM a) ORDER BY 1) x", "[():x] | [] | [a]"},
		{"SELECT ((SELECT 1 FROM a) + 1), ((SELECT 1 FROM b)), ((SELECT 1 FROM c) UNION SELECT 2)", "[] | [a] | [] | [b] | [] | [c] | []"},
		{"UPDATE t x SET a = 1 FROM b WHERE x.a = :a", "update [t:x b] where x.a=:a"},
		{"DELETE FROM t USING b JOIN c USING (id) WHERE t.a = :a", "delete [t b c] where t.a=:a"},
		{"INSERT INTO s.t AS u (a) SELECT 1 FROM b WHERE x ON CONFLICT (a) WHERE y DO UPDATE SET a = 1 WHERE z", "insert into t:u upsert z [b] where x"},
		{"INSERT INTO t (a) VALUES (1) ON CONFLICT DO NOTHING", "insert into t:t []"},
		{"INSERT t VALUES (1)", "insert []"},
		{"INSERT INTO", "insert []"},
		{"INSERT INTO t SELECT 1 FROM b FOR UPDATE", "insert into t:t [b]"},
		{"WITH w AS (DELETE FROM a WHERE a.x = :x RETURNING *), v AS (SELECT 1) SELECT 1 FROM w", "[w] | delete [a] where a.x=:x | []"},
	} {
		qs, err := Parse("q.sql", "-- name: Q :many\n"+c.sql, Options{Lex: pg.Lex})
		if err != nil {
			t.Errorf("%s\n%v", c.sql, err)
			continue
		}
		q := qs[0].c
		src := func(s span) (out string) {
			for _, tok := range q.toks[s.lo:s.hi] {
				out += strings.ToLower(tok.text)
			}
			return out
		}
		var arms []string
		for _, a := range q.arms {
			out := a.kind
			if a.kind != "" {
				out += " "
			}
			if a.target != "" {
				out += fmt.Sprintf("into %s:%s ", a.target, a.as)
			}
			for _, w := range a.updates {
				out += "upsert " + src(w) + " "
			}
			var refs []string
			for _, r := range a.refs {
				name := r.table
				switch {
				case r.table == "" && r.pos >= 0 && strings.Contains("fhk", q.toks[r.pos].id) && q.toks[r.pos].id != "":
					name = "(" + q.toks[r.pos].id + ")"
				case r.table == "" && q.word(r.pos, "lateral"):
					name = "(k)"
				case r.table == "":
					name = "()"
				}
				if r.alias != r.table && "("+r.alias+")" != name {
					name += ":" + r.alias
				}
				if r.nullable {
					name += "?"
				}
				if r.outer {
					name += "!"
				}
				if r.on.lo < r.on.hi {
					name += "{" + src(r.on) + "}"
				}
				refs = append(refs, name)
			}
			out += "[" + strings.Join(refs, " ") + "]"
			if a.where.lo < a.where.hi {
				out += " where " + src(a.where)
			}
			if a.except {
				out += " except"
			}
			if a.condition {
				out += " cond"
			}
			arms = append(arms, out)
		}
		if got := strings.Join(arms, " | "); got != c.want {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, got, c.want)
		}
	}
}

// TestCopies checks that text without markers comes out exactly as written.
func TestCopies(t *testing.T) {
	for _, s := range []string{
		"select  1\nfrom t\nwhere a =  :a and\n(b or c)\norder by a , b",
		"UPDATE t SET a=1 ,b = (select 1 from u where x and y) where t.id=:id",
		"select 1 from t join u on (a) or b group by c having d order by e desc limit 1",
	} {
		q, err := parse(s)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := rt.Render(q.Template("$"), make([]bool, 1), nil)
		if want := q.Written("$"); err != nil || got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
	// With markers, the words around the parts stay apart.
	for _, c := range []struct{ sql, want string }{
		{sql("SELECT 1 FROM t", "@opt J", "JOIN u USING (id) ORDER BY", "@sort S", "t.a, t.b"), "SELECT 1 FROM t\nJOIN u USING (id) ORDER BY t.a, t.b"},
		{sql("UPDATE t SET", "@opt A", "a = 1,", "@opt B", "b = 2 WHERE t.id = :id"), "UPDATE t SET a = 1, b = 2 WHERE t.id = $1"},
	} {
		q, err := parse(c.sql)
		if err != nil {
			t.Fatal(err)
		}
		if got := q.Explicit("$"); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
	q, err := parse(sql("select 1 from t", "@opt J", "join u on  u.a =  1 where  ( t.a  = 1", "@opt A", "or  t.b  =  2 )  and x order by  t.a , t.b", "@opt O", ",  t.c  desc"))
	if err != nil {
		t.Fatal(err)
	}
	got, _, _ := rt.Render(q.Template("$"), []bool{false, true, true, true}, nil)
	if want := "select 1 from t\njoin u ON u.a = 1 WHERE (t.a = 1 OR t.b = 2 ) and x ORDER BY t.a, t.b, t.c desc"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// Leaving out the last part must not take what follows with it.
	for _, tail := range []string{
		"GROUP BY t.a", "HAVING t.x", "WINDOW w AS (ORDER BY t.a)", "ORDER BY t.a", "LIMIT 1", "OFFSET 1", "FETCH FIRST 1 ROW ONLY",
		"FOR UPDATE", "UNION SELECT 1", "UNION ALL SELECT 1", "INTERSECT SELECT 1", "EXCEPT SELECT 1", "UNION DISTINCT SELECT 1",
	} {
		q, err := parse(sql("SELECT 1 FROM t WHERE t.a = 1", "@opt A", "AND t.b = 1", tail))
		if err != nil {
			t.Errorf("%s: %v", tail, err)
			continue
		}
		if got, want := render(t, q, ""), "SELECT 1 FROM t WHERE t.a = 1 "+tail+" []"; got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	q, err = parse(sql("DELETE FROM t WHERE t.a = :a", "@opt A", "AND t.b = 1", "RETURNING *"))
	if err != nil {
		t.Fatal(err)
	}
	if got := render(t, q, ""); got != "DELETE FROM t WHERE t.a = $1 RETURNING * [0]" {
		t.Error(got)
	}
}

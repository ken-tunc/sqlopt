package rt

import (
	"bufio"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

type caseGen struct {
	r     *rand.Rand
	frags int
}

func (g *caseGen) atom(b *strings.Builder) []Node {
	n := g.r.Intn(40)
	fmt.Fprintf(b, " A %d", n)
	ns := []Node{{Kind: Text, Text: fmt.Sprintf("a%d", n)}}
	if n%2 == 1 {
		ns = append(ns, Node{Kind: Text, Text: " "}, Node{Kind: Param, Param: n % 7})
	}
	return ns
}

// list builds the same random group for both sides.
func (g *caseGen) list(b *strings.Builder, depth int, prefix string) Node {
	op, empty := "and", "TRUE"
	if g.r.Intn(2) == 0 {
		op, empty = "or", "FALSE"
	}
	k := 1 + g.r.Intn(4)
	fmt.Fprintf(b, " L %s %d", op, k)
	l := Node{Kind: List, Prefix: prefix, Sep: " " + strings.ToUpper(op) + " ", Empty: prefix + empty}
	for i := 0; i < k; i++ {
		it := Node{Kind: Item}
		switch {
		case g.frags > 0 && g.r.Intn(5) == 0: // one name on several fragments
			it.Frag = 1 + g.r.Intn(g.frags)
			fmt.Fprintf(b, " %d", it.Frag)
		case g.frags < 8 && g.r.Intn(3) > 0:
			g.frags++
			it.Frag = g.frags
			fmt.Fprintf(b, " %d", it.Frag)
		default:
			b.WriteString(" -")
		}
		if depth > 0 && g.r.Intn(3) == 0 {
			it.Nodes = []Node{{Kind: Text, Text: "( "}, g.list(b, depth-1, ""), {Kind: Text, Text: " )"}}
		} else {
			it.Nodes = g.atom(b)
		}
		l.Nodes = append(l.Nodes, it)
	}
	return l
}

// TestAgainstModel compares Render with the Lean model (proofs/Oracle.lean).
func TestAgainstModel(t *testing.T) {
	bin := os.Getenv("SQLOPT_ORACLE")
	if bin == "" {
		t.Skip("SQLOPT_ORACLE is not set; see make oracle")
	}
	n := 200000
	if s := os.Getenv("SQLOPT_CASES"); s != "" {
		var err error
		if n, err = strconv.Atoi(s); err != nil || n < 4 {
			t.Fatalf("SQLOPT_CASES must be a number of at least 4, got %q", s)
		}
	}
	for shard := 0; shard < 4; shard++ {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			compareModel(t, bin, int64(shard)+1, n/4)
		})
	}
}

func compareModel(t *testing.T, bin string, seed int64, n int) {
	cmd := exec.Command(bin)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer in.Close()
	w, sc := bufio.NewWriter(in), bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	r := rand.New(rand.NewSource(seed))
	const batch = 200
	for done := 0; done < n; done += batch {
		var lines, want []string
		for i := 0; i < batch; i++ {
			line, got := oneCase(t, r)
			lines, want = append(lines, line), append(want, got)
		}
		w.WriteString(strings.Join(lines, "\n") + "\n")
		w.Flush()
		for i := range lines {
			if !sc.Scan() {
				t.Fatalf("model stopped: %v", sc.Err())
			}
			if sc.Text() != want[i] {
				t.Fatalf("case  %s\nGo    %s\nmodel %s", lines[i], want[i], sc.Text())
			}
		}
	}
}

func oneCase(t *testing.T, r *rand.Rand) (line, got string) {
	g := &caseGen{r: r}
	var tpl strings.Builder
	where := g.list(&tpl, 3, "WHERE ")
	q := &Query{Name: "Q", Placeholder: "$", Params: make([]string, 7), Frags: make([]Frag, g.frags+1)}
	order := Node{Kind: List, Prefix: "ORDER BY ", Sep: ", "}
	var pre, picks, post []string
	key := func(list *[]string, name string) {
		*list = append(*list, name)
		order.Nodes = append(order.Nodes, Node{Kind: Item, Nodes: []Node{{Kind: Text, Text: name}}})
	}
	for i := 0; i < r.Intn(2); i++ {
		key(&pre, fmt.Sprintf("p%d", i))
	}
	sorts := r.Intn(4)
	for i := 0; i < sorts; i++ {
		id := len(q.Frags)
		q.Frags = append(q.Frags, Frag{Name: fmt.Sprint(id), Sort: true})
		order.Nodes = append(order.Nodes, Node{Kind: Sort, Frag: id, Nodes: []Node{{Kind: Text, Text: fmt.Sprintf("k%d", id)}}})
	}
	for i := 0; i < r.Intn(3); i++ {
		key(&post, fmt.Sprintf("q%d", i))
	}
	q.Body = []Node{where, {Kind: Text, Text: "|"}, order}

	on := make([]bool, len(q.Frags))
	var sel []string
	for i := 1; i <= g.frags; i++ {
		if on[i] = r.Intn(2) == 0; on[i] {
			sel = append(sel, fmt.Sprint(i))
		}
	}
	var chosen []Pick
	for _, i := range r.Perm(sorts)[:r.Intn(sorts+1)] {
		p := Pick{Frag: g.frags + 1 + i, Desc: r.Intn(2) == 0}
		chosen = append(chosen, p)
		picks = append(picks, fmt.Sprintf("k%d %s", p.Frag, map[bool]string{false: "ASC", true: "DESC"}[p.Desc]))
	}
	text, params, err := Render(q, on, chosen)
	if err != nil {
		t.Fatal(err)
	}
	cond, keys, _ := strings.Cut(text, "|")
	keys = strings.ReplaceAll(strings.TrimPrefix(keys, "ORDER BY "), ",", "")
	args := strings.Trim(fmt.Sprint(params), "[]")
	line = strings.Join(sel, " ") + "|" + strings.TrimSpace(tpl.String()) + "|" +
		strings.Join(pre, " ") + "|" + strings.Join(picks, " ") + "|" + strings.Join(post, " ")
	return line, cond + "|" + keys + "|" + args
}

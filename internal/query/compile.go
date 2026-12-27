package query

import (
	"strings"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

// fragInfo is one name. frags[0] stands for the query itself.
type fragInfo struct {
	name    string
	sort    bool
	fixed   bool
	line    int      // first use
	tok     int      // first use
	within  []int    // names that enclose one of its fragments in the SQL text
	parent  int      // name that must be selected first
	aliases []string // relations defined by its optional JOINs
	params  []int    // values passed when selecting it
	or      bool     // marks an OR condition
	other   bool     // marks something else
}

type compiler struct {
	file  string
	raw   rawQuery
	toks  []token
	match []int
	arms  []*arm
	ctes  []*cte
	read  map[int]bool // tokens where the name of a table was read
	// derived holds the parentheses around the subqueries of FROM clauses.
	derived map[int]bool
	ors     []int  // where a marker on an OR condition, or a CTE with one, is used
	outer   []span // outer joins: their ON and the side that can be NULL
	frags   []fragInfo
	owner   []int    // innermost name around every token, 0 for none
	names   []string // parameters
	index   map[string]int
	body    []rt.Node
	sorts   bool
	bare    bool            // LexOptions.BareColumns
	tenant  map[string]bool // values compared with the column of a listed table, or stored there
	only    int             // the parameter of the only one of these, or -1
	filters choices
	known   map[*cte]choices
	crowded bool // the choices of a query are too many
}

// ctx is what the enclosing SQL means for a marker.
type ctx struct {
	path []int // names around this point, innermost last
	inOR bool  // a condition that becomes TRUE here widens the result
}

func (x ctx) enter(id int) ctx {
	x.path = append(x.path[:len(x.path):len(x.path)], id)
	return x
}

// place says what a marker is attached to.
type place string

const (
	onAnd   place = "AND condition"
	onOr    place = "OR condition"
	onJoin  place = "JOIN"
	onOrder place = "ORDER BY item"
	onSet   place = "SET item"
	onSort  place = "sort key"
)

func compile(file string, raw rawQuery) (*compiler, error) {
	if n := len(raw.toks); n > 0 && raw.toks[n-1].punct(";") && raw.toks[n-1].mark == nil {
		raw.toks = raw.toks[:n-1]
	}
	c := &compiler{file: file, raw: raw, toks: raw.toks, index: map[string]int{}, read: map[int]bool{}, derived: map[int]bool{}, tenant: map[string]bool{}, only: -1}
	if len(c.toks) == 0 {
		return nil, c.fail(0, "empty query")
	}
	c.frags = []fragInfo{{name: raw.name}}
	c.owner = make([]int, len(c.toks))
	if err := c.matchParens(); err != nil {
		return nil, err
	}
	if !statements[c.keyword(0)] && !c.punct(0, "(") {
		return nil, c.fail(0, "only SELECT, INSERT, UPDATE and DELETE are supported")
	}
	for i, t := range c.toks {
		// The checks below do not see relations used by these commands.
		if kw := c.keyword(i); kw == "table" || kw == "merge" {
			return nil, c.fail(i, "%s is not supported", strings.ToUpper(t.text))
		}
		if c.keyword(i) == "replace" && c.word(i+1, "into") && !c.word(i-1, "or") { // WITH ... REPLACE INTO t
			return nil, c.fail(i, "REPLACE is not supported; use INSERT OR REPLACE")
		}
		if t.kind == tString && (c.word(i-1, "into") || c.punct(i-1, ".") || c.punct(i+1, ".")) { // SQLite reads a name here
			return nil, c.fail(i, "write the name %s without single quotes", t.text)
		}
		if c.keyword(i) == "in" && !c.punct(i+1, "(") && !c.inPosition(i) { // SQLite reads a table here
			return nil, c.fail(i, "something in parentheses is needed after IN")
		}
		// What these words mean depends on the next word, which would be another
		// one after a cut.
		if t.text == "." || t.is("as") || t.is("distinct") {
			if i+1 == len(c.toks) || c.punct(i+1, ",") || c.punct(i+1, ")") {
				return nil, c.fail(i, "something is missing after %q", t.text)
			}
		}
		if t.kind == tParam {
			if _, ok := c.index[t.id]; !ok {
				c.index[t.id] = len(c.names)
				c.names = append(c.names, t.id)
			}
		}
	}
	if err := c.analyze(0, len(c.toks), nil); err != nil {
		return nil, err
	}
	var err error
	if c.body, err = c.statement(0, len(c.toks), ctx{}); err != nil {
		return nil, err
	}
	for i, t := range c.toks {
		if t.mark != nil && !t.mark.used {
			if t.mark.kind == "sort" {
				return nil, c.fail(i, "@sort %s must be before one item of ORDER BY", t.mark.name)
			}
			return nil, c.fail(i, "@opt %s must be before one condition, one JOIN, one ORDER BY item or one SET item", t.mark.name)
		}
	}
	if err := c.checkCTEs(); err != nil {
		return nil, err
	}
	if err := c.checkNames(); err != nil {
		return nil, err
	}
	if err := c.depend(); err != nil {
		return nil, err
	}
	c.placeParams()
	return c, nil
}

// inPosition reports whether token i is directly inside position(...).
func (c *compiler) inPosition(i int) bool {
	for i--; i >= 0; i-- {
		if m := c.match[i]; m > i {
			return c.word(i-1, "position")
		} else if m != -1 {
			i = m
		}
	}
	return false
}

// ---- template building ----

type builder struct{ nodes []rt.Node }

func (b *builder) text(s string) {
	if s == "" {
		return
	}
	if n := len(b.nodes); n > 0 && b.nodes[n-1].Kind == rt.Text {
		b.nodes[n-1].Text += s
		return
	}
	b.nodes = append(b.nodes, rt.Node{Kind: rt.Text, Text: s})
}

func (b *builder) add(ns ...rt.Node) {
	for _, n := range ns {
		if n.Kind == rt.Text {
			b.text(n.Text)
		} else {
			b.nodes = append(b.nodes, n)
		}
	}
}

func (c *compiler) marked(lo, hi int) bool {
	for i := lo; i < hi; i++ {
		if c.toks[i].mark != nil {
			return true
		}
	}
	return false
}

func (c *compiler) token(b *builder, i int, gap bool) {
	t := c.toks[i]
	if gap {
		b.text(t.gap)
	}
	if t.kind == tParam {
		b.add(rt.Node{Kind: rt.Param, Param: c.index[t.id]})
	} else {
		b.text(t.text)
	}
}

// flat copies tokens; markers may appear only in statements in parentheses.
func (c *compiler) flat(b *builder, lo, hi int, x ctx, gap bool) error {
	for i := lo; i < hi; i++ {
		c.token(b, i, gap || i > lo)
		if c.isStatement(i) {
			m := c.match[i]
			ns, err := c.statement(i+1, m, x)
			if err != nil {
				return err
			}
			b.add(ns...)
			i = m - 1
		}
	}
	return nil
}

func (c *compiler) statement(lo, hi int, x ctx) ([]rt.Node, error) {
	b := &builder{}
	distinctOn := false
	for _, cl := range c.clauses(lo, hi) {
		var err error
		switch {
		case cl.kw == "except" && c.marked(cl.lo, hi):
			return nil, c.fail(cl.lo, "markers after EXCEPT are not supported: leaving a condition out would widen the result")
		case !c.marked(cl.lo, cl.hi):
			err = c.flat(b, cl.lo, cl.hi, x, true)
		case cl.kw == "on":
			return nil, c.fail(cl.lo, "markers inside ON CONFLICT are not supported")
		case cl.kw == "limit" || cl.kw == "offset" || cl.kw == "fetch":
			return nil, c.fail(cl.lo, "markers inside %s are not supported: LIMIT NULL is no limit", strings.ToUpper(cl.kw))
		case cl.kw == "using":
			err = c.tables(b, cl.lo, cl.hi, x)
		case cl.kw == "from":
			err = c.from(b, cl, x)
		case cl.kw == "where" || cl.kw == "having":
			err = c.condition(b, cl.lo, cl.hi, x)
		case cl.kw == "set":
			err = c.set(b, cl, x)
		case cl.kw == "order":
			err = c.orderBy(b, cl, x, distinctOn)
		default:
			err = c.flat(b, cl.lo, cl.hi, x, true)
		}
		if err != nil {
			return nil, err
		}
		distinctOn = distinctOn || c.word(cl.body+1, "on") // nothing else puts ON there
	}
	return b.nodes, nil
}

// fragment registers the marker at tok, which covers tokens [lo,hi).
func (c *compiler) fragment(tok, lo, hi int, p place, x ctx) (int, error) {
	m := c.toks[tok].mark
	if (m.kind == "sort") != (p == onSort) {
		return 0, c.fail(tok, "@%s %s cannot mark a %s", m.kind, m.name, p)
	}
	m.used = true
	switch m.name {
	case "All", "One", "Exec", "OrderBy", "Sort", "Everything":
		return 0, c.fail(tok, "%s is a reserved name", m.name)
	}
	if x.inOR && (p == onAnd || p == onJoin) {
		return 0, c.fail(tok, "@opt %s marks a %s inside an OR: forgetting it would show more rows; remove the marker or mark the whole group", m.name, p)
	}
	if p == onOr && c.inOuter(tok) {
		return 0, c.fail(tok, "@opt %s marks an OR condition in an outer join: without it a row is not found, and a query that looks for missing rows would show more", m.name)
	}
	if p == onOr {
		c.ors = append(c.ors, tok)
	}
	id := 0
	for i := 1; i < len(c.frags); i++ {
		if c.frags[i].name == m.name {
			id = i
		}
	}
	if id == 0 {
		id = len(c.frags)
		c.frags = append(c.frags, fragInfo{name: m.name, sort: p == onSort, line: m.line, tok: tok})
	} else if p == onSort || c.frags[id].sort {
		return 0, c.fail(tok, "%s is used twice; a @sort name must be unique", m.name)
	}
	f := &c.frags[id]
	f.or = f.or || p == onOr
	f.other = f.other || p != onOr
	for _, o := range x.path {
		if o == id {
			return 0, c.fail(tok, "%s is inside another fragment named %s", m.name, m.name)
		}
	}
	if len(x.path) > 0 {
		f.within = append(f.within, x.path[len(x.path)-1])
	}
	for i := lo; i < hi; i++ {
		c.owner[i] = id
	}
	return id, nil
}

func (c *compiler) from(b *builder, cl clause, x ctx) error {
	starts := append(c.joinStarts(cl.body, cl.hi), cl.hi)
	if err := c.tables(b, cl.lo, starts[0], x); err != nil {
		return err
	}
	for k := 0; k+1 < len(starts); k++ {
		s, e := starts[k], starts[k+1]
		if c.toks[s].mark == nil {
			if err := c.join(b, s, e, x); err != nil {
				return err
			}
			continue
		}
		id, err := c.fragment(s, s, e, onJoin, x)
		if err != nil {
			return err
		}
		conds, joined := 0, false
		for i := range c.top(s, e) {
			switch c.keyword(i) {
			case "join":
				joined = true
			case "right", "full":
				if !joined { // else the function right()
					return c.fail(i, "RIGHT and FULL JOIN cannot be optional")
				}
			case "on", "using", "natural", "cross":
				conds++
			}
			if c.punct(i, ",") {
				return c.fail(i, "an optional JOIN cannot be followed by a comma")
			}
		}
		if conds != 1 {
			return c.fail(s, "an optional JOIN needs its own ON or USING")
		}
		for _, a := range c.arms {
			for _, r := range a.refs {
				if r.pos == s {
					c.frags[id].aliases = append(c.frags[id].aliases, r.alias)
				}
			}
		}
		in := &builder{}
		if err := c.join(in, s, e, x.enter(id)); err != nil {
			return err
		}
		b.add(rt.Node{Kind: rt.Opt, Frag: id, Nodes: in.nodes})
	}
	return nil
}

func (c *compiler) join(b *builder, lo, hi int, x ctx) error {
	for i := range c.top(lo, hi) {
		if c.keyword(i) == "on" {
			if err := c.tables(b, lo, i, x); err != nil {
				return err
			}
			return c.condition(b, i, hi, x)
		}
	}
	return c.tables(b, lo, hi, x)
}

// tables copies relations. Markers may appear only in subqueries that are
// relations themselves, not in the arguments of a function or in the ON of a
// join in parentheses, which nobody looks at.
func (c *compiler) tables(b *builder, lo, hi int, x ctx) error {
	for i := lo; i < hi; i++ {
		if !c.isStatement(i) {
			continue
		}
		if !c.derived[i] && c.marked(i, c.match[i]) {
			return c.fail(i, "markers are not allowed in this subquery: it is no relation of FROM; write the JOIN without parentheses, or put the subquery into WHERE")
		}
		i = c.match[i]
	}
	return c.flat(b, lo, hi, x, true)
}

// itemMark returns the marked token of an item, before or after its
// separator, or 0.
func (c *compiler) itemMark(it boolItem) int {
	if c.toks[it.sep].mark != nil {
		return it.sep
	}
	if it.lo < it.hi && c.toks[it.lo].mark != nil {
		return it.lo
	}
	return 0
}

// condition builds "WHERE cond", "HAVING cond" or "ON cond".
func (c *compiler) condition(b *builder, kw, hi int, x ctx) error {
	b.text(c.toks[kw].gap)
	word := strings.ToUpper(c.toks[kw].text)
	return c.boolean(b, kw+1, hi, x, word+" ", true)
}

func (c *compiler) boolean(b *builder, lo, hi int, x ctx, prefix string, clause bool) error {
	items, op := c.splitBool(lo, hi)
	marked := false
	for _, it := range items {
		if it.lo >= it.hi {
			return c.fail(it.lo, "condition expected")
		}
		marked = marked || c.itemMark(it) != 0
	}
	if !marked {
		b.text(strings.TrimSpace(prefix))
		x.inOR = x.inOR || op == "or" || op == "mixed"
		for _, it := range items {
			if it.sep != 0 {
				c.token(b, it.sep, true)
			}
			if err := c.item(b, it.span, x, true); err != nil {
				return err
			}
		}
		return nil
	}
	list, p := rt.Node{Kind: rt.List, Prefix: prefix}, onAnd
	switch op {
	case "mixed":
		return c.fail(lo, "AND and OR are mixed at the level of a marker; add parentheses")
	case "or":
		list.Sep, list.Empty, p = " OR ", prefix+"FALSE", onOr
	default:
		if op == "" && !clause {
			return c.fail(lo, "a group with one condition is ambiguous; put the marker before the parenthesis")
		}
		list.Sep, list.Empty = " AND ", prefix+"TRUE"
	}
	for i := range c.top(lo, hi) {
		if c.punct(i, ",") { // FROM a JOIN b ON x, c
			return c.fail(i, "a condition with markers cannot be followed by a comma")
		}
	}
	for _, it := range items {
		y := x
		y.inOR = op == "or" // an AND list with markers is never inside an OR
		id := 0
		if m := c.itemMark(it); m != 0 {
			var err error
			if id, err = c.fragment(m, it.lo, it.hi, p, x); err != nil {
				return err
			}
			y = y.enter(id)
		}
		in := &builder{}
		if err := c.item(in, it.span, y, false); err != nil {
			return err
		}
		list.Nodes = append(list.Nodes, rt.Node{Kind: rt.Item, Frag: id, Nodes: in.nodes})
	}
	b.add(list)
	return nil
}

// item copies one condition. Markers inside it are allowed only where leaving
// a fragment out can never turn into a negation.
func (c *compiler) item(b *builder, s span, x ctx, gap bool) error {
	lo, hi := s.lo, s.hi
	if !c.marked(lo+1, hi) {
		return c.flat(b, lo, hi, x, gap)
	}
	g := c.match[hi-1]
	switch {
	case g == lo && !c.isStatement(g):
		c.token(b, lo, gap)
		if err := c.boolean(b, lo+1, hi-1, x, "", false); err != nil {
			return err
		}
		c.token(b, hi-1, true)
		return nil
	case g == lo+1 && c.word(lo, "exists"),
		c.word(g-1, "in") && c.isStatement(g) && c.operand(lo, g-1) && !c.marked(lo+1, g):
		return c.flat(b, lo, hi, x, gap)
	}
	i := lo + 1
	for c.toks[i].mark == nil {
		i++
	}
	m := c.toks[i].mark
	return c.fail(i, "@%s %s: markers are not allowed inside NOT or inside an expression; leaving a condition out could widen the result", m.kind, m.name)
}

// operand reports whether [lo,hi) is a column, value, call or tuple. Anything
// with an operator could negate what follows, as in "false = a IN (...)".
func (c *compiler) operand(lo, hi int) bool {
	value := false // the previous token was a name or a literal
	for i := range c.top(lo, hi) {
		switch t := c.toks[i]; {
		case t.kind == tPunct || t.text == "::":
			value = false
		case t.kind == tOp || value || t.is("not"):
			return false
		default:
			value = true
		}
	}
	return true
}

// splitComma splits a list at its top level commas.
func (c *compiler) splitComma(lo, hi int) []boolItem {
	items := []boolItem{{span: span{lo, hi}}}
	for i := range c.top(lo, hi) {
		if c.punct(i, ",") {
			items[len(items)-1].hi = i
			items = append(items, boolItem{sep: i, span: span{i + 1, hi}})
		}
	}
	return items
}

func (c *compiler) set(b *builder, cl clause, x ctx) error {
	b.text(c.toks[cl.lo].gap)
	list := rt.Node{Kind: rt.List, Prefix: "SET ", Sep: ", ", Needed: true}
	for _, it := range c.splitComma(cl.body, cl.hi) {
		if it.lo >= it.hi {
			return c.fail(cl.lo, "SET item expected")
		}
		id, y := 0, x
		if m := c.itemMark(it); m != 0 {
			var err error
			if id, err = c.fragment(m, it.lo, it.hi, onSet, x); err != nil {
				return err
			}
			y = y.enter(id)
		}
		in := &builder{}
		if err := c.flat(in, it.lo, it.hi, y, false); err != nil {
			return err
		}
		list.Nodes = append(list.Nodes, rt.Node{Kind: rt.Item, Frag: id, Nodes: in.nodes})
	}
	b.add(list)
	return nil
}

func (c *compiler) orderBy(b *builder, cl clause, x ctx, distinctOn bool) error {
	items := c.splitComma(cl.body, cl.hi)
	b.text(c.toks[cl.lo].gap)
	list := rt.Node{Kind: rt.List, Prefix: "ORDER BY ", Sep: ", "}
	state := 0 // 0 before, 1 in, 2 after the @sort keys
	for _, t := range items {
		if t.lo >= t.hi {
			return c.fail(cl.lo, "ORDER BY item expected")
		}
		m := c.itemMark(t)
		in := &builder{}
		if m == 0 || c.toks[m].mark.kind == "opt" {
			if state == 1 {
				state = 2
			}
			id, y := 0, x
			if m != 0 {
				var err error
				if id, err = c.fragment(m, t.lo, t.hi, onOrder, x); err != nil {
					return err
				}
				y = y.enter(id)
			}
			if err := c.flat(in, t.lo, t.hi, y, false); err != nil {
				return err
			}
			list.Nodes = append(list.Nodes, rt.Node{Kind: rt.Item, Frag: id, Nodes: in.nodes})
			continue
		}
		if distinctOn {
			return c.fail(m, "@sort cannot be combined with DISTINCT ON")
		}
		if state == 2 {
			return c.fail(m, "@sort keys must be next to each other")
		}
		if state == 0 && c.sorts {
			return c.fail(m, "only one ORDER BY per query can have @sort")
		}
		state, c.sorts = 1, true
		id, err := c.fragment(m, t.lo, t.hi, onSort, x)
		if err != nil {
			return err
		}
		n := rt.Node{Kind: rt.Sort, Frag: id}
		end := t.hi
		if c.word(end-2, "nulls") {
			end -= 2
			n.Text = " NULLS " + strings.ToUpper(c.toks[end+1].text)
		}
		for i := range c.top(t.lo, end) {
			if c.keyword(i) == "using" {
				return c.fail(i, "ORDER BY ... USING is not supported with @sort")
			}
		}
		// Else a column: d.desc, or in SQLite just desc.
		n.Fixed = (c.word(end-1, "asc") || c.word(end-1, "desc")) && !c.punct(end-2, ".") && !c.startsOperand(end-1)
		c.frags[id].fixed = n.Fixed
		if err := c.flat(in, t.lo, end, x, false); err != nil {
			return err
		}
		n.Nodes = in.nodes
		list.Nodes = append(list.Nodes, n)
	}
	b.add(list)
	return nil
}

// ---- dependencies ----

func (c *compiler) ancestors(id int) map[int]bool {
	m := map[int]bool{}
	for ; id != 0; id = c.frags[id].parent {
		m[id] = true
	}
	return m
}

// depend finds the parent of every name: the innermost of the names around
// its fragments and of the optional JOINs whose aliases they use.
func (c *compiler) depend() error {
	declared := map[string]int{}
	for _, a := range c.arms {
		for _, r := range a.refs {
			declared[r.alias]++
		}
	}
	def := map[string]int{}
	for id, f := range c.frags {
		for _, al := range f.aliases {
			if al == "" {
				return c.fail(f.tok, "an optional JOIN needs an alias")
			}
			if declared[al] > 1 {
				return c.fail(f.tok, "alias %s of an optional JOIN must be unique in the query", al)
			}
			def[al] = id
		}
	}
	need := make([]map[int]int, len(c.frags)) // name -> parent candidate -> token
	add := func(id, on, tok int) {
		if need[id] == nil {
			need[id] = map[int]int{}
		}
		if _, ok := need[id][on]; !ok {
			need[id][on] = tok
		}
	}
	for id, f := range c.frags {
		for _, w := range f.within {
			add(id, w, f.tok)
		}
	}
	for i, t := range c.toks {
		j := def[c.id(i)]
		if c.punct(i-1, ".") || c.word(i-1, "as") || c.owner[i] == j {
			continue
		}
		if c.owner[i] == 0 {
			return c.fail(i, "%s comes from the optional JOIN %s (line %d) but is always used", t.id, c.frags[j].name, c.frags[j].line)
		}
		add(c.owner[i], j, i)
	}
	busy, done := make([]bool, len(c.frags)), make([]bool, len(c.frags))
	var resolve func(id int) error
	resolve = func(id int) error {
		if done[id] {
			return nil
		}
		f := &c.frags[id]
		if busy[id] {
			return c.fail(f.tok, "%s depends on itself", f.name)
		}
		busy[id] = true
		for j := range c.frags {
			tok, ok := need[id][j]
			if !ok {
				continue
			}
			if err := resolve(j); err != nil {
				return err
			}
			switch {
			case c.ancestors(f.parent)[j]:
			case f.parent == 0 || c.ancestors(j)[f.parent]:
				f.parent = j
			default:
				return c.fail(tok, "%s needs both %s and %s; it may depend on one chain of names only",
					f.name, c.frags[f.parent].name, c.frags[j].name)
			}
		}
		done[id] = true
		return nil
	}
	for id := range c.frags {
		if err := resolve(id); err != nil {
			return err
		}
	}
	return nil
}

// placeParams gives each parameter to the innermost fragment that covers all
// of its uses. Values used by sort keys belong to the fragment around them.
func (c *compiler) placeParams() {
	at := map[int]int{}
	for i, t := range c.toks {
		if t.kind != tParam {
			continue
		}
		o := c.owner[i]
		if c.frags[o].sort {
			o = c.frags[o].parent
		}
		p := c.index[t.id]
		if other, ok := at[p]; ok {
			up := c.ancestors(other)
			for o != 0 && !up[o] {
				o = c.frags[o].parent
			}
		}
		at[p] = o
	}
	for p := range c.names {
		f := &c.frags[at[p]]
		f.params = append(f.params, p)
	}
}

func (c *compiler) query(placeholder string) *rt.Query {
	q := &rt.Query{Name: c.raw.name, Placeholder: placeholder, Params: c.names, Filters: c.filters, Body: c.body}
	for i, f := range c.frags {
		if i == 0 {
			q.Frags = append(q.Frags, rt.Frag{})
			continue
		}
		q.Frags = append(q.Frags, rt.Frag{Name: f.name, Parent: f.parent, Sort: f.sort})
	}
	return q
}

// written returns the file's own SQL with comments removed and values
// replaced by placeholders. It does not go through the template.
func (c *compiler) written(placeholder string) string { return c.source(placeholder, nil) }

// grouped returns the same with parentheses around conditions and their parts.
func (c *compiler) grouped(placeholder string) string {
	var spans []span
	for _, a := range c.arms {
		for _, cond := range a.conds {
			spans = append(spans, cond)
			items, _ := c.splitBool(cond.lo, cond.hi)
			for _, it := range items {
				spans = append(spans, it.span)
			}
		}
	}
	return c.source(placeholder, spans)
}

// source writes the tokens again, with parentheses around the spans.
func (c *compiler) source(placeholder string, spans []span) string {
	q := &rt.Query{Placeholder: placeholder, Params: c.names}
	b := &builder{}
	for i := range c.toks {
		for _, s := range spans {
			if s.hi == i {
				b.text(")")
			}
		}
		b.text(c.toks[i].gap)
		for _, s := range spans {
			if s.lo == i {
				b.text("(")
			}
		}
		c.token(b, i, false)
	}
	for _, s := range spans {
		if s.hi == len(c.toks) {
			b.text(")")
		}
	}
	q.Body = b.nodes
	text, _, _ := rt.Render(q, nil, nil)
	return text
}

// explicit renders the template with every fragment selected and every
// condition wrapped in parentheses. If the database reads it as the same
// statement as written(), the fragments were cut at the right places.
func (c *compiler) explicit(placeholder string) string {
	q := c.query(placeholder)
	q.Body = parens(q.Body)
	on := make([]bool, len(q.Frags))
	for i := range on {
		on[i] = true
	}
	text, _, _ := rt.Render(q, on, nil)
	return text
}

func parens(ns []rt.Node) []rt.Node {
	out := make([]rt.Node, len(ns))
	for i, n := range ns {
		n.Nodes = parens(n.Nodes)
		if n.Kind == rt.List {
			for j := range n.Nodes {
				k := &n.Nodes[j]
				switch {
				case k.Kind == rt.Sort:
					*k = rt.Node{Kind: rt.Item, Nodes: append(k.Nodes, rt.Node{Kind: rt.Text, Text: k.Text})}
				case n.Sep != ", ":
					k.Nodes = append(append([]rt.Node{{Kind: rt.Text, Text: "("}}, k.Nodes...), rt.Node{Kind: rt.Text, Text: ")"})
				}
			}
		}
		out[i] = n
	}
	return out
}

package query

import (
	"fmt"
	"iter"
	"slices"
)

// tableRef is one relation in a FROM clause.
type tableRef struct {
	table    string // "" for a subquery or function
	alias    string
	pos      int      // index of the first token of the join (or of the relation)
	rel      span     // a subquery or function without its alias
	nullable bool     // on the nullable side of an outer join
	outer    bool     // joined with RIGHT or FULL: its ON does not filter
	on       span     // ON condition, empty when absent
	inner    bool     // the ON filters: that of an inner join, on no side that can be NULL
	renamed  bool     // d(a, b): the columns have other names than in the table
	schema   bool     // written with a schema, so it is no common table expression
	columns  []string // the new names, if it is renamed
}

type span struct{ lo, hi int }

// arm is one SELECT (a UNION has several), UPDATE or DELETE.
type arm struct {
	parent *arm
	kind   string // insert, update, delete or "" for the rest
	stmt   int    // first token of the statement, which a UNION shares
	lo, hi int
	refs   []*tableRef
	where  span
	list   span   // what SELECT or VALUES returns
	except bool   // on the right of an EXCEPT
	target string // table of an INSERT or UPDATE OR REPLACE
	// columns are those that an INSERT names, if it does.
	columns       []string
	written       []*tableRef // for an INSERT, the row that is there and "excluded"
	joints        []joint
	joined        []joinAlias
	group, having span

	conds     []span // WHERE, HAVING and ON conditions
	arguments []span // of the functions in FROM
	conflicts []span // from ON CONFLICT to the next clause, and the WHERE of its target
	condition bool   // inside one of the conds of an arm around it
	replace   bool   // INSERT or UPDATE OR REPLACE
	skips     int    // the word IGNORE or REPLACE after INSERT OR or UPDATE OR, or 0
	as        string // alias of the INSERT target
	updates   []span // WHERE of every DO UPDATE, empty when absent
}

// cte is one item of a WITH clause.
type cte struct {
	name string
	span
	scope     span // the statement that can read it
	recursive bool
	marked    bool // contains markers, directly or through another cte
	or        bool // the same for markers on OR conditions
}

// insertTarget returns the table name after INSERT [OR x] INTO, and its alias.
func (c *compiler) insertTarget(lo, hi int) (name, alias string) {
	for i := range c.top(lo, hi) {
		if c.word(i, "into") {
			c.read[i+1] = true
			name, i = c.dotted(i + 1)
			if c.word(i, "as") {
				return name, c.id(i + 1)
			}
			return name, name
		}
	}
	return "", ""
}

// skips returns the word after the OR at token i if it lets a statement go on
// after a conflict with another row, or 0.
func (c *compiler) skips(i int) int {
	if c.word(i, "or") && (c.word(i+1, "ignore") || c.word(i+1, "replace")) {
		return i + 1
	}
	return 0
}

type clause struct {
	kw       string
	lo, body int
	hi       int
}

func (c *compiler) fail(tok int, f string, a ...any) error {
	line := c.raw.line
	if tok < len(c.toks) {
		line = c.toks[tok].line
	}
	return &Error{c.file, line, c.raw.name, fmt.Sprintf(f, a...)}
}

// matchParens fills c.match for ( ) and [ ].
func (c *compiler) matchParens() error {
	c.match = make([]int, len(c.toks))
	var st []int
	for i, t := range c.toks {
		c.match[i] = -1
		switch t.text {
		case "(", "[":
			st = append(st, i)
		case ")", "]":
			want := map[string]string{")": "(", "]": "["}[t.text]
			if len(st) == 0 || c.toks[st[len(st)-1]].text != want {
				return c.fail(i, "unbalanced %q", t.text)
			}
			o := st[len(st)-1]
			st = st[:len(st)-1]
			c.match[o], c.match[i] = i, o
		case ";":
			return c.fail(i, "one statement per query")
		}
	}
	if len(st) > 0 {
		return c.fail(st[0], "unbalanced %q", c.toks[st[0]].text)
	}
	return nil
}

// top yields the tokens of [lo,hi) that are not in parentheses.
func (c *compiler) top(lo, hi int) iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := lo; i < hi; i++ {
			if m := c.match[i]; m != -1 {
				i = max(i, m) // never back, even if [lo,hi) is not balanced
			} else if !yield(i) {
				return
			}
		}
	}
}

// keyword returns the word at i, or "" if it can only be a name there.
func (c *compiler) keyword(i int) string {
	if c.toks[i].kind != tWord || c.punct(i-1, ".") || c.word(i-1, "as") && c.keyword(i-1) == "as" {
		return ""
	}
	return c.toks[i].id
}

// id returns the identifier at i, or "".
func (c *compiler) id(i int) string {
	if i >= len(c.toks) || c.toks[i].kind == tParam {
		return ""
	}
	return c.toks[i].id
}

// dotted returns the last part of a name like schema.table and what follows.
func (c *compiler) dotted(i int) (string, int) {
	name := c.id(i)
	for i++; c.punct(i, ".") && c.id(i+1) != ""; i += 2 {
		name = c.id(i + 1)
	}
	return name, i
}

func (c *compiler) punct(i int, p string) bool {
	return i >= 0 && i < len(c.toks) && c.toks[i].punct(p)
}

func (c *compiler) word(i int, w string) bool {
	return i >= 0 && i < len(c.toks) && c.toks[i].is(w)
}

// isStatement reports whether token i opens parentheses around a statement.
func (c *compiler) isStatement(i int) bool {
	if !c.punct(i, "(") {
		return false
	}
	if c.isStatement(i + 1) { // ((SELECT 1) UNION ...), but not ((SELECT 1) = 1)
		switch next := c.match[i+1] + 1; c.toks[next].text {
		case ")":
			return true
		default:
			return setOps[c.keyword(next)] || afterStatement[c.keyword(next)]
		}
	}
	return statements[c.keyword(i+1)]
}

var (
	statements     = set("select", "with", "values", "insert", "update", "delete")
	setOps         = set("union", "intersect", "except")
	afterStatement = set("order", "limit", "offset", "fetch", "for")
	// tails are the clauses in which sqlopt only copies.
	tails = set("limit", "offset", "fetch", "for", "returning")
)

func set(words ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range words {
		m[w] = true
	}
	return m
}

var (
	beforeOperand = set("select", "distinct", "where", "having", "by", "on", "set", "returning",
		"and", "or", "not", "when", "then", "else", "case", "between", "in", "is", "escape")
	likeWords = set("like", "glob", "match", "regexp") // SQLite allows them as names too
	// operandNames are those of beforeOperand that can be columns: ON a = by LIMIT 1.
	operandNames = set("by", "set", "escape", "between")
)

// startsOperand reports whether an expression or a name has to start at token i. SQLite
// reads some keywords as a name there: WHEN end = 1, AND offset = 1.
// i is not the first token of the query, which is none of these words.
func (c *compiler) startsOperand(i int) bool {
	if op := i - 1; likeWords[c.keyword(op)] {
		if c.word(op-1, "not") { // a NOT LIKE end, but not NOT like
			op--
		}
		return !c.startsOperand(op)
	}
	if operandNames[c.keyword(i-1)] && c.startsOperand(i-1) { // the word before is a column
		return false
	}
	return c.distinctFrom(i-1) || c.toks[i-1].kind == tOp || c.punct(i-1, "(") || c.punct(i-1, ",") || beforeOperand[c.keyword(i-1)]
}

// distinctFrom reports whether token i is the FROM of IS [NOT] DISTINCT FROM.
// Nothing else can follow these words.
func (c *compiler) distinctFrom(i int) bool {
	return c.word(i-1, "distinct") && (c.word(i-2, "is") || c.word(i-2, "not"))
}

// clauses splits [lo,hi) at its clause keywords, ignoring parentheses.
func (c *compiler) clauses(lo, hi int) []clause {
	out := []clause{{lo: lo, body: lo, hi: hi}}
	stmt, del := c.punct(lo, "("), false // (SELECT ...) FOR UPDATE
	var on bool                          // in the ON of a join
	start := func(i, n int) {
		on = false
		out[len(out)-1].hi = i
		out = append(out, clause{kw: c.toks[i].id, lo: i, body: i + n, hi: hi})
	}
	// column reports whether the keyword at i is a name. A FROM has columns only
	// in its ONs: FROM match LIMIT 1, but FROM t JOIN u ON offset, v.
	column := func(i int) bool {
		if out[len(out)-1].kw == "from" && !on && !c.punct(i-1, ",") {
			return false
		}
		return c.startsOperand(i)
	}
	for i := range c.top(lo, hi) {
		if c.keyword(i) == "join" || c.punct(i, ",") {
			on = false
		}
		switch kw := c.keyword(i); {
		case kw == "with":
			if i == lo || out[len(out)-1].kw == "insert" { // INSERT INTO t WITH ... SELECT
				start(i, 1)
			}
		case kw == "insert" || kw == "update" || kw == "delete":
			if !stmt { // else FOR UPDATE, DO UPDATE
				stmt, del = true, kw == "delete"
				start(i, 1)
			}
		case kw == "select":
			stmt = true
			start(i, 1)
		case kw == "from":
			if !c.distinctFrom(i) {
				start(i, 1)
			}
		case kw == "using":
			if del { // DELETE FROM a USING b JOIN c USING (id)
				del = false
				start(i, 1)
			}
		case kw == "set":
			// Else SEARCH ... SET, CYCLE ... SET, an alias or a column.
			if out[len(out)-1].kw == "update" || c.word(i-1, "update") && c.word(i-2, "do") {
				start(i, 1)
			}
		case tails[kw] && column(i):
		case kw == "where" || kw == "having" || tails[kw] || setOps[kw]:
			start(i, 1)
		case kw == "group" || kw == "order":
			if c.word(i+1, "by") {
				start(i, 2)
			}
		case kw == "on":
			on = true
			if c.word(i+1, "conflict") {
				next, target := i+2, c.punct(i+2, "(")
				if target {
					next = c.match[next] + 1
				}
				if c.word(next, "on") || c.word(next, "do") || target && c.word(next, "where") { // else a column or a function
					start(i, 1)
				}
			}
		case kw == "window":
			if c.word(i+2, "as") { // else an alias
				start(i, 1)
			}
		}
	}
	return out
}

// analyze records every arm and relation below [lo,hi).
func (c *compiler) analyze(lo, hi int, parent *arm) error {
	a := &arm{parent: parent, stmt: lo, lo: lo, hi: hi}
	if parent != nil {
		a.condition = parent.condition
		for _, s := range slices.Concat(parent.conds, parent.conflicts) {
			a.condition = a.condition || s.lo <= lo && lo < s.hi
		}
	}
	c.arms = append(c.arms, a)
	conflict, update := false, false
	for _, cl := range c.clauses(lo, hi) {
		switch cl.kw {
		case "insert":
			a.kind = cl.kw
			a.target, a.as = c.insertTarget(cl.body, cl.hi)
			a.written = []*tableRef{{table: a.target, alias: a.as}, {table: a.target, alias: "excluded"}}
			a.replace = c.word(cl.body+1, "replace")
			a.skips = c.skips(cl.body)
			for i := cl.body; i < cl.hi && !c.word(i, "values") && !c.isStatement(i); i++ {
				if c.punct(i, "(") {
					a.columns = append(a.columns, c.firstWords(i)...)
				}
			}
		case "delete":
			a.kind = cl.kw
		case "update":
			a.kind = cl.kw
			at := cl.body
			if c.word(at, "or") { // UPDATE OR IGNORE t
				a.replace = c.word(at+1, "replace")
				a.skips = c.skips(at)
				at += 2
			}
			if _, err := c.relation(at, cl.hi, a, at); err != nil {
				return err
			}
			if a.replace {
				a.target = a.refs[0].table
			}
		case "select":
			a.list = span{cl.body, cl.hi}
		case "from", "using":
			if err := c.relations(cl.body, cl.hi, a); err != nil {
				return err
			}
		case "with":
			recursive := c.word(cl.body, "recursive")
			for _, it := range c.splitComma(cl.body, cl.hi) {
				if c.word(it.lo, "recursive") {
					it.lo++
				}
				if it.lo < it.hi && c.toks[it.lo].kind == tString { // SQLite reads a name here
					return c.fail(it.lo, "write the name %s without single quotes", c.toks[it.lo].text)
				}
				c.ctes = append(c.ctes, &cte{name: c.id(it.lo), span: it.span, scope: span{lo, hi}, recursive: recursive, marked: c.marked(it.lo, it.hi)})
			}
		case "on":
			conflict, update = true, false
			a.conflicts = append(a.conflicts, span{cl.body, cl.hi}) // may be the ON of a join with a function named conflict
		case "set":
			if update = conflict; update {
				a.updates = append(a.updates, span{})
			}
		case "where":
			w := span{cl.body, cl.hi}
			if update {
				a.updates[len(a.updates)-1] = w
			} else if !conflict {
				a.where = w
			}
			if update || !conflict {
				a.conds = append(a.conds, w)
			} else { // it belongs to the conflict target, or to a query that joins ON conflict(...)
				a.conflicts = append(a.conflicts, w)
			}
		case "group":
			a.group = span{cl.body, cl.hi}
		case "having":
			a.having = span{cl.body, cl.hi}
			a.conds = append(a.conds, a.having)
		case "union", "intersect", "except":
			// INTERSECT binds tighter than EXCEPT, so every later arm counts.
			// ON CONFLICT of an INSERT comes after the last arm.
			a = &arm{parent: parent, stmt: lo, lo: cl.lo, hi: hi, condition: a.condition, except: a.except || cl.kw == "except", target: a.target, columns: a.columns, written: a.written, as: a.as}
			c.arms = append(c.arms, a)
			conflict, update = false, false
		}
		if (cl.kw == "" || setOps[cl.kw]) && c.word(cl.body, "values") {
			a.list = span{cl.body, cl.hi}
		}
		if err := c.nested(cl.body, cl.hi, a); err != nil {
			return err
		}
	}
	return nil
}

// nested analyzes the statements in parentheses inside [lo,hi).
func (c *compiler) nested(lo, hi int, a *arm) error {
	for i := lo; i < hi; i++ {
		if c.isStatement(i) {
			m := c.match[i]
			if err := c.analyze(i+1, m, a); err != nil {
				return err
			}
			i = m
		}
	}
	return nil
}

var joinWords = set("natural", "inner", "left", "right", "full", "outer", "cross")

// joinStarts returns the first token of every join in [lo,hi).
func (c *compiler) joinStarts(lo, hi int) []int {
	var out []int
	for i := range c.top(lo, hi) {
		if c.keyword(i) == "join" {
			for joinWords[c.keyword(i-1)] {
				i--
			}
			out = append(out, i)
		}
	}
	return out
}

func (c *compiler) relations(lo, hi int, a *arm) error {
	starts := append(c.joinStarts(lo, hi), hi)
	first := len(a.refs)
	// segment reads one relation, its ON, and relations after commas.
	segment := func(pos, rel, hi int) (on span, err error) {
		rel, err = c.relation(rel, hi, a, pos)
		if err != nil {
			return on, err
		}
		for i := range c.top(rel, hi) {
			switch {
			case c.keyword(i) == "on":
				on = span{i + 1, hi}
			case c.punct(i, ","):
				on.hi = min(on.hi, i)
				if _, err := c.relation(i+1, hi, a, i+1); err != nil {
					return on, err
				}
			}
		}
		return on, nil
	}
	if _, err := segment(lo, lo, starts[0]); err != nil {
		return err
	}
	open := false // an earlier join has no condition yet
	for k, s := range starts[:len(starts)-1] {
		conds := 0
		for i := range c.top(s, starts[k+1]) {
			switch c.keyword(i) {
			case "on", "using", "natural", "cross":
				conds++
			}
		}
		if open && conds > 1 && c.toks[s].mark == nil { // a LEFT JOIN b JOIN c ON ... ON ...; from rejects a marked one
			return c.fail(s, "write the ON of every JOIN directly after it, or use parentheses")
		}
		open = open || conds == 0
		left, right, j := false, false, s
		join := joint{pos: s, left: a.refs[first:len(a.refs):len(a.refs)]}
		for ; !c.word(j, "join"); j++ {
			left = left || c.word(j, "left") || c.word(j, "full")
			right = right || c.word(j, "right") || c.word(j, "full")
		}
		join.cross, join.natural = c.word(j-1, "cross"), c.word(s, "natural")
		if left || right {
			c.outer = append(c.outer, span{s, starts[k+1]})
		}
		if right {
			c.outer = append(c.outer, span{lo, s})
		}
		before := len(a.refs)
		on, err := segment(s, j+1, starts[k+1])
		if err != nil {
			return err
		}
		for _, r := range a.refs[before:] {
			if r.pos == s { // else it is behind a comma
				join.right = append(join.right, r)
			}
		}
		for i := range c.top(s, starts[k+1]) {
			if c.keyword(i) == "using" && c.punct(i+1, "(") {
				join.using = c.firstWords(i + 1)
				if end := c.match[i+1] + 1; c.word(end, "as") {
					a.joined = append(a.joined, joinAlias{c.id(end + 1), slices.Concat(join.left, join.right)})
				}
			}
		}
		a.joints = append(a.joints, join)
		if on.hi > 0 { // else USING, CROSS JOIN, NATURAL JOIN; an empty ON was misread, and grouped shows it
			a.conds = append(a.conds, on)
		}
		a.refs[before].on, a.refs[before].outer = on, right
		for i, r := range a.refs[first:] {
			if right && first+i < before || left && first+i >= before {
				r.nullable, r.inner = true, false
			}
		}
		a.refs[before].inner = !left && !right
	}
	return nil
}

// inOuter reports whether token i is in the ON of an outer join, or on a side
// that can be NULL.
func (c *compiler) inOuter(i int) bool {
	for _, s := range c.outer {
		if s.lo <= i && i < s.hi {
			return true
		}
	}
	return false
}

// relation parses one relation and its alias and returns where to read on.
// pos is where the join, or else the relation, starts.
func (c *compiler) relation(i, hi int, a *arm, pos int) (int, error) {
	for c.word(i, "lateral") || c.word(i, "only") {
		i++
	}
	r := &tableRef{pos: pos}
	switch {
	case i >= hi:
		return i, c.fail(i-1, "relation expected")
	case c.word(i-1, "only") && c.punct(i, "("): // ONLY (docs)
		c.read[i+1] = true
		name, end := c.dotted(i + 1)
		if end != c.match[i] {
			return i, c.fail(i, "one table expected in ONLY (...)")
		}
		r.schema = end > i+2
		r.table, r.alias, i = name, name, end+1
	case c.isStatement(i):
		c.derived[i] = true
		r.rel = span{i, c.match[i] + 1}
		i = r.rel.hi
	case c.punct(i, "("): // (a JOIN b ON ...)
		n := len(a.refs)
		if err := c.relations(i+1, c.match[i], a); err != nil {
			return i, err
		}
		for _, x := range a.refs[n:] {
			x.pos = pos
		}
		end := c.match[i] + 1
		if c.word(end, "as") {
			end++
		}
		// Without an alias, this is a keyword or "", which no column has before it.
		a.joined = append(a.joined, joinAlias{c.id(end), a.refs[n:len(a.refs):len(a.refs)]})
		return i, nil // the caller skips what is in parentheses
	case c.id(i) == "":
		return i, c.fail(i, "relation expected, found %q", c.toks[i].text)
	default:
		c.read[i] = true
		r.schema = c.punct(i+1, ".")
		r.table, i = c.dotted(i)
		r.alias = r.table
		if c.punct(i, "(") { // a function
			a.arguments = append(a.arguments, span{i, c.match[i]})
			r.rel = span{i, c.match[i] + 1}
			r.table, i = "", r.rel.hi
			if c.word(i, "with") && c.word(i+1, "ordinality") {
				i += 2
			}
		} else if i < hi && c.toks[i].text == "*" { // PostgreSQL: docs * AS d
			i++
		}
	}
	if c.word(i, "as") {
		i++
	} else if i >= hi || notAlias[c.keyword(i)] {
		a.refs = append(a.refs, r)
		return i, nil
	}
	if c.toks[i].kind == tString { // SQLite reads a name here
		return i, c.fail(i, "write the name %s without single quotes", c.toks[i].text)
	}
	if id := c.id(i); id != "" {
		r.alias = id
		if r.renamed = c.punct(i+1, "("); r.renamed {
			r.columns = c.firstWords(i + 1)
		}
	}
	a.refs = append(a.refs, r)
	return i, nil
}

// notAlias are the words that can follow a relation without an alias.
var notAlias = set("on", "using", "tablesample", "indexed", "not")

type boolItem struct {
	sep  int // index of the separator before the item, 0 for the first
	span     // tokens of the item
}

// splitBool splits a condition at its top level AND/OR.
// op is "", "and", "or" or "mixed".
func (c *compiler) splitBool(lo, hi int) (items []boolItem, op string) {
	cur := boolItem{span: span{lo, hi}}
	cases, between := 0, 0
	for i := range c.top(lo, hi) {
		switch kw := c.keyword(i); {
		case kw == "case":
			cases++
		case kw == "end" && !c.startsOperand(i): // else a column
			cases--
		case cases > 0:
		case kw == "between":
			between++ // SQLite allows a BETWEEN b BETWEEN 0 AND 1 AND 2
		case kw == "and" && between > 0:
			between--
		case kw == "and" || kw == "or":
			if op == "" {
				op = kw
			} else if op != kw {
				op = "mixed"
			}
			cur.hi = i
			items = append(items, cur)
			cur = boolItem{sep: i, span: span{i + 1, hi}}
		}
	}
	return append(items, cur), op
}

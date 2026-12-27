package query

import (
	"cmp"
	"strings"
	"time"
)

// Times that a database stores as text sort and compare correctly only if all
// of them have the same format. A constraint in the schema can make sure of that
// for a column. This file looks at what such a column is compared with.

// TimeFormat is one way to write times as text.
type TimeFormat struct {
	SQL string // format of strftime, which also names it
	Go  string // the same as a layout of package time
}

// TimeFormats are the known ones: a time in UTC, and a day.
var TimeFormats = []TimeFormat{
	{"%Y-%m-%d %H:%M:%f", "2006-01-02 15:04:05.000"},
	{"%Y-%m-%d", time.DateOnly},
}

// form is what is known about the text that an expression gives.
type form struct {
	format string // the format, "" if it is not known
	column string // the format of a column that the text can come from, which is a time for certain
	any    bool   // it fits everything: NULL
}

// TimeComparisons checks that columns with times in text are compared only with
// text of the same format. format returns that of a column, or "", and value that
// of a value of q.Params.
func (q *Query) TimeComparisons(has func(table, column string) bool, format func(table, column string) string, value func(param int) string) error {
	t := times{q.c, has, format, value}
	for i := range q.c.toks {
		if err := t.comparison(i); err != nil {
			return err
		}
	}
	return nil
}

type times struct {
	*compiler
	has    func(table, column string) bool
	format func(table, column string) string
	value  func(param int) string
}

// comparison checks the comparison whose operator starts at token i, and
// max(a, b) and the like, which compare too.
func (t *times) comparison(i int) error {
	switch kw := t.keyword(i); {
	case t.compares(i):
		return t.together(i, t.before(i), t.after(i+1))
	case kw == "is":
		at := i + 1
		if t.word(at, "not") {
			at++
		}
		if t.distinctFrom(at + 1) {
			at += 2
		}
		return t.together(i, t.before(i), t.after(at))
	case kw == "between":
		low := t.after(i + 1)
		return t.together(i, t.before(i), low, t.after(low.hi+1))
	case kw == "in" && t.isStatement(i+1):
		return t.together(i, t.before(i), span{i + 1, t.match[i+1] + 1})
	case kw == "in":
		return t.together(i, append(t.items(i+1), t.before(i))...)
	case kw == "case" && !t.word(i+1, "when"): // CASE a WHEN b THEN ...
		all, inner := []span{t.after(i + 1)}, 0 // CASEs inside this one that are open
		for j := range t.top(all[0].hi, len(t.toks)) {
			switch kw := t.keyword(j); {
			case kw == "case":
				inner++
			case kw == "end" && inner == 0:
				return t.together(i, all...)
			case kw == "end":
				inner--
			case kw == "when" && inner == 0:
				all = append(all, t.after(j+1))
			}
		}
	case picks[t.id(i)] && t.punct(i+1, "("):
		return t.together(i, t.items(i+1)...)
	}
	return nil
}

func (t *times) compares(i int) bool {
	op := strings.TrimRight(t.toks[i].text, "+-~") // a=-1
	return comparisons[op] || op == "=="
}

// items returns what is between the commas in the parentheses at token i.
func (t *times) items(i int) (out []span) {
	if t.match[i] == i+1 { // a IN ()
		return nil
	}
	for _, it := range t.splitComma(i+1, t.match[i]) {
		out = append(out, it.span)
	}
	return out
}

// together checks expressions that are compared with each other. If one of them is
// a column with times, all need its format. (a, b) < (c, d) compares a with c and
// b with d.
func (t *times) together(i int, all ...span) error {
	width := 1
	for _, s := range all {
		width = max(width, len(t.row(s)))
	}
	for k := range width {
		column, formats := "", map[string]struct{}{}
		for _, s := range all {
			parts := t.row(s)
			if len(parts) < width { // (a, b) = (SELECT ...)
				formats[""] = struct{}{}
				continue
			}
			f := t.of(parts[k])
			column = cmp.Or(column, f.column)
			if !f.any {
				formats[f.format] = struct{}{}
			}
		}
		if column != "" && len(formats) > 1 {
			return t.fail(i, "a column with times in the format '%s' is compared or combined with something else, which could give wrong results without an error; write strftime('%s', ...) around the other side", column, column)
		}
	}
	return nil
}

// row returns the parts of (a, b), or s itself.
func (t *times) row(s span) []span {
	if !t.enclosed(s) || t.isStatement(s.lo) {
		return []span{s}
	}
	return t.items(s.lo)
}

// enclosed reports whether s is one pair of parentheses.
func (t *times) enclosed(s span) bool {
	return t.match[s.lo] == s.hi-1
}

// edges are words that no operand of a comparison goes across.
var edges = set("and", "or", "not", "is", "in", "between", "like", "glob", "match", "regexp", "isnull", "notnull", "collate", "escape",
	"case", "when", "then", "else", "end", "as", "asc", "desc", "nulls", "distinct", "all",
	"select", "from", "where", "on", "using", "group", "having", "window", "order", "by", "limit", "offset", "returning", "set", "values", "do",
	"union", "intersect", "except", "join", "natural", "left", "right", "full", "inner", "outer", "cross")

func (t *times) edge(i int) bool {
	return t.punct(i, ",") || t.match[i] != -1 || t.compares(i) || edges[t.keyword(i)]
}

// after returns the operand that starts at token lo.
func (t *times) after(lo int) span {
	hi := lo
	for hi < len(t.toks) {
		if m := t.match[hi]; m > hi {
			hi = m + 1
			continue
		}
		if t.edge(hi) {
			break
		}
		hi++
	}
	return span{lo, hi}
}

// before returns the operand that ends before token hi.
func (t *times) before(hi int) span {
	if t.word(hi-1, "not") { // a NOT IN (b)
		hi--
	}
	if t.word(hi-2, "collate") {
		hi -= 2
	}
	lo := hi
	for lo > 0 {
		if m := t.match[lo-1]; m != -1 && m < lo-1 {
			lo = m
		} else if t.edge(lo - 1) {
			break
		} else {
			lo--
		}
	}
	return span{lo, hi}
}

// picks are the functions that return one of their arguments.
var picks = set("max", "min", "coalesce", "ifnull", "nullif", "first_value", "last_value")

// join returns what is known about one of two values, whichever it is.
func (t *times) join(f, g form, first bool) form {
	switch {
	case first || f.any:
		return g
	case g.any:
		return f
	case f.format != g.format:
		f.format = ""
	}
	f.column = cmp.Or(f.column, g.column)
	return f
}

// of finds out what s gives.
func (t *times) of(s span) form {
	if t.toks[s.lo].text == "+" { // +a is a, without its index
		return t.of(span{s.lo + 1, s.hi})
	}
	if t.enclosed(s) {
		if t.isStatement(s.lo) {
			return t.selected(span{s.lo + 1, s.hi - 1})
		}
		return t.of(span{s.lo + 1, s.hi - 1})
	}
	if s.hi-s.lo == 1 {
		switch tok := t.toks[s.lo]; {
		case tok.kind == tParam:
			return form{format: t.value(t.index[tok.id])}
		case t.keyword(s.lo) == "null":
			return form{any: true}
		case tok.kind == tString:
			return form{format: formatOf(tok.text)}
		}
	}
	if table, column := t.origin(s); column != "" {
		f := t.format(table, column)
		return form{format: f, column: f}
	}
	if !t.punct(s.lo+1, "(") {
		return form{}
	}
	args := t.splitComma(s.lo+2, t.match[s.lo+1])
	switch end := t.match[s.lo+1] + 1; {
	case t.id(s.lo) == "strftime" && end == s.hi && args[0].hi-args[0].lo == 1:
		for _, f := range TimeFormats {
			if t.punct(args[0].lo, "'"+f.SQL+"'") {
				return form{format: f.SQL}
			}
		}
	case picks[t.id(s.lo)] && t.afterCall(end) == s.hi:
		var all form
		for k, it := range args {
			all = t.join(all, t.of(it.span), k == 0)
		}
		return all
	}
	return form{}
}

// afterCall returns the first token after FILTER (...) and OVER (...) or OVER name,
// if they are at i.
func (t *times) afterCall(i int) int {
	if t.word(i, "filter") {
		i = t.match[i+1] + 1
	}
	if t.word(i, "over") {
		i++
		if t.punct(i, "(") {
			i = t.match[i]
		}
		i++
	}
	return i
}

// origin returns the column that s is. In an INSERT, a name without a table is a
// column of the table, but not in the SELECT that gives the rows.
func (t *times) origin(s span) (table, column string) {
	if a := t.armOf(s.lo); s.hi-s.lo == 1 && t.has(a.target, t.id(s.lo)) &&
		(len(a.conflicts) > 0 && s.lo >= a.conflicts[0].lo || t.clauseAt(a, s.lo).kw == "returning") {
		return a.target, t.id(s.lo)
	}
	if s.hi-s.lo == 5 && t.punct(s.lo+1, ".") { // main.t.a
		s.lo += 2
	}
	return t.column(s.lo, s.hi, t.has)
}

// selected finds out what a subquery with one column gives.
func (t *times) selected(s span) (all form) {
	first := true
	for _, cl := range t.clauses(s.lo, s.hi) {
		if cl.kw != "select" {
			continue
		}
		it := t.splitComma(cl.body, cl.hi)[0].span
		if t.word(it.lo, "distinct") || t.word(it.lo, "all") {
			it.lo++
		}
		for i := range t.top(it.lo, it.hi) {
			if t.keyword(i) == "as" {
				it.hi = i
			}
		}
		all = t.join(all, t.of(it), first)
		first = false
	}
	return all
}

// formatOf returns the format of a string in quotes.
func formatOf(text string) string {
	text = text[1 : len(text)-1]
	for _, f := range TimeFormats {
		if v, _ := time.Parse(f.Go, text); v.Format(f.Go) == text { // else it is another time, or none
			return f.SQL
		}
	}
	return ""
}

// Package query reads .sql files marked with "-- @opt Name" and
// "-- @sort Name" and turns each query into a template for package rt.
//
// It is not a SQL parser. It finds clauses, relations, conditions and list
// items, which is what it takes to cut fragments out. Whether the cuts are
// right is confirmed later by the database itself.
package query

import (
	"fmt"
	"regexp"
	"strings"
)

// LexOptions are the differences between databases in how text is read.
type LexOptions struct {
	DollarQuotes   bool // $$text$$, $tag$text$tag$
	EStrings       bool // E'a\'b'
	NestedComments bool // /* /* */ */
	Backticks      bool // `name`
	Brackets       bool // [name]
	QuestionParams bool // ? is a placeholder, not an operator
	FoldQuoted     bool // "Name" is the same as name
	BareColumns    bool // SELECT max(a), b FROM t is allowed; b is NULL without rows
}

func (o LexOptions) fold(name string) string {
	if o.FoldQuoted {
		return strings.ToLower(name)
	}
	return name
}

type tokKind uint8

const (
	tWord tokKind = iota // unquoted identifier or keyword
	tQuoted
	tString
	tNumber
	tParam
	tOp
	tPunct // ( ) [ ] , ; .
)

type marker struct {
	kind string // "opt" or "sort"
	name string
	line int
	used bool
}

type token struct {
	kind tokKind
	text string // source text
	id   string // identifier value, lower-cased when unquoted; parameter name
	gap  string // white space to print before the token
	line int
	mark *marker
}

func (t token) is(word string) bool { return t.kind == tWord && t.id == word }
func (t token) punct(p string) bool { return t.text == p } // no other kind can look like one

type rawQuery struct {
	name string
	kind string
	line int
	toks []token
}

// Error is a problem in a .sql file.
type Error struct {
	File  string
	Line  int
	Query string
	Msg   string
}

func (e *Error) Error() string {
	where := fmt.Sprintf("%s:%d", e.File, e.Line)
	if e.Query != "" {
		where += ": " + e.Query
	}
	return where + ": " + e.Msg
}

var (
	reHeader = regexp.MustCompile(`^name:\s*([A-Z][A-Za-z0-9]*)\s+:(many|one|exec)$`)
	reMarker = regexp.MustCompile(`^@(opt|sort)\s+([A-Z][A-Za-z0-9]*)$`)
)

// glue reports whether a word may follow t directly.
func glue(t token) bool { return t.text == "." || t.text == "(" || t.text == "[" }

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
func isDigit(c byte) bool     { return c >= '0' && c <= '9' }
func isIdentPart(c byte) bool { return isIdentStart(c) || isDigit(c) || c == '$' }

// lexFile splits a file into queries and tokens.
func lexFile(file, src string, o LexOptions) (qs []rawQuery, err error) {
	line, i := 1, 0
	fail := func(l int, f string, a ...any) error {
		name := ""
		if len(qs) > 0 {
			name = qs[len(qs)-1].name
		}
		return &Error{file, l, name, fmt.Sprintf(f, a...)}
	}
	gap := ""
	var pend *marker
	add := func(kind tokKind, end int, id string) error {
		if len(qs) == 0 {
			return fail(line, "SQL before the first \"-- name: Query :many\" line")
		}
		q := &qs[len(qs)-1]
		if gap == "" { // the first token has a gap
			switch prev := q.toks[len(q.toks)-1]; {
			case kind == tWord && !glue(prev):
				gap = " " // "(1)WHERE", "+WHERE": what is before may be cut out
			case kind == tParam && prev.kind == tWord:
				gap = " " // "LIMIT:n" would become the name LIMIT$1
			}
		}
		q.toks = append(q.toks, token{kind, src[i:end], id, gap, line, pend})
		line += strings.Count(src[i:end], "\n")
		gap, pend, i = "", nil, end
		return nil
	}
	// quoted returns the end of the quoted text at i, or 0.
	quoted := func(q byte, backslash bool) int {
		for j := i + 1; j < len(src); j++ {
			switch {
			case backslash && src[j] == '\\':
				j++
			case src[j] == q && j+1 < len(src) && src[j+1] == q:
				j++
			case src[j] == q:
				return j + 1
			}
		}
		return 0
	}
	for i < len(src) {
		c := src[i]
		var next byte
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch {
		case c == '\n':
			gap = "\n"
			line++
			i++
		case c == '\r' && next != '\n':
			return nil, fail(line, "carriage return without a line feed")
		case c == ' ' || c == '\t' || c == '\r' || c == '\f' || c == '\v':
			if gap == "" {
				gap = " "
			}
			i++
		case c == '-' && next == '-':
			end := strings.IndexByte(src[i:], '\n')
			if end == -1 {
				end = len(src)
			} else {
				end += i
			}
			text := strings.TrimSpace(src[i+2 : end])
			switch {
			case strings.HasPrefix(text, "name:"):
				m := reHeader.FindStringSubmatch(text)
				if m == nil {
					return nil, fail(line, "bad header %q; want \"name: QueryName :many|:one|:exec\"", text)
				}
				if pend != nil {
					return nil, fail(pend.line, "@%s %s marks nothing", pend.kind, pend.name)
				}
				qs = append(qs, rawQuery{name: m[1], kind: m[2], line: line})
			case strings.HasPrefix(text, "@"):
				m := reMarker.FindStringSubmatch(text)
				if m == nil {
					// A typo must not turn an optional condition into a permanent one.
					return nil, fail(line, "unknown marker %q; want \"-- @opt Name\" or \"-- @sort Name\"", text)
				}
				if start := strings.LastIndexByte(src[:i], '\n') + 1; strings.TrimSpace(src[start:i]) != "" {
					// "AND a = 1 -- @opt A" would mark the next condition, not this one.
					return nil, fail(line, "@%s %s must be on its own line, before the fragment", m[1], m[2])
				}
				if pend != nil {
					return nil, fail(line, "two markers on one fragment (%s and %s)", pend.name, m[2])
				}
				pend = &marker{kind: m[1], name: m[2], line: line}
			case strings.Contains(text, "@opt") || strings.Contains(text, "@sort"):
				return nil, fail(line, "a marker must be the whole comment: \"-- @opt Name\"")
			case strings.Contains(text, "\r"):
				return nil, fail(line, "carriage return without a line feed") // ends the comment in PostgreSQL
			}
			i = end
		case c == '/' && next == '*':
			depth, j := 1, i+2
			for depth > 0 {
				if j+1 >= len(src) {
					return nil, fail(line, "unterminated comment")
				}
				switch {
				case src[j] == '*' && src[j+1] == '/':
					depth--
					j += 2
				case o.NestedComments && src[j] == '/' && src[j+1] == '*':
					depth++
					j += 2
				default:
					j++
				}
			}
			if t := src[i:j]; strings.Contains(t, "@opt") || strings.Contains(t, "@sort") {
				return nil, fail(line, "markers must be written as \"-- @opt Name\", not in /* */")
			}
			line += strings.Count(src[i:j], "\n")
			if gap == "" {
				gap = " "
			}
			i = j
		case c == '\'':
			back := false
			if o.EStrings && len(qs) > 0 {
				ts, near := qs[len(qs)-1].toks, gap
				// E'a' and 'b' on the next line are one string.
				for near == "\n" && len(ts) > 0 && ts[len(ts)-1].kind == tString {
					near, ts = ts[len(ts)-1].gap, ts[:len(ts)-1]
				}
				back = near == "" && ts[len(ts)-1].is("e")
			}
			end := quoted('\'', back)
			if end == 0 {
				return nil, fail(line, "unterminated string")
			}
			if err := add(tString, end, ""); err != nil {
				return nil, err
			}
		case c == '"' || c == '`' && o.Backticks:
			end := quoted(c, false)
			if end == 0 {
				return nil, fail(line, "unterminated identifier")
			}
			id := strings.ReplaceAll(src[i+1:end-1], string([]byte{c, c}), string(c))
			if err := add(tQuoted, end, o.fold(id)); err != nil {
				return nil, err
			}
		case c == '[' && o.Brackets:
			end := strings.IndexByte(src[i:], ']')
			if end == -1 {
				return nil, fail(line, "unterminated identifier")
			}
			if err := add(tQuoted, i+end+1, o.fold(src[i+1:i+end])); err != nil {
				return nil, err
			}
		case c == '$':
			j := i + 1
			for j < len(src) && isIdentPart(src[j]) && src[j] != '$' {
				j++
			}
			if !o.DollarQuotes || j >= len(src) || src[j] != '$' || isDigit(next) {
				return nil, fail(line, "write values as :name, not %q", src[i:j])
			}
			tag := src[i : j+1]
			end := strings.Index(src[j+1:], tag)
			if end == -1 {
				return nil, fail(line, "unterminated %s string", tag)
			}
			if err := add(tString, j+1+end+len(tag), ""); err != nil {
				return nil, err
			}
		case o.DollarQuotes && (c == 'u' || c == 'U') && strings.HasPrefix(src[i+1:], "&\""):
			return nil, fail(line, "names written as U&\"...\" are not supported") // may spell a listed table
		case strings.HasPrefix(src[i:], "\uFEFF"):
			return nil, fail(line, "unexpected byte order mark") // a blank to SQLite, part of a name to others
		case isIdentStart(c):
			j := i
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			if err := add(tWord, j, strings.ToLower(src[i:j])); err != nil {
				return nil, err
			}
		case isDigit(c) || c == '.' && isDigit(next):
			j := i
			for j < len(src) && (isIdentPart(src[j]) || src[j] == '.' ||
				(src[j] == '+' || src[j] == '-') && (src[j-1] == 'e' || src[j-1] == 'E') && !strings.HasPrefix(src[j:], "--")) {
				j++
			}
			if err := add(tNumber, j, ""); err != nil {
				return nil, err
			}
		case c == ':' && isIdentStart(next):
			j := i + 1
			for j < len(src) && isIdentPart(src[j]) && src[j] != '$' {
				j++
			}
			if err := add(tParam, j, src[i+1:j]); err != nil {
				return nil, err
			}
		case c == ':' && (next == ':' || next == '='):
			if err := add(tOp, i+2, ""); err != nil {
				return nil, err
			}
		case strings.IndexByte("()[],;.:", c) >= 0:
			if err := add(tPunct, i+1, ""); err != nil {
				return nil, err
			}
		case o.QuestionParams && (c == '?' || c == '@' || c == '#'):
			return nil, fail(line, "write values as :name, not %q", string(c))
		case strings.IndexByte("+-*/<>=~!@#%^&|?", c) >= 0:
			j := i + 1
			for j < len(src) && strings.IndexByte("+-*/<>=~!@#%^&|?", src[j]) >= 0 &&
				!strings.HasPrefix(src[j:], "--") && !strings.HasPrefix(src[j:], "/*") &&
				!(o.QuestionParams && src[j] == '?') {
				j++
			}
			if err := add(tOp, j, ""); err != nil {
				return nil, err
			}
		default:
			return nil, fail(line, "unexpected character %q", string(c))
		}
	}
	if pend != nil {
		return nil, fail(pend.line, "@%s %s marks nothing", pend.kind, pend.name)
	}
	return qs, nil
}

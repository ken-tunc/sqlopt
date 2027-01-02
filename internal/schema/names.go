package schema

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var initialisms = map[string]bool{
	"api": true, "html": true, "http": true, "id": true, "ip": true, "json": true, "sql": true, "url": true, "uuid": true,
}

// GoName turns a database name into an exported Go name.
func GoName(s string) string {
	var b strings.Builder
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if initialisms[strings.ToLower(w)] {
			b.WriteString(strings.ToUpper(w))
			continue
		}
		r, n := utf8.DecodeRuneInString(w)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(w[n:])
	}
	if r, _ := utf8.DecodeRuneInString(b.String()); !unicode.IsUpper(r) {
		return "X" + b.String() // starts with a digit, or a letter without case
	}
	return b.String()
}

// Singular guesses the singular of an English table name.
func Singular(s string) string {
	cut := func(suffix string) bool { return strings.HasSuffix(s, suffix) }
	switch {
	case cut("ies"):
		return s[:len(s)-3] + "y"
	case cut("sses"), cut("xes"), cut("ches"), cut("shes"):
		return s[:len(s)-2]
	case cut("s") && !cut("_fts") && !cut("ss") && !cut("us") && !cut("is"):
		return s[:len(s)-1]
	}
	return s
}

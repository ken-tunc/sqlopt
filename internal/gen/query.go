package gen

import (
	"errors"
	"fmt"
	"go/token"
	"slices"
	"strings"
	"unicode"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/rt"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// writer writes one query.
type writer struct {
	*page
	g    *generator
	r    *check.Result
	file string
}

func (w *writer) def() string { return "query" + w.r.Name }

func (w *writer) declare(name string) error {
	if err := w.g.declare(name, "the query "+w.r.Name); err != nil {
		return fail(w.file, w.r, w.r.Line, err)
	}
	return nil
}

// handleType is the Go type on which the fragments below frag are methods.
func (w *writer) handleType(frag int) string {
	if frag == 0 {
		return w.r.Name + "Query"
	}
	return w.r.Name + w.r.Frags[frag].Name
}

func (w *writer) orderType() string { return w.r.Name + "Order" }
func (w *writer) keyType() string   { return w.r.Name + "SortKey" }

func (w *writer) children(frag int) (out []int) {
	for i, f := range w.r.Frags[1:] {
		if f.Parent == frag {
			out = append(out, i+1)
		}
	}
	return out
}

func (w *writer) query() error {
	switch w.r.Name {
	case "Tx", "Close", "Check", "Queries", "ForTenant", "TenantQueries":
		return fail(w.file, w.r, w.r.Line, errors.New("this name is reserved; choose another one"))
	}
	w.use("context")
	w.use(w.g.Import + "/internal/rt")
	w.f("var %s = &%s\n\n", w.def(), goQuery(w.r.Template(w.g.Placeholder)))
	row, err := w.row()
	if err != nil {
		return err
	}
	sorted := slices.ContainsFunc(w.r.Frags, func(f query.Fragment) bool { return f.Sort })
	if sorted {
		if err := w.sortTypes(); err != nil {
			return err
		}
	}
	for f := range w.r.Frags {
		if f == 0 || len(w.children(f)) > 0 {
			if err := w.handle(f); err != nil {
				return err
			}
		}
	}
	t := w.handleType(0)
	if sorted {
		w.f(`// OrderBy adds sort keys. The first one is the most significant.
func (q *%s) OrderBy(orders ...%s) {
	for _, o := range orders {
		q.s.OrderBy(o.o)
	}
}

`, t, w.orderType())
	}
	if len(w.r.Filters()) > 0 {
		w.f(`// Everything lets the query run without any of its filters. Those that are
// chosen still apply, and so does what is always there.
func (q *%s) Everything() { q.s.Everything() }

`, t)
	}
	switch w.r.Kind {
	case "exec":
		w.f("// Exec runs the statement and returns the number of affected rows.\nfunc (q *%s) Exec(ctx context.Context) (int64, error) { return rt.Exec(ctx, q.s) }\n\n", t)
	case "one":
		w.f("// One runs the query. It fails unless there is exactly one row.\nfunc (q *%s) One(ctx context.Context) (%s, error) {\nreturn rt.One(ctx, q.s, %s)\n}\n\n", t, row, w.scan(row))
	default:
		w.f("// All runs the query and returns every row.\nfunc (q *%s) All(ctx context.Context) ([]%s, error) {\nreturn rt.All(ctx, q.s, %s)\n}\n\n", t, row, w.scan(row))
	}
	return nil
}

// row returns the type of a result row.
func (w *writer) row() (string, error) {
	if w.r.Kind == "exec" {
		return "", nil
	}
	if t := w.g.sameAsTable(w.r.Columns); t != "" {
		return t, nil
	}
	for _, c := range w.r.Columns {
		if c.Name == "?column?" {
			return "", fail(w.file, w.r, w.r.Line, errors.New("a result column has no name; give it one with AS"))
		}
	}
	name := w.r.Name + "Row"
	if err := w.declare(name); err != nil {
		return "", err
	}
	w.f("// %s is a result row of %s.\ntype %s struct {\n", name, w.r.Name, name)
	if err := w.g.fields(w.page, w.r.Columns); err != nil {
		return "", fail(w.file, w.r, w.r.Line, err)
	}
	w.f("}\n\n")
	return name, nil
}

func (w *writer) scan(row string) string {
	var dest []string
	for _, c := range w.r.Columns {
		d := "&r." + schema.GoName(c.Name)
		_, isDoc := w.g.Docs[origin(c)]
		switch {
		case isDoc && c.NotNull:
			d = "rt.ScanJSON(" + d + ")"
		case isDoc:
			d = "rt.ScanNullJSON(" + d + ")"
		case c.Type.Multi:
			d = fmt.Sprintf("rt.ScanMultirange(%s, %q)", d, c.Type.Range)
		case c.Type.Array && c.Type.Range != "":
			d = fmt.Sprintf("rt.ScanRangeArray(%s, %q)", d, c.Type.Range)
		case c.Type.Array:
			d = "rt.ScanArray(" + d + ")"
		case c.Type.Range != "" && c.NotNull:
			d = fmt.Sprintf("rt.ScanRange(%s, %q)", d, c.Type.Range)
		case c.Type.Range != "":
			d = fmt.Sprintf("rt.ScanNullRange(%s, %q)", d, c.Type.Range)
		case c.Type.Time != "" && c.NotNull:
			d = fmt.Sprintf("rt.ScanTime(%s, %q)", d, layout(c.Type))
		case c.Type.Time != "":
			d = fmt.Sprintf("rt.ScanNullTime(%s, %q)", d, layout(c.Type))
		}
		dest = append(dest, d)
	}
	return fmt.Sprintf("func(r *%s) []any { return []any{%s} }", row, strings.Join(dest, ", "))
}

func (w *writer) sortTypes() error {
	order, key := w.orderType(), w.keyType()
	for _, n := range []string{order, key} {
		if err := w.declare(n); err != nil {
			return err
		}
	}
	w.f("// %s is a sort key with its direction.\ntype %s struct{ o rt.Order }\n\n", order, order)
	w.f("// %s is a key that %s can be sorted by.\ntype %s struct {\ns *rt.State\nfrag int\n}\n\n", key, w.r.Name, key)
	w.f("// Asc sorts in ascending order.\nfunc (k %s) Asc() %s { return %s{rt.NewOrder(k.s, k.frag, false)} }\n\n", key, order, order)
	w.f("// Desc sorts in descending order.\nfunc (k %s) Desc() %s { return %s{rt.NewOrder(k.s, k.frag, true)} }\n\n", key, order, order)
	return nil
}

// handle writes the type for a fragment (or the query), its constructor and a
// method for each fragment that depends on it.
func (w *writer) handle(frag int) error {
	t, fr := w.handleType(frag), w.r.Frags[frag]
	if err := w.declare(t); err != nil {
		return err
	}
	var fields, values []string
	for _, k := range w.children(frag) {
		switch f := w.r.Frags[k]; {
		case f.Fixed:
			fields = append(fields, f.Name+" "+w.orderType())
			values = append(values, fmt.Sprintf("h.Sort.%s = %s{rt.NewOrder(s, %d, false)}\n", f.Name, w.orderType(), k))
		case f.Sort:
			fields = append(fields, f.Name+" "+w.keyType())
			values = append(values, fmt.Sprintf("h.Sort.%s = %s{s, %d}\n", f.Name, w.keyType(), k))
		}
	}
	sig, set := w.args(frag)
	if frag == 0 {
		w.f("// %s is a %s query that has not run yet.\n", t, w.r.Name)
	} else {
		w.f("// %s has the fragments that need %s.\n", t, fr.Name)
	}
	w.f("type %s struct {\ns *rt.State\n", t)
	if len(fields) > 0 {
		w.f("// Sort has the keys that OrderBy accepts.\nSort struct {\n%s\n}\n", strings.Join(fields, "\n"))
	}
	w.f("}\n\n")
	body := set + fmt.Sprintf("h := &%s{s: s}\n%sreturn h\n", t, strings.Join(values, ""))
	if frag == 0 {
		on := "Queries"
		if p := w.r.Tenant(); p >= 0 {
			on, body = "TenantQueries", fmt.Sprintf("rt.SetTenant(s, %d, q.tenant)\n", p)+body
		}
		w.f("// %s starts the query at %s.\nfunc (q *%s) %s(%s) *%s {\ns := rt.New(q.db, %s)\n%s}\n\n",
			w.r.Name, position(w.file, w.r.Line), on, w.r.Name, sig, t, w.def(), body)
	} else {
		w.f("// %s selects the fragment at %s.\nfunc (q *%s) %s(%s) *%s {\ns := q.s\ns.Select(%d)\n%s}\n\n",
			fr.Name, position(w.file, fr.Line), w.handleType(fr.Parent), fr.Name, sig, t, frag, body)
	}
	for _, k := range w.children(frag) {
		f := w.r.Frags[k]
		if f.Sort || len(w.children(k)) > 0 {
			continue
		}
		sig, set := w.args(k)
		w.f("// %s selects the fragment at %s.\nfunc (q *%s) %s(%s) {\ns := q.s\ns.Select(%d)\n%s}\n\n",
			f.Name, position(w.file, f.Line), t, f.Name, sig, k, set)
	}
	return nil
}

// args returns the parameters of a method and the code that stores them.
func (w *writer) args(frag int) (sig, set string) {
	used := map[string]bool{w.def(): true}
	for _, p := range w.r.Frags[frag].Params {
		if p == w.r.Tenant() {
			continue
		}
		name, v := argName(w.r.Params[p]), w.r.Values[p]
		for used[name] {
			name += "_"
		}
		used[name] = true
		if sig != "" {
			sig += ", "
		}
		if v.Doc != (schema.GoType{}) {
			t, call := w.g.doc(w.page, v.Doc), "SetJSON"
			if v.Null {
				t, call = "*"+t, "SetNullJSON"
			}
			sig += name + " " + t
			set += fmt.Sprintf("rt.%s(s, %d, %s)\n", call, p, name)
			continue
		}
		t, value := w.g.typeOf(w.page, v.Type, v.ID), name
		if v.Type.Range != "" {
			call := "Range"
			switch {
			case v.Type.Multi:
				call = "Multirange"
			case v.Type.Array:
				call = "RangeArray"
			case v.Null:
				t = "*" + t
			}
			if v.Null {
				call = "Null" + call
			}
			sig += name + " " + t
			set += fmt.Sprintf("rt.Set%s(s, %d, %s, %q)\n", call, p, name, v.Type.Range)
			continue
		}
		if v.Type.Time != "" {
			call := "SetTime"
			if v.Null {
				t, call = "*"+t, "SetNullTime"
			}
			sig += name + " " + t
			set += fmt.Sprintf("rt.%s(s, %d, %s, %q)\n", call, p, name, layout(v.Type))
			continue
		}
		switch {
		case v.Type.Array && v.Null:
			value = "rt.NullArray(" + name + ")"
		case v.Type.Array:
			value = "rt.Array(" + name + ")"
		case v.Type.Go == "[]byte" && !v.Null:
			value = "rt.Bytes(" + name + ")"
		case v.Null && !nullable(v.Type):
			t = "*" + t
		}
		sig += name + " " + t
		set += fmt.Sprintf("s.Set(%d, %s)\n", p, value)
	}
	return sig, set
}

// layout returns the format of times stored as text, for package time.
func layout(t schema.Type) string {
	i := slices.IndexFunc(query.TimeFormats, func(f query.TimeFormat) bool { return f.SQL == t.Time })
	return query.TimeFormats[i].Go
}

// argName turns org_id into orgID.
func argName(s string) string {
	r := []rune(schema.GoName(s))
	for i := range r {
		// Lower the first word: the last capital before a small letter starts
		// the next one.
		if i > 0 && (!unicode.IsUpper(r[i]) || i+1 < len(r) && unicode.IsLower(r[i+1])) {
			break
		}
		r[i] = unicode.ToLower(r[i])
	}
	name := string(r)
	switch {
	case token.IsKeyword(name), name == "q", name == "s", name == "h", name == "rt", name == "true", name == "false":
		return name + "_"
	}
	return name
}

// goQuery writes a template as Go code.
func goQuery(q *rt.Query) string {
	var b strings.Builder
	fmt.Fprintf(&b, "rt.Query{\nName: %q,\nPlaceholder: %q,\nParams: %#v,\nFrags: []rt.Frag{\n{},\n", q.Name, q.Placeholder, q.Params)
	for _, f := range q.Frags[1:] {
		fmt.Fprintf(&b, "{Name: %q", f.Name)
		if f.Parent != 0 {
			fmt.Fprintf(&b, ", Parent: %d", f.Parent)
		}
		if f.Sort {
			b.WriteString(", Sort: true")
		}
		b.WriteString("},\n")
	}
	b.WriteString("},\n")
	if len(q.Filters) > 0 {
		b.WriteString("Filters: [][]int{")
		for _, list := range q.Filters {
			b.WriteString("{" + strings.Trim(strings.ReplaceAll(fmt.Sprint(list), " ", ", "), "[]") + "},")
		}
		b.WriteString("},\n")
	}
	b.WriteString("Body: ")
	goNodes(&b, q.Body)
	b.WriteString(",\n}")
	return b.String()
}

var kinds = map[rt.Kind]string{rt.Text: "Text", rt.Param: "Param", rt.Opt: "Opt", rt.List: "List", rt.Item: "Item", rt.Sort: "Sort"}

func goNodes(b *strings.Builder, ns []rt.Node) {
	b.WriteString("[]rt.Node{\n")
	for _, n := range ns {
		b.WriteString("{Kind: rt." + kinds[n.Kind])
		if n.Kind == rt.Param {
			fmt.Fprintf(b, ", Param: %d", n.Param)
		}
		for _, f := range []struct{ name, value string }{{"Text", n.Text}, {"Prefix", n.Prefix}, {"Sep", n.Sep}, {"Empty", n.Empty}} {
			if f.value != "" {
				fmt.Fprintf(b, ", %s: %q", f.name, f.value)
			}
		}
		if n.Frag != 0 {
			fmt.Fprintf(b, ", Frag: %d", n.Frag)
		}
		if n.Fixed {
			b.WriteString(", Fixed: true")
		}
		if n.Needed {
			b.WriteString(", Needed: true")
		}
		if len(n.Nodes) > 0 {
			b.WriteString(", Nodes: ")
			goNodes(b, n.Nodes)
		}
		b.WriteString("},\n")
	}
	b.WriteString("}")
}

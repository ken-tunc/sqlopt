package gen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// proofs/Injection.lean proves that values stay out of the SQL text if generated
// code only makes the calls listed there. passes checks that for one file: it
// reports every other use of a value, and every SQL that is not a literal.
//
// The rest of the file, such as Open and Tx, is the same for every query and gets
// no value of one.
func passes(src []byte) (methods int, errs []string) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "gen.go", src, 0)
	if err != nil {
		return 0, []string{err.Error()}
	}
	report := func(n ast.Node, format string, a ...any) {
		errs = append(errs, fmt.Sprintf("%s: %s", fset.Position(n.Pos()), fmt.Sprintf(format, a...)))
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if v, ok := s.(*ast.ValueSpec); ok && len(v.Names) == 1 && strings.HasPrefix(v.Names[0].Name, "query") {
					constant(v, report)
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil {
				continue
			}
			recv := types.ExprString(d.Recv.List[0].Type)
			if recv == "*DB" {
				continue
			}
			methods++
			values := map[string]bool{}
			for _, p := range d.Type.Params.List {
				for _, n := range p.Names {
					if t := types.ExprString(p.Type); t != "context.Context" && !strings.HasPrefix(t, "...") {
						values[n.Name] = true
					}
				}
			}
			for _, s := range d.Body.List {
				statement(s, values, report)
			}
		}
	}
	return methods, errs
}

// constant checks that a query is written out: rt.Query, rt.Node and rt.Frag
// with literals in them, and nothing that is computed.
func constant(v *ast.ValueSpec, report func(ast.Node, string, ...any)) {
	for _, value := range v.Values {
		ast.Inspect(value, func(n ast.Node) bool {
			if c, ok := n.(*ast.CompositeLit); ok {
				for _, e := range c.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						e = kv.Value
					}
					switch e.(type) {
					case *ast.BasicLit, *ast.CompositeLit: // the parts of the latter come next
						continue
					}
					text := types.ExprString(e)
					kind := strings.HasPrefix(text, "rt.") && slices.Contains(slices.Collect(maps.Values(kinds)), text[3:])
					if text != "true" && text != "[]string(nil)" && !kind {
						report(e, "%s is not written out", text)
					}
				}
			}
			return true
		})
	}
}

// setters take the value as their third argument.
var setters = map[string]bool{"rt.SetJSON": true, "rt.SetNullJSON": true, "rt.SetRange": true, "rt.SetNullRange": true,
	"rt.SetMultirange": true, "rt.SetNullMultirange": true, "rt.SetRangeArray": true, "rt.SetNullRangeArray": true,
	"rt.SetTime": true, "rt.SetNullTime": true}

// statement accepts a value only as the argument that the runtime sends to the driver.
func statement(s ast.Stmt, values map[string]bool, report func(ast.Node, string, ...any)) {
	number := func(e ast.Expr) bool { l, ok := e.(*ast.BasicLit); return ok && l.Kind == token.INT }
	if x, ok := s.(*ast.ExprStmt); ok {
		if c, ok := x.X.(*ast.CallExpr); ok {
			value := -1
			switch name := types.ExprString(c.Fun); {
			case name == "s.Set" && number(c.Args[0]):
				value = 1
			case setters[name] && types.ExprString(c.Args[0]) == "s" && number(c.Args[1]):
				value = 2
			case name == "rt.SetTenant" && types.ExprString(c.Args[0]) == "s" && number(c.Args[1]) && types.ExprString(c.Args[2]) == "q.tenant":
			case name == "s.Select" && number(c.Args[0]), name == "q.s.Everything":
			default:
				report(s, "unexpected call of %s", name)
			}
			for i, a := range c.Args {
				if i != value {
					unused(a, values, report)
					continue
				}
				if w, ok := a.(*ast.CallExpr); ok {
					switch types.ExprString(w.Fun) {
					case "rt.Array", "rt.NullArray", "rt.Bytes":
						a = w.Args[0]
					}
				}
				if id, ok := a.(*ast.Ident); !ok || !values[id.Name] {
					report(a, "%s is no value of the method", types.ExprString(a))
				}
			}
			return
		}
	}
	unused(s, values, report)
}

// unused reports values, and any SQL that does not come from the queries.
func unused(n ast.Node, values map[string]bool, report func(ast.Node, string, ...any)) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if values[n.Name] {
				report(n, "the value %s is used in another way", n.Name)
			}
		case *ast.CallExpr:
			if types.ExprString(n.Fun) == "rt.New" && !strings.HasPrefix(types.ExprString(n.Args[1]), "query") {
				report(n, "rt.New needs a query of the file")
			}
		case *ast.CompositeLit:
			if t := types.ExprString(n.Type); t == "rt.Query" || t == "rt.Node" {
				report(n, "a method makes a query")
			}
		}
		return true
	})
}

// TestValuesArePassedOn reads all generated code of the repository.
func TestValuesArePassedOn(t *testing.T) {
	files, err := filepath.Glob("testdata/golden/*_sql.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"../../examples/*/db", "../../*/internal/*"} {
		more, err := filepath.Glob(dir + "/gen/*_sql.go")
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, more...)
	}
	methods := 0
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		n, errs := passes(src)
		methods += n
		for _, e := range errs {
			t.Errorf("%s: %s", name, e)
		}
	}
	if len(files) < 8 || methods < 150 {
		t.Errorf("only %d methods in %d files", methods, len(files))
	}
}

// TestValuesPassedWrongly checks that the test above would notice a mistake.
func TestValuesPassedWrongly(t *testing.T) {
	const head = "package gen\nvar queryQ = &rt.Query{Body: []rt.Node{{Kind: rt.Text, Text: \"SELECT 1\"}}}\n"
	for _, c := range []struct{ body, want string }{
		{"s := rt.New(q.db, queryQ); s.Set(0, v); rt.SetTime(s, 1, v, \"x\"); s.Set(2, rt.Array(v)); s.Select(1)", ""},
		{"s := rt.New(q.db, queryQ); rt.SetTenant(s, 0, q.tenant)", ""},
		{"s := rt.New(q.db, queryQ); rt.SetTenant(s, 0, v)", "unexpected call"},
		{"s := rt.New(q.db, queryQ); s.Set(0, v+\"'\")", "is no value"},
		{"s := rt.New(q.db, queryQ); s.Set(0, w)", "is no value"},
		{"s := rt.New(q.db, queryQ); s.Text(v)", "unexpected call"},
		{"s := rt.New(q.db, queryQ); s.Set(v, v)", "unexpected call"},
		{"s := rt.New(q.db, queryQ); s.Select(v)", "unexpected call"},
		{"s := rt.New(q.db, queryQ); s.Set(0, strings.ToUpper(v))", "is no value"},
		{"queryQ.Name = v", "in another way"},
		{"s := rt.New(q.db, queryQ); if v == \"\" { s.Select(1) }", "in another way"},
		{"s := rt.New(q.db, &rt.Query{Name: \"x\"})", "needs a query"},
		{"x := []rt.Node{}; _ = rt.Node{}", "makes a query"},
	} {
		_, errs := passes([]byte(head + "func (q *Queries) M(v string) { " + c.body + " }"))
		if got := strings.Join(errs, "\n"); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.body, got, c.want)
		}
	}
	for _, text := range []string{`"a" + b`, `f()`, `texts[0]`, `text`, `[]string(nil)[0]`} {
		if _, errs := passes([]byte("package gen\nvar queryQ = &rt.Query{Body: []rt.Node{{Text: " + text + "}}}")); len(errs) == 0 {
			t.Errorf("Text: %s is accepted", text)
		}
	}
}

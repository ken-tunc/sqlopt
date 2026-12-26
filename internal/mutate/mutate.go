package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// mutant is one change; mutant i of a package is switched on by the number
// i+1. id has no line number, so that the list of equivalent mutants survives
// unrelated edits.
type mutant struct {
	id  string
	pos token.Position
}

// change is what can replace a node. For an expression, with is another
// expression of the same type; a statement can only be left out.
type change struct {
	what, with string
}

type rewriter struct {
	fset *token.FileSet
	info *types.Info
	pkg  *types.Package
	name string
	src  []byte
	fn   string
	seen map[string]int
	out  *[]mutant
	todo map[ast.Node][]change
	skip map[ast.Node]bool // must stay constant
}

// mutatePackage returns the mutants and the files to compile instead of the
// original ones.
func mutatePackage(dir string) ([]mutant, map[string][]byte, error) {
	p, err := build.ImportDir(dir, 0)
	if err != nil {
		return nil, nil, err
	}
	fset := token.NewFileSet()
	var files []*ast.File
	var srcs [][]byte
	for _, name := range p.GoFiles {
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, err
		}
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
		files, srcs = append(files, f), append(srcs, src)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check(p.Name, fset, files, info)
	if err != nil {
		return nil, nil, err
	}
	var ms []mutant
	out := map[string][]byte{"mutant_switch.go": fmt.Appendf(nil,
		"package %s\n\nimport (\n\t\"os\"\n\t\"strconv\"\n)\n\nvar mutantOn, _ = strconv.Atoi(os.Getenv(%q))\n", p.Name, variable)}
	for i, f := range files {
		r := &rewriter{fset: fset, info: info, pkg: pkg, name: filepath.Base(dir) + "/" + p.GoFiles[i], src: srcs[i],
			seen: map[string]int{}, out: &ms, todo: map[ast.Node][]change{}, skip: map[ast.Node]bool{}}
		ast.Inspect(f, r.find)
		out[p.GoFiles[i]] = []byte(r.print(f, f.FileStart, f.FileEnd))
	}
	return ms, out, nil
}

var swaps = map[token.Token][]token.Token{
	token.EQL: {token.NEQ}, token.NEQ: {token.EQL},
	token.LSS: {token.LEQ, token.GEQ}, token.LEQ: {token.LSS, token.GTR},
	token.GTR: {token.GEQ, token.LEQ}, token.GEQ: {token.GTR, token.LSS},
	token.ADD: {token.SUB}, token.SUB: {token.ADD},
}

func (r *rewriter) offset(p token.Pos) int { return r.fset.Position(p).Offset }

func (r *rewriter) text(n ast.Node) string {
	return string(r.src[r.offset(n.Pos()):r.offset(n.End())])
}

// show is the text of a node on one line.
func (r *rewriter) show(n ast.Node) string {
	var b bytes.Buffer
	printer.Fprint(&b, r.fset, n)
	s := strings.Join(strings.Fields(b.String()), " ")
	if len(s) > 100 {
		s = s[:100] + "..."
	}
	return s
}

func (r *rewriter) add(n ast.Node, what, with string) {
	r.todo[n] = append(r.todo[n], change{what, with})
}

func (r *rewriter) basic(e ast.Expr) types.BasicInfo {
	if b, ok := r.info.Types[e].Type.Underlying().(*types.Basic); ok {
		return b.Info()
	}
	return 0
}

// find decides what to change. It runs before print.
func (r *rewriter) find(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.GenDecl:
		return n.Tok == token.VAR
	case *ast.ArrayType, *ast.FuncType:
		return false
	case *ast.BlockStmt:
		r.statements(n.List)
	case *ast.CaseClause:
		r.statements(n.Body)
	case *ast.TypeSwitchStmt:
		for _, c := range n.Body.List {
			for _, e := range c.(*ast.CaseClause).List {
				r.skip[e] = true
			}
		}
	case *ast.SwitchStmt:
		for _, c := range n.Body.List {
			list := c.(*ast.CaseClause).List
			for i, e := range list {
				switch {
				case n.Tag == nil:
					r.add(e, "case never "+r.show(e), "false")
				case len(list) > 1:
					r.add(e, "case without "+r.show(e), r.text(list[(i+1)%len(list)]))
				}
			}
		}
	case *ast.IfStmt:
		if _, ok := n.Cond.(*ast.BinaryExpr); !ok {
			r.add(n.Cond, "if not "+r.show(n.Cond), "!("+r.text(n.Cond)+")")
		}
	case *ast.BinaryExpr:
		for _, e := range []ast.Expr{n.X, n.Y} {
			if lit, ok := e.(*ast.BasicLit); ok {
				r.skip[lit] = true // changing the operator does the same
			}
		}
		if n.Op == token.LAND || n.Op == token.LOR {
			r.add(n, r.show(n)+" => left only", r.text(n.X))
			r.add(n, r.show(n)+" => right only", r.text(n.Y))
		}
		if n.Op == token.ADD && r.basic(n)&types.IsNumeric == 0 {
			break // strings
		}
		for _, op := range swaps[n.Op] {
			r.add(n, r.show(n)+" => "+op.String(), r.text(n.X)+" "+op.String()+" "+r.text(n.Y))
		}
	case *ast.ReturnStmt:
		// What is returned next to an error is not used.
		if last := len(n.Results) - 1; last > 0 && types.Identical(r.info.Types[n.Results[last]].Type, types.Universe.Lookup("error").Type()) {
			for _, e := range n.Results[:last] {
				r.skip[e] = true
			}
		}
	case *ast.BasicLit:
		if n.Kind == token.INT && !r.skip[n] {
			r.add(n, "literal "+n.Value+" + 1", n.Value+" + 1")
		}
	case *ast.Ident:
		if v := r.info.Types[n]; v.Value != nil && (n.Name == "true" || n.Name == "false") {
			r.add(n, "not "+n.Name, "!"+n.Name)
		}
	}
	return !r.skip[n]
}

func (r *rewriter) statements(list []ast.Stmt) {
	for _, s := range list {
		switch s := s.(type) {
		case *ast.AssignStmt:
			if s.Tok != token.DEFINE {
				r.add(s, "remove "+r.show(s), "")
			}
		case *ast.ExprStmt, *ast.IncDecStmt, *ast.DeferStmt:
			r.add(s, "remove "+r.show(s), "")
		case *ast.BranchStmt:
			if s.Tok == token.CONTINUE || s.Tok == token.BREAK {
				r.add(s, "remove "+r.show(s), "")
			}
			if s.Tok == token.CONTINUE {
				r.add(s, r.show(s)+" => break", "break")
			}
		}
	}
}

// print returns the source of [from,to) with every change of the nodes inside
// n built in.
func (r *rewriter) print(n ast.Node, from, to token.Pos) string {
	type part struct {
		n    ast.Node
		text string
	}
	var parts []part
	ast.Inspect(n, func(c ast.Node) bool {
		if f, ok := c.(*ast.FuncDecl); ok {
			r.fn = f.Name.Name
		}
		if c == nil || c == n || r.todo[c] == nil {
			return true
		}
		parts = append(parts, part{c, r.replace(c)})
		return false
	})
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].n.Pos() < parts[j].n.Pos() })
	var b strings.Builder
	at := r.offset(from)
	for _, p := range parts {
		b.Write(r.src[at:r.offset(p.n.Pos())])
		b.WriteString(p.text)
		at = r.offset(p.n.End())
	}
	b.Write(r.src[at:r.offset(to)])
	return b.String()
}

func (r *rewriter) replace(n ast.Node) string {
	first := len(*r.out) + 1
	for _, c := range r.todo[n] {
		id := fmt.Sprintf("%s %s: %s", r.name, r.fn, c.what)
		if r.seen[id]++; r.seen[id] > 1 {
			id += fmt.Sprintf(" (%d)", r.seen[id])
		}
		*r.out = append(*r.out, mutant{id, r.fset.Position(n.Pos())})
	}
	inner := r.print(n, n.Pos(), n.End())
	e, ok := n.(ast.Expr)
	if !ok {
		// Not a switch, in which break would mean something else.
		var b strings.Builder
		for i, c := range r.todo[n] {
			fmt.Fprintf(&b, "if mutantOn == %d { %s } else ", first+i, c.with)
		}
		return b.String() + "{ " + inner + " }"
	}
	t := types.TypeString(types.Default(r.info.Types[e].Type), func(p *types.Package) string {
		if p == r.pkg {
			return ""
		}
		return p.Name()
	})
	var b strings.Builder
	fmt.Fprintf(&b, "func() %s { switch mutantOn {", t)
	for i, c := range r.todo[n] {
		fmt.Fprintf(&b, "\ncase %d: return %s", first+i, c.with)
	}
	fmt.Fprintf(&b, "\n}\nreturn %s }()", inner)
	return b.String()
}

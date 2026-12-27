package txuse

import (
	"go/ast"
	"go/types"
	"slices"
)

// Forgotten reports queries that are built but never run, and calls whose error
// is thrown away without saying so. The generated package has the import path gen.
func Forgotten(gen string, files []*ast.File, info *types.Info) []Finding {
	c := &forgotten{checker{gen: gen, info: info}, map[*types.Var]*variable{}}
	type query struct {
		call *ast.CallExpr
		run  string // method that runs it
		in   *types.Var
	}
	var stored []query
	for _, f := range files {
		ast.PreorderStack(f, nil, func(n ast.Node, stack []ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if v, ok := info.Uses[n].(*types.Var); ok {
					used, to := c.fate(n, stack)
					c.variable(v).used = c.variable(v).used || used
					c.variable(v).to = append(c.variable(v).to, to)
				}
			case *ast.CallExpr:
				f := c.callee(n.Fun)
				if f == nil {
					break
				}
				if fails(f) && f.Name() != "Close" && dropped(stack) {
					c.report(n, "the error of %s is ignored; check it, or assign it to _", types.ExprString(n.Fun))
				}
				if run := c.runner(f.Signature().Results()); run != "" {
					switch used, to := c.fate(n, stack); {
					case to != nil:
						stored = append(stored, query{n, run, to})
					case !used:
						c.never(n, run)
					}
				}
			}
			return true
		})
	}
	for _, q := range stored { // all uses are known now
		if !c.runs(q.in, nil) {
			c.never(q.call, q.run)
		}
	}
	return c.found
}

type forgotten struct {
	checker
	vars map[*types.Var]*variable
}

// variable is what happens to the value of a variable, anywhere in the code.
type variable struct {
	used bool         // it runs, or goes where this check does not follow it
	to   []*types.Var // variables that it is assigned to, or nil
}

func (c *forgotten) variable(v *types.Var) *variable {
	if c.vars[v] == nil {
		c.vars[v] = &variable{}
	}
	return c.vars[v]
}

func (c *forgotten) never(call *ast.CallExpr, run string) {
	c.report(call, "%s never runs; call %s on it", types.ExprString(call), run)
}

// runs reports whether a query in the variable can run.
func (c *forgotten) runs(v *types.Var, seen []*types.Var) bool {
	if v == nil || slices.Contains(seen, v) {
		return false
	}
	seen = append(seen, v)
	x := c.variable(v)
	return x.used || slices.ContainsFunc(x.to, func(to *types.Var) bool { return c.runs(to, seen) })
}

// callee returns the function or method of the generated package that fun names,
// or nil.
func (c *forgotten) callee(fun ast.Expr) *types.Func {
	s, ok := ast.Unparen(fun).(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	f, ok := c.info.Uses[s.Sel].(*types.Func)
	if !ok || f.Pkg() == nil || f.Pkg().Path() != c.gen {
		return nil
	}
	return f
}

// fails reports whether a function returns an error. The generated methods that
// do are those that run a query, and those of DB.
func fails(f *types.Func) bool {
	r := f.Signature().Results()
	return r.Len() > 0 && types.Identical(r.At(r.Len()-1).Type(), types.Universe.Lookup("error").Type())
}

// runner returns the name of the method that runs a query if the results of a
// function are one, or "".
func (c *forgotten) runner(results *types.Tuple) string {
	if results.Len() != 1 {
		return ""
	}
	p, ok := results.At(0).Type().(*types.Pointer)
	if !ok || c.generated(p.Elem()) == "" || c.generated(p.Elem()) == "TenantDB" { // it has Tx, but is no query
		return ""
	}
	for m := range p.Elem().(*types.Named).Methods() {
		if fails(m) {
			return m.Name()
		}
	}
	return ""
}

// dropped reports whether a call is a statement of its own.
func dropped(stack []ast.Node) bool {
	for _, n := range slices.Backward(stack) {
		switch n.(type) {
		case *ast.ParenExpr:
			continue
		case *ast.ExprStmt, *ast.GoStmt, *ast.DeferStmt:
			return true
		}
		break
	}
	return false
}

// fate tells what the code around an expression does with the query that it
// stands for: use it, keep it in a variable, or neither.
func (c *forgotten) fate(e ast.Node, stack []ast.Node) (used bool, to *types.Var) {
	for _, n := range slices.Backward(stack) {
		switch n := n.(type) {
		case *ast.ParenExpr, *ast.StarExpr:
			e = n
			continue
		case *ast.ExprStmt, *ast.GoStmt, *ast.DeferStmt:
			return false, nil
		case *ast.BinaryExpr: // a comparison
			return false, nil
		case *ast.SelectorExpr: // selecting fragments does not run the query
			f := c.callee(n)
			return f != nil && fails(f), nil
		case *ast.AssignStmt:
			i := slices.IndexFunc(n.Rhs, func(x ast.Expr) bool { return x == e })
			if i < 0 {
				return false, nil // it gets another value
			}
			return c.assigned(n.Lhs[i])
		case *ast.ValueSpec:
			i := slices.IndexFunc(n.Values, func(x ast.Expr) bool { return x == e })
			return c.assigned(n.Names[i])
		}
		break
	}
	return true, nil
}

// assigned tells what becomes of a query that is assigned to x.
func (c *forgotten) assigned(x ast.Expr) (used bool, to *types.Var) {
	id, ok := ast.Unparen(x).(*ast.Ident)
	if !ok {
		return true, nil
	}
	if id.Name == "_" {
		return false, nil
	}
	v := c.info.ObjectOf(id).(*types.Var)
	if v.Kind() == types.PackageVar || v.Kind() == types.ResultVar || types.IsInterface(v.Type()) {
		return true, nil // others can run it, or it runs through another type
	}
	return false, v
}

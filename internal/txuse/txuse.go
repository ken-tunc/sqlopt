// Package txuse finds wrong uses of the generated queries that compile. Find is
// about queries that run outside a transaction, although they are written inside
// one: DB and Tx have the same query methods. Forgotten is about queries that
// never run, and errors that nobody looks at. Tenants is about code that chooses the
// tenant.
package txuse

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
)

// Finding is a mistake.
type Finding struct {
	Pos token.Pos
	Msg string
}

// Find reads every function that has a parameter of type *Tx or *TenantTx, which includes
// the callbacks of DB.Tx, and reports what is not bound to that transaction.
// The generated package has the import path gen.
func Find(gen string, files []*ast.File, info *types.Info) []Finding {
	c := &checker{gen: gen, info: info, hidden: map[ast.Expr]kind{}}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return !c.function(n.Pos(), n.Type, n.Body)
			case *ast.FuncDecl:
				// The receiver is in front of the name: it comes from outside.
				return n.Body != nil && !c.function(n.Name.Pos(), n.Type, n.Body)
			}
			return true
		})
	}
	return c.found
}

type checker struct {
	gen  string
	info *types.Info

	tx     string    // name of the transaction in the function being read
	lo, hi token.Pos // what is declared here belongs to the function
	found  []Finding

	// What a type switch or a loop over a function gets out of an expression
	// whose own type does not tell.
	hidden map[ast.Expr]kind
}

// function reads a function if it has a transaction.
func (c *checker) function(pos token.Pos, t *ast.FuncType, body *ast.BlockStmt) bool {
	for _, p := range t.Params.List {
		if !c.isTx(c.info.TypeOf(p.Type)) {
			continue
		}
		c.tx = "tx"
		if len(p.Names) > 0 && p.Names[0].Name != "_" {
			c.tx = p.Names[0].Name
		}
		c.lo, c.hi = pos, body.End()
		c.visit(body)
		return true
	}
	return false
}

func (c *checker) isTx(t types.Type) bool {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	name := c.generated(t)
	return name == "Tx" || name == "TenantTx"
}

// visit reports the innermost expressions below n that are not bound to the
// transaction, and whether there are any: what is made from them is not
// reported again.
func (c *checker) visit(n ast.Node) bool {
	c.hide(n)
	found := false
	ast.Inspect(n, func(m ast.Node) bool {
		if m == n {
			return true
		}
		if m != nil {
			found = c.visit(m) || found
		}
		return false
	})
	if found {
		return true
	}
	e, _ := n.(ast.Expr) // nil for a statement, which judge accepts
	k := c.judge(e)
	if a, ok := e.(*ast.TypeAssertExpr); ok && a.Type == nil {
		e = a.X // x.(type) cannot be printed
	}
	switch k {
	case pool:
		c.report(e, "%s runs outside the transaction; use %s", types.ExprString(e), c.tx)
	case bound:
		c.report(e, "%s does not come from %s, so it can run outside the transaction", types.ExprString(e), c.tx)
	default:
		return false
	}
	return true
}

// hide fills hidden for the expression that a statement takes values from.
func (c *checker) hide(n ast.Node) {
	switch n := n.(type) {
	case *ast.TypeSwitchStmt:
		var x ast.Expr
		switch a := n.Assign.(type) {
		case *ast.ExprStmt:
			x = a.X
		case *ast.AssignStmt:
			x = a.Rhs[0]
		}
		for _, s := range n.Body.List {
			for _, t := range s.(*ast.CaseClause).List {
				c.hidden[x] = max(c.hidden[x], c.kind(c.info.TypeOf(t), nil))
			}
		}
	case *ast.RangeStmt:
		if f, ok := c.info.TypeOf(n.X).Underlying().(*types.Signature); ok {
			yield := f.Params().At(0).Type().Underlying().(*types.Signature)
			c.hidden[n.X] = c.kind(yield.Params(), nil)
		}
	}
}

func (c *checker) report(e ast.Expr, format string, args ...any) {
	c.found = append(c.found, Finding{e.Pos(), fmt.Sprintf(format, args...)})
}

// kind tells what a value can run queries on.
type kind int

const (
	none  kind = iota
	bound      // on what it was made from: a DB or a transaction
	pool       // always on the DB
)

// judge returns none for what is bound to the transaction, or to nothing.
func (c *checker) judge(e ast.Expr) kind {
	k := c.hidden[e]
	switch e := e.(type) {
	case *ast.Ident, *ast.TypeAssertExpr:
	case *ast.SelectorExpr:
		k = max(k, c.embedded(c.info.Selections[e]))
	case *ast.CallExpr:
		if f := c.info.Types[e.Fun]; f.IsType() || f.IsBuiltin() {
			return none // makes nothing that is not in its arguments
		}
	default:
		if k == none {
			return none // its parts have been judged
		}
	}
	if tv := c.info.Types[e]; tv.IsValue() {
		k = max(k, c.kind(tv.Type, nil))
	}
	if k == bound && c.usesLocal(e) {
		return none
	}
	return k
}

// embedded judges the embedded fields that a selector passes through without
// naming them.
func (c *checker) embedded(s *types.Selection) kind {
	k := none
	if s == nil { // a name of another package
		return k
	}
	if c.kind(s.Recv(), nil) != none {
		return k // the receiver is judged itself, for (*gen.Tx).Get as an argument
	}
	t := s.Recv()
	for _, i := range s.Index()[:len(s.Index())-1] {
		if p, ok := t.Underlying().(*types.Pointer); ok {
			t = p.Elem()
		}
		t = t.Underlying().(*types.Struct).Field(i).Type()
		k = max(k, c.kind(t, nil))
	}
	return k
}

// usesLocal reports whether e uses a variable of the function that can hold
// something bound to the transaction.
func (c *checker) usesLocal(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			v, ok := c.info.Uses[id].(*types.Var)
			found = found || ok && !v.IsField() && c.lo <= v.Pos() && v.Pos() < c.hi && canHold(v.Type(), nil)
		}
		return !found
	})
	return found
}

// canHold reports whether a value of the type can hold a transaction.
func canHold(t types.Type, seen []types.Type) bool {
	for _, s := range seen {
		if types.Identical(s, t) {
			return false
		}
	}
	seen = append(seen, t)
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return false
	case *types.Interface:
		return !types.Identical(t, types.Universe.Lookup("error").Type())
	case *types.Struct:
		for f := range u.Fields() {
			if canHold(f.Type(), seen) {
				return true
			}
		}
		return false
	case interface{ Elem() types.Type }:
		return canHold(u.Elem(), seen)
	}
	return true
}

// kind looks into pointers and collections, but not into the user's structs.
func (c *checker) kind(t types.Type, seen []types.Type) kind {
	switch c.generated(t) {
	case "":
	case "DB", "TenantDB":
		return pool
	default:
		if c.runs(t, nil) {
			return bound
		}
		return none
	}
	for _, s := range seen {
		if types.Identical(s, t) {
			return none
		}
	}
	seen = append(seen, t)
	switch u := t.Underlying().(type) {
	case *types.Tuple: // the results of a call
		k := none
		for v := range u.Variables() {
			k = max(k, c.kind(v.Type(), seen))
		}
		return k
	case interface{ Elem() types.Type }:
		return c.kind(u.Elem(), seen)
	}
	return none
}

// generated returns the name of a type of the generated package, or "".
func (c *checker) generated(t types.Type) string {
	if n, ok := types.Unalias(t).(*types.Named); ok {
		return declared(n, c.gen)
	}
	return ""
}

// declared returns the name of a type if the package declares it, or "".
func declared(n *types.Named, pkg string) string {
	if p := n.Obj().Pkg(); p != nil && p.Path() == pkg {
		return n.Obj().Name()
	}
	return ""
}

// runs reports whether a generated type holds what runs its SQL.
func (c *checker) runs(t types.Type, seen []*types.Named) bool {
	if n, ok := types.Unalias(t).(*types.Named); ok {
		if declared(n, c.gen+"/internal/rt") == "Execer" {
			return true
		}
		for _, s := range seen {
			if s == n {
				return false
			}
		}
		seen = append(seen, n)
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for f := range u.Fields() {
			if c.runs(f.Type(), seen) {
				return true
			}
		}
	case *types.Pointer:
		return c.runs(u.Elem(), seen)
	}
	return false
}

package txuse

import (
	"go/ast"
	"go/types"
)

// Tenants finds every place that chooses the tenant: ForTenant of the generated
// package, called or used as a value, and methods of interfaces that can be it.
func Tenants(gen string, files []*ast.File, info *types.Info) []Finding {
	c := &checker{gen: gen, info: info}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && c.choosesTenant(info.Uses[id]) {
				c.report(id, "%s chooses the tenant, which only the packages under tenant_from may do; take a *TenantDB or *TenantTx as a parameter instead", id.Name)
			}
			return true
		})
	}
	return c.found
}

func (c *checker) choosesTenant(o types.Object) bool {
	f, ok := o.(*types.Func)
	if !ok || f.Name() != "ForTenant" {
		return false
	}
	recv := f.Signature().Recv()
	if recv == nil {
		return false
	}
	if types.IsInterface(recv.Type()) {
		for r := range f.Signature().Results().Variables() {
			// In generic code, the result can be a type parameter that stands for one.
			if _, ok := types.Unalias(r.Type()).(*types.TypeParam); ok || c.kind(r.Type(), nil) != none {
				return true
			}
		}
		return false
	}
	return f.Pkg().Path() == c.gen
}

package audit

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/packages"
)

// A package-private slice used exclusively as the operand of range cannot
// have its header reassigned or addressed by the analyzed Go code. Its
// initial length is only an upper bound (it can be nil during initialization).
func literalBounds(pkgs []*packages.Package) map[types.Object]int64 {
	bounds := map[types.Object]int64{}
	for _, pkg := range pkgs {
		info := pkg.TypesInfo
		for _, init := range info.InitOrder {
			if len(init.Lhs) != 1 {
				continue
			}
			v := init.Lhs[0]
			if v.Exported() || v.Parent() != pkg.Types.Scope() {
				continue
			}
			if _, ok := v.Type().Underlying().(*types.Slice); !ok {
				continue
			}
			lit, ok := init.Rhs.(*ast.CompositeLit)
			if !ok {
				continue
			}
			bounds[v] = int64(len(lit.Elts))
			for _, elem := range lit.Elts {
				if _, keyed := elem.(*ast.KeyValueExpr); keyed {
					delete(bounds, v)
					break
				}
			}
		}
		reads := map[*ast.Ident]bool{}
		for _, file := range pkg.Syntax {
			ast.Inspect(file, func(n ast.Node) bool {
				if loop, ok := n.(*ast.RangeStmt); ok {
					if id, ok := loop.X.(*ast.Ident); ok {
						reads[id] = true
					}
				}
				return true
			})
		}
		for id, obj := range info.Uses {
			if !reads[id] {
				delete(bounds, obj)
			}
		}
	}
	return bounds
}

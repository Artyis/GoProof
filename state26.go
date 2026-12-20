package main

import (
	"go/ast"
	"go/types"
)

func isError(t types.Type) bool { return types.Identical(t, types.Universe.Lookup("error").Type()) }
func errorValue(nilFlag string) value {
	return value{data: &aggregate{boxed: true, opaqueInterface: true, nilFlag: nilFlag}}
}

// Package variables are arbitrary at entry, even when initialized by a literal.
// References could alias package storage, so exclude them from this model.
func (v *engine) globals(f *ast.FuncDecl, s *state) {
	ast.Inspect(f.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj, ok := v.pkg.TypesInfo.Uses[id].(*types.Var)
		if !ok || obj.Pkg() != v.pkg.Types || obj.Parent() != v.pkg.Types.Scope() {
			return true
		}
		if _, ok := s.vars[obj]; ok {
			return true
		}
		b, ok := obj.Type().Underlying().(*types.Basic)
		if !ok || b.Info()&(types.IsInteger|types.IsBoolean|types.IsString) == 0 {
			return true
		}
		if v.references != 0 || v.concurrent(f) {
			reject("global state with possible alias or concurrency")
		}
		s.vars[obj] = v.fresh(obj.Type(), "global."+obj.Name(), s)
		return true
	})
}

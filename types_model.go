package main

import (
	"go/ast"
	"go/types"
)

// Only monomorphic instantiations with concrete integer/boolean arguments
// are inlined. The generic declaration alone is not a universal proof.
func (v *engine) concrete(t types.Type) types.Type {
	if param, ok := types.Unalias(t).(*types.TypeParam); ok {
		if resolved := v.subst[param]; resolved != nil {
			return resolved
		}
		reject("unresolved type parameter %s", param)
	}
	return t
}
func (v *engine) instantiate(id *ast.Ident, sig *types.Signature) map[*types.TypeParam]types.Type {
	params := sig.TypeParams()
	if params.Len() == 0 {
		return nil
	}
	instance, ok := v.pkg.TypesInfo.Instances[id]
	if !ok || instance.TypeArgs.Len() != params.Len() {
		reject("missing type arguments")
	}
	result := map[*types.TypeParam]types.Type{}
	for i := range params.Len() {
		arg := v.concrete(instance.TypeArgs.At(i))
		if !scalarType(arg) {
			reject("generic call requires scalar instantiation")
		}
		result[params.At(i)] = arg
	}
	return result
}

// Runtime interface identity includes substitutions inside composite
// types. Comparing a declaration's *T with *int before instantiation
// would silently turn a successful assertion into a failed one.
func (v *engine) runtimeType(t types.Type) types.Type {
	if len(v.subst) == 0 {
		return t
	}
	t = types.Unalias(v.concrete(t))
	switch u := t.(type) {
	case *types.Basic:
		return t
	case *types.Named:
		if u.TypeArgs().Len() == 0 && (u.Obj().Pkg() == nil || u.Obj().Parent() == u.Obj().Pkg().Scope()) {
			return t
		}
	case *types.Pointer:
		return types.NewPointer(v.runtimeType(u.Elem()))
	case *types.Slice:
		return types.NewSlice(v.runtimeType(u.Elem()))
	case *types.Array:
		return types.NewArray(v.runtimeType(u.Elem()), u.Len())
	case *types.Map:
		return types.NewMap(v.runtimeType(u.Key()), v.runtimeType(u.Elem()))
	}
	reject("unsupported generic runtime type %s", t)
	return nil
}

// A typed nil pointer still carries a dynamic type in an interface.
func (v *engine) box(x value, t types.Type) value {
	if x.data != nil && x.data.boxed {
		return x
	}
	if t == nil || t == types.Typ[types.UntypedNil] {
		return value{data: &aggregate{boxed: true, nilFlag: "true"}}
	}
	t = v.runtimeType(t)
	if types.IsInterface(t) {
		reject("unknown dynamic type")
	}
	return value{data: &aggregate{boxed: true, nilFlag: "false", dynamic: types.Default(t), payload: &x}}
}
func (v *engine) assertType(n *ast.TypeAssertExpr, s state, pair bool) (value, value) {
	a := v.expr(n.X, s, nil).object()
	target := v.runtimeType(v.pkg.TypesInfo.TypeOf(n.Type))
	if a.opaqueInterface || !a.boxed || types.IsInterface(target) {
		reject("expected concrete type assertion")
	}
	if a.dynamic != nil && types.Identical(a.dynamic, target) {
		return *a.payload, value{term: "true", boolean: true}
	}
	if !pair {
		v.fail(s.path, "true", "failed type assertion")
	}
	return v.zero(target), value{term: "false", boolean: true}
}
func (v *engine) method(sel *ast.SelectorExpr, s state) (*types.Func, value) {
	recv := v.expr(sel.X, s, nil)
	t := v.pkg.TypesInfo.TypeOf(sel.X)
	if recv.data != nil && recv.data.boxed {
		if recv.data.dynamic == nil {
			reject("unknown or nil interface receiver")
		}
		t, recv = recv.data.dynamic, *recv.data.payload
	}
	obj, index, _ := types.LookupFieldOrMethod(t, v.pkg.TypesInfo.Types[sel.X].Addressable(), v.pkg.Types, sel.Sel.Name)
	fn, ok := obj.(*types.Func)
	if !ok || len(index) != 1 {
		reject("unsupported method receiver")
	}
	want := fn.Signature().Recv().Type()
	if !types.Identical(want, t) {
		if p, ok := t.Underlying().(*types.Pointer); ok && types.Identical(p.Elem(), want) {
			recv = v.deref(recv, s)
		} else if p, ok := want.(*types.Pointer); ok && types.Identical(t, p.Elem()) {
			recv = v.address(sel.X, s)
		} else {
			reject("unsupported method receiver")
		}
	}
	return fn, recv
}

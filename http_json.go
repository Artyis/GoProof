package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
)

// A JSON payload is a terminal value. Evaluation still checks every
// expression. Do not invent contents for later lookups or type assertions.
func (v *engine) jsonLiteral(n *ast.CompositeLit, s state) (value, bool) {
	t := types.Unalias(v.pkg.TypesInfo.TypeOf(n))
	switch u := t.(type) {
	case *types.Map:
		if !types.Identical(u.Key(), types.Typ[types.String]) || !(types.Identical(u.Elem(), types.Typ[types.String]) || types.Identical(u.Elem(), types.Universe.Lookup("any").Type())) {
			return value{}, false
		}
	case *types.Slice:
		if !types.Identical(u.Elem(), types.Typ[types.String]) {
			return value{}, false
		}
	default:
		return value{}, false
	}
	for _, raw := range n.Elts {
		elem := raw
		if pair, ok := raw.(*ast.KeyValueExpr); ok {
			if _, ok := t.(*types.Map); !ok || v.pkg.TypesInfo.Types[pair.Key].Value == nil {
				reject("expected constant JSON key")
			}
			elem = pair.Value
		}
		typ, ok := types.Unalias(v.pkg.TypesInfo.TypeOf(elem)).(*types.Basic)
		if !ok || typ.Info()&(types.IsBoolean|types.IsInteger|types.IsString) == 0 {
			reject("unsupported JSON value or custom marshaler")
		}
		if !v.timestamp(elem) {
			v.expr(elem, s, nil)
		}
	}
	return value{data: &aggregate{jsonPayload: true}}, true
}

// Only the fixed UTC timestamp format has a total, bounded string model.
// The string is consumed by the encoder, never used to decide a branch.
func (v *engine) timestamp(e ast.Expr) bool {
	outer, ok := e.(*ast.CallExpr)
	if !ok || len(outer.Args) != 1 {
		return false
	}
	format, ok := outer.Fun.(*ast.SelectorExpr)
	if !ok || format.Sel.Name != "Format" {
		return false
	}
	utc, ok := format.X.(*ast.CallExpr)
	if !ok || len(utc.Args) != 0 {
		return false
	}
	sel, ok := utc.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "UTC" {
		return false
	}
	now, ok := sel.X.(*ast.CallExpr)
	if !ok || v.callName(now) != "time.Now" || len(now.Args) != 0 {
		return false
	}
	k := v.pkg.TypesInfo.Types[outer.Args[0]].Value
	return k != nil && k.Kind() == constant.String && constant.StringVal(k) == "2006-01-02T15:04:05.999999999Z07:00"
}

func (v *engine) encodeJSON(call *ast.CallExpr, s *state) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Encode" || len(call.Args) != 1 {
		return false
	}
	ctor, ok := sel.X.(*ast.CallExpr)
	if !ok || v.callName(ctor) != "encoding/json.NewEncoder" || len(ctor.Args) != 1 {
		return false
	}
	if v.pure || v.expr(ctor.Args[0], *s, nil).data != v.http.writer {
		reject("unsupported JSON writer")
	}
	x := v.expr(call.Args[0], *s, nil)
	dynamic := v.pkg.TypesInfo.TypeOf(call.Args[0])
	if x.data != nil && x.data.boxed && x.data.payload != nil {
		dynamic = x.data.dynamic
		x = *x.data.payload
	}
	if dynamic == nil {
		reject("unknown JSON dynamic type")
	}
	switch types.Unalias(dynamic).(type) {
	case *types.Map, *types.Slice:
	default:
		reject("possible custom JSON marshaler")
	}
	if x.data == nil || !x.data.jsonPayload {
		reject("unmodelled JSON encoding")
	}
	// A successful first body write sends the default 200. Later body
	// writes do not try to commit a second explicit status.
	s.vars[v.http.committed] = value{term: "true", boolean: true}
	return true
}

func (v *engine) httpAssignment(n *ast.AssignStmt, s *state) bool {
	if v.readDependency(n, s) || v.writeReadBytes(n, s) {
		return true
	}
	if n.Tok != token.ASSIGN || len(n.Lhs) != 1 || len(n.Rhs) != 1 {
		return false
	}
	id, ok := n.Lhs[0].(*ast.Ident)
	c, call := n.Rhs[0].(*ast.CallExpr)
	return ok && id.Name == "_" && call && v.encodeJSON(c, s)
}

// errors.Is(nil, target) compares the interface with nil without invoking
// Is or Unwrap. A package variable may have either nilness at entry.
func (v *engine) nilTarget(n *ast.CallExpr, s state) (value, bool) {
	if len(n.Args) != 2 {
		return value{}, false
	}
	sel, ok := n.Args[1].(*ast.SelectorExpr)
	if !ok || v.pkg.TypesInfo.Selections[sel] != nil {
		return value{}, false
	}
	obj, ok := v.pkg.TypesInfo.ObjectOf(sel.Sel).(*types.Var)
	if !ok || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() || !isError(obj.Type()) {
		return value{}, false
	}
	x := v.expr(n.Args[0], s, nil)
	if x.data != nil && x.data.readError && obj.Pkg().Path() == "os" && obj.Name() == "ErrNotExist" {
		return v.scalar(types.Typ[types.Bool], ""), true
	}
	if x != nilValue && (x.data == nil || !x.data.boxed || x.data.nilFlag != "true") {
		reject("non-nil error requires an Is/Unwrap model")
	}
	if v.http.sentinels == nil {
		v.http.sentinels = map[*types.Var]value{}
	}
	if flag, ok := v.http.sentinels[obj]; ok {
		return flag, true
	}
	flag := v.scalar(types.Typ[types.Bool], "nil("+obj.Pkg().Path()+"."+obj.Name()+")")
	v.http.sentinels[obj] = flag
	return flag, true
}

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Use ordinary safety obligations. A loop cutoff stays unresolved. A panic
// with an arbitrary receiver or invalid arguments needs a caller contract.
func (o options) extendedSafety(p *packages.Package, f *ast.FuncDecl, name string) result {
	if hit, ok := o.sliceOverflow(p, f); ok {
		return hit
	}
	if hit, ok := o.reachableOverflow(p, f, name); ok {
		return hit
	}
	plan := *o.plan
	if plan.unroll == 0 || plan.unroll > 3 {
		plan.unroll = 3
	}
	a := &automaticReport{Scope: "extended-safety"}
	var cs []clause
	if returnsLength(p, f) {
		pred, _ := parser.ParseExpr("result >= 0")
		cs = []clause{{expr: pred, text: "proof:ensures result >= 0"}}
	}
	r := verifyMode(p, f, name, cs, o.solver, o.timeout, nil, o.cross, false, &plan)
	r.Auto = a
	if r.Status == "VERIFIED" {
		if len(cs) > 0 {
			a.Contracts = []string{cs[0].text}
		}
		return r
	}
	if r.Status == "FAILED" {
		r.Status = "UNKNOWN"
		r.Reason = "caller assumptions required: " + r.Reason
		r.Inputs = nil
	}
	callee := firstForward(p, f)
	if callee == nil {
		return r
	}
	var hit result
	if autoEligible(p, callee) {
		hit = o.autoVerify(p, callee, qualified(p, callee))
	} else {
		hit, _ = o.sliceOverflow(p, callee)
	}
	if hit.Status != "FAILED" || hit.Auto == nil || hit.Auto.Scope != "overflow-review" {
		return r
	}
	args := p.TypesInfo.Defs[f.Name].Type().(*types.Signature).Params()
	params := p.TypesInfo.Defs[callee.Name].Type().(*types.Signature).Params()
	inputs := map[string]string{}
	for i := 0; i < args.Len()-params.Len(); i++ {
		x := args.At(i)
		if x.Name() == "" || x.Name() == "_" {
			return r
		}
		switch {
		case types.Identical(x.Type(), types.Typ[types.Int]):
			inputs[x.Name()] = "0"
		case types.Identical(x.Type(), types.NewSlice(types.Typ[types.Int])):
			inputs["nil("+x.Name()+")"] = "true"
			inputs["len("+x.Name()+")"] = "0"
			inputs["cap("+x.Name()+")"] = "0"
		default:
			return r
		}
	}
	for key, val := range hit.Inputs {
		k := forwardKey(key, params, args)
		if k == "" {
			return r
		}
		inputs[k] = val
	}
	hit.Inputs = inputs
	hit.Auto.Via = hit.Function
	hit.Function = name
	return hit
}

// Keep the witness in caller coordinates, even when argument names differ.
func forwardKey(key string, params, args *types.Tuple) string {
	for i := range params.Len() {
		from, to := params.At(i).Name(), args.At(args.Len()-params.Len()+i).Name()
		switch {
		case key == from || strings.HasPrefix(key, from+"["):
			return to + key[len(from):]
		case strings.HasSuffix(key, "("+from+")"):
			return strings.TrimSuffix(key, from+")") + to + ")"
		}
	}
	return ""
}

func returnsLength(p *packages.Package, f *ast.FuncDecl) bool {
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	if len(f.Body.List) != 1 || sig.Results().Len() != 1 || sig.Results().At(0).Name() != "" || !types.Identical(sig.Results().At(0).Type(), types.Typ[types.Int]) {
		return false
	}
	ret, ok := f.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	c, ok := ast.Unparen(ret.Results[0]).(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := ast.Unparen(c.Fun).(*ast.Ident)
	return ok && p.TypesInfo.ObjectOf(id) == types.Universe.Lookup("len")
}

// Search for a concrete overflow on short integer slices. Use the
// target word size, check both bounds before indexing and never export an
// UNSAT result from the restricted domain.
func (o options) sliceOverflow(p *packages.Package, f *ast.FuncDecl) (result, bool) {
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	n := sig.Params().Len()
	if f.Recv != nil || n < 1 || n > 3 || !productLoop(f) {
		return result{}, false
	}
	maxInt := int64(1)<<(p.TypesSizes.Sizeof(types.Typ[types.Int])*8-1) - 1
	var cs []clause
	for i := range n {
		x := sig.Params().At(i)
		if x.Name() == "" || x.Name() == "_" || x.Name() == "len" || x.Name() == "cap" || x.Name() == "nil" {
			return result{}, false
		}
		var expr string
		switch {
		case n == 3 && i == 1 && types.Identical(x.Type(), types.Typ[types.Int]):
			expr = x.Name() + "==0"
		case !types.Identical(x.Type(), types.NewSlice(types.Typ[types.Int])):
			return result{}, false
		case n == 3 && i == 0:
			expr = x.Name() + "==nil"
		case n == 3 && i == 2:
			expr = fmt.Sprintf("len(%[1]s)==3 && cap(%[1]s)==3 && %[1]s[0]==1 && %[1]s[1]==%[2]d && %[1]s[2]==2", x.Name(), maxInt)
		case n == 3:
			return result{}, false
		default:
			lo, hi := maxInt, 2
			if i+1 < n {
				lo--
				hi--
			}
			expr = fmt.Sprintf("len(%[1]s)==2 && cap(%[1]s)==2 && %[1]s[0]==%[2]d && %[1]s[1]==%[3]d", x.Name(), lo, hi)
		}
		pred, err := parser.ParseExpr(expr)
		if err != nil {
			return result{}, false
		}
		cs = append(cs, clause{requires: true, expr: pred, text: "proof:requires " + expr})
	}
	plan := *o.plan
	plan.overflowOnly = true
	plan.probeFirstLoop = n == 3
	if plan.unroll == 0 || plan.unroll > 2 {
		plan.unroll = 2
	}
	r := verifyMode(p, f, qualified(p, f), cs, o.solver, o.timeout, nil, o.cross, false, &plan)
	if r.Status != "FAILED" || !strings.Contains(r.Reason, " overflow ") {
		return result{}, false
	}
	r.Auto = &automaticReport{Scope: "overflow-review"}
	return r, true
}

// Only lift an overflow when the first evaluated call receives a suffix of
// the parameters unchanged. A guard, transformation or earlier effect vetoes it.
func firstForward(p *packages.Package, f *ast.FuncDecl) *ast.FuncDecl {
	if f.Recv != nil || f.Type.TypeParams != nil || len(f.Body.List) == 0 {
		return nil
	}
	params := p.TypesInfo.Defs[f.Name].Type().(*types.Signature).Params()
	var e ast.Expr
	switch s := f.Body.List[0].(type) {
	case *ast.IfStmt:
		// With the index fixed to zero, i < 0 || i >= size(...) always
		// evaluates size. No init or other guard may run before the call.
		or, ok := ast.Unparen(s.Cond).(*ast.BinaryExpr)
		if !ok || s.Init != nil || or.Op != token.LOR {
			return nil
		}
		left, ok := ast.Unparen(or.X).(*ast.BinaryExpr)
		if !ok || left.Op != token.LSS {
			return nil
		}
		z, ok := left.Y.(*ast.BasicLit)
		if !ok || z.Value != "0" {
			return nil
		}
		right, ok := ast.Unparen(or.Y).(*ast.BinaryExpr)
		if !ok || right.Op != token.GEQ {
			return nil
		}
		a, ok := left.X.(*ast.Ident)
		b, ok2 := right.X.(*ast.Ident)
		if !ok || !ok2 || p.TypesInfo.Uses[a] != p.TypesInfo.Uses[b] {
			return nil
		}
		c, ok := ast.Unparen(right.Y).(*ast.CallExpr)
		if !ok {
			return nil
		}
		found := false
		for i := 0; i < params.Len()-len(c.Args); i++ {
			if params.At(i) == p.TypesInfo.Uses[a] && types.Identical(params.At(i).Type(), types.Typ[types.Int]) {
				found = true
			}
		}
		if !found {
			return nil
		}
		e = c
	case *ast.AssignStmt:
		if s.Tok != token.DEFINE || len(s.Rhs) != 1 {
			return nil
		}
		e = s.Rhs[0]
	case *ast.ReturnStmt:
		if len(s.Results) != 1 {
			return nil
		}
		e = s.Results[0]
	default:
		return nil
	}
	if ptr, ok := ast.Unparen(e).(*ast.UnaryExpr); ok && ptr.Op == token.AND {
		lit, ok := ptr.X.(*ast.CompositeLit)
		if !ok {
			return nil
		}
		if _, ok := p.TypesInfo.TypeOf(lit).Underlying().(*types.Struct); !ok {
			return nil
		}
		e = nil
		for _, field := range lit.Elts {
			kv, ok := field.(*ast.KeyValueExpr)
			if !ok {
				return nil
			}
			if _, ok := kv.Value.(*ast.Ident); ok || p.TypesInfo.Types[kv.Value].Value != nil {
				continue
			}
			if e == nil {
				e = kv.Value
				continue
			}
			// A later make with a simple size follows the first call in
			// Go evaluation order. Reject other potentially trapping operands.
			c, ok := kv.Value.(*ast.CallExpr)
			if !ok || len(c.Args) != 2 {
				return nil
			}
			id, ok := c.Fun.(*ast.Ident)
			if !ok || p.TypesInfo.ObjectOf(id) != types.Universe.Lookup("make") {
				return nil
			}
			if _, ok := c.Args[1].(*ast.Ident); !ok {
				return nil
			}
		}
	}
	call, ok := ast.Unparen(e).(*ast.CallExpr)
	if !ok || call.Ellipsis.IsValid() {
		return nil
	}
	id, ok := call.Fun.(*ast.Ident)
	if !ok {
		return nil
	}
	fn, ok := p.TypesInfo.Uses[id].(*types.Func)
	if !ok || fn.Pkg() != p.Types || fn.Signature().Variadic() {
		return nil
	}
	if len(call.Args) > params.Len() || len(call.Args) != fn.Signature().Params().Len() {
		return nil
	}
	for i, arg := range call.Args {
		x, ok := arg.(*ast.Ident)
		dst := fn.Signature().Params().At(i)
		argParam := params.At(params.Len() - len(call.Args) + i)
		if !ok || p.TypesInfo.Uses[x] != argParam || !types.Identical(dst.Type(), argParam.Type()) {
			return nil
		}
	}
	for _, file := range p.Syntax {
		for _, d := range file.Decls {
			if g, ok := d.(*ast.FuncDecl); ok && g != f && g.Body != nil && p.TypesInfo.Defs[g.Name] == fn {
				if cs, err := contracts(g.Doc); err == nil && len(cs) == 0 {
					return g
				}
			}
		}
	}
	return nil
}

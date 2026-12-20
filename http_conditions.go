package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"

	"golang.org/x/tools/go/packages"
)

// A sufficient condition is separate evidence. It cannot change the whole
// handler's verdict or make an incomplete CI run succeed.
type httpCondition struct {
	When   string `json:"when"`
	Result string `json:"result"`
	Scope  string `json:"scope"`
}

func matchesObject(p *packages.Package, e ast.Expr, obj types.Object) bool {
	id, ok := ast.Unparen(e).(*ast.Ident)
	return ok && obj != nil && p.TypesInfo.ObjectOf(id) == obj
}

// A leading guard whose selected branch terminates has no continuation.
// Only strip a disjunction if its leftmost test is sufficient by itself.
func (o options) httpConditions(p *packages.Package, f *ast.FuncDecl, name string) []httpCondition {
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	if len(f.Body.List) == 0 || sig.RecvTypeParams().Len() != 0 {
		return nil
	}
	first, ok := f.Body.List[0].(*ast.IfStmt)
	if !ok {
		return o.forwardedConditions(p, f, sig)
	}
	if first.Init != nil || len(first.Body.List) == 0 {
		return nil
	}
	if _, ok := first.Body.List[len(first.Body.List)-1].(*ast.ReturnStmt); !ok {
		return nil
	}
	test, ok := ast.Unparen(first.Cond).(*ast.BinaryExpr)
	for ok && test.Op == token.LOR {
		test, ok = ast.Unparen(test.X).(*ast.BinaryExpr)
	}
	if !ok || test.Op != token.EQL {
		return nil
	}
	sel, ok := ast.Unparen(test.X).(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	if directField(p, sel, sig.Recv()) && p.TypesInfo.Types[test.Y].IsNil() {
		if _, ok := p.TypesInfo.TypeOf(sel).Underlying().(*types.Pointer); !ok {
			return nil
		}
	} else if directField(p, sel, sig.Params().At(1)) && sel.Sel.Name == "RequestURI" {
		c := p.TypesInfo.Types[test.Y].Value
		if c == nil || c.Kind() != constant.String {
			return nil
		}
	} else {
		return nil
	}
	reduced := *f
	reduced.Body = first.Body
	plan := o.httpPlan()
	plan.projectReceiver = true
	r := verifyMode(p, &reduced, name, nil, o.solver, o.timeout, nil, o.cross, false, plan)
	if r.Status != "VERIFIED" {
		return nil
	}
	return []httpCondition{{render(test), "PROVED", "returning guard"}}
}

// Transfer only an exact, single-call forwarder to concrete, package-level
// functions actually converted to this named callback type in the source.
func (o options) forwardedConditions(p *packages.Package, f *ast.FuncDecl, sig *types.Signature) []httpCondition {
	if sig.Recv() == nil || len(f.Body.List) != 1 {
		return nil
	}
	if _, ok := sig.Recv().Type().Underlying().(*types.Signature); !ok {
		return nil
	}
	stmt, ok := f.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return nil
	}
	c, ok := stmt.X.(*ast.CallExpr)
	if !ok || len(c.Args) != 2 || !matchesObject(p, c.Fun, sig.Recv()) || !matchesObject(p, c.Args[0], sig.Params().At(0)) || !matchesObject(p, c.Args[1], sig.Params().At(1)) {
		return nil
	}
	var out []httpCondition
	seen := map[*types.Func]bool{}
	for _, file := range p.Syntax {
		ast.Inspect(file, func(node ast.Node) bool {
			conv, ok := node.(*ast.CallExpr)
			if !ok || len(conv.Args) != 1 || !p.TypesInfo.Types[conv.Fun].IsType() || !types.Identical(p.TypesInfo.TypeOf(conv), sig.Recv().Type()) {
				return true
			}
			id, ok := conv.Args[0].(*ast.Ident)
			if !ok {
				return true
			}
			fn, ok := p.TypesInfo.ObjectOf(id).(*types.Func)
			if !ok || seen[fn] {
				return true
			}
			seen[fn] = true
			n := o.plan.graph.byFunc[fn]
			if n == nil || n.pkg != p || fn.Signature().Recv() != nil || !httpHandler(p, n.decl) {
				return true
			}
			plan := o.httpPlan()
			r := verifyMode(p, n.decl, n.Name, nil, o.solver, o.timeout, nil, o.cross, false, plan)
			if r.Status == "VERIFIED" {
				out = append(out, httpCondition{"callback bound to " + n.Name, "PROVED", "exact delegation"})
			}
			return true
		})
	}
	return out
}

// Model the bounded body drain only for a standard server request and
// unchanged io.Discard. No assumptions about the bytes or returned errors.
// The reader must be a fresh local consumed exactly once by the next call.
func (v *engine) httpDrain(a *ast.AssignStmt, rest []ast.Stmt, s state) bool {
	if v.pure || len(rest) == 0 || a.Tok != token.DEFINE || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
		return false
	}
	id, ok := a.Lhs[0].(*ast.Ident)
	if !ok {
		return false
	}
	ctor, ok := a.Rhs[0].(*ast.CallExpr)
	if !ok || v.callName(ctor) != "net/http.MaxBytesReader" || len(ctor.Args) != 3 {
		return false
	}
	body, ok := ctor.Args[1].(*ast.SelectorExpr)
	if !ok || body.Sel.Name != "Body" {
		return false
	}
	limit := v.pkg.TypesInfo.Types[ctor.Args[2]].Value
	if limit == nil || limit.Kind() != constant.Int {
		return false
	}
	l, ok := constant.Int64Val(limit)
	if !ok || l < 0 || l > 1<<20 {
		return false
	}
	st, ok := rest[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	copyCall, ok := st.X.(*ast.CallExpr)
	if !ok || v.callName(copyCall) != "io.Copy" || len(copyCall.Args) != 2 || !matchesObject(v.pkg, copyCall.Args[1], v.pkg.TypesInfo.Defs[id]) {
		return false
	}
	discard, ok := copyCall.Args[0].(*ast.SelectorExpr)
	if !ok {
		return false
	}
	obj := v.pkg.TypesInfo.ObjectOf(discard.Sel)
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "io" || obj.Name() != "Discard" || obj.Parent() != obj.Pkg().Scope() || v.pkg.TypesInfo.Selections[discard] != nil {
		return false
	}
	for use, o := range v.pkg.TypesInfo.Uses {
		if o == v.pkg.TypesInfo.Defs[id] && use != copyCall.Args[1] {
			return false
		}
	}
	if v.expr(ctor.Args[0], s, nil).data != v.http.writer || v.expr(body.X, s, nil).data != v.http.request {
		reject("nonstandard HTTP body drain")
	}
	v.http.drained = true
	return true
}

func (v *engine) protocolAtLeast(c *ast.CallExpr, s state) (value, bool) {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "ProtoAtLeast" || len(c.Args) != 2 {
		return value{}, false
	}
	method := v.pkg.TypesInfo.Selections[sel]
	if method == nil || method.Obj().Pkg() == nil || method.Obj().Pkg().Path() != "net/http" {
		return value{}, false
	}
	if v.expr(sel.X, s, nil).data != v.http.request {
		reject("unknown request")
	}
	for _, arg := range c.Args {
		v.expr(arg, s, nil)
	}
	// An independent Boolean over-approximates every protocol version.
	// A satisfiable violation in this abstraction must remain inconclusive.
	v.http.approx = true
	return v.scalar(types.Typ[types.Bool], "protocol"+strconv.Itoa(v.seq)), true
}

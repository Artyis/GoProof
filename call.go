package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"math/big"
	"slices"
)

var nilValue = value{data: &aggregate{nilFlag: "true"}}

func (v *engine) call(n *ast.CallExpr, s state, env map[string]value) value {
	if env == nil && len(n.Args) == 1 && v.pkg.TypesInfo.Types[n.Fun].IsType() {
		dst, ok := v.pkg.TypesInfo.TypeOf(n).Underlying().(*types.Pointer)
		src, ptr := v.pkg.TypesInfo.TypeOf(n.Args[0]).Underlying().(*types.Pointer)
		if ok && ptr && scalarType(dst.Elem()) && types.Identical(dst.Elem().Underlying(), src.Elem().Underlying()) {
			return v.expr(n.Args[0], s, nil)
		}
	}
	if v.http != nil && env == nil {
		if x, ok := v.protocolAtLeast(n, s); ok {
			return x
		}
		if x, ok := v.httpQuery(n, s); ok {
			return x
		}
	}
	if sel, selector := n.Fun.(*ast.SelectorExpr); selector && env == nil {
		if x, ok := v.standardCall(sel, n, s); ok {
			return x
		}
		return v.inline(n, s, nil)
	}
	if env == nil {
		switch n.Fun.(type) {
		case *ast.IndexExpr, *ast.IndexListExpr:
			return v.inline(n, s, nil)
		}
	}
	id, ok := n.Fun.(*ast.Ident)
	if !ok || (env != nil && n.Ellipsis.IsValid()) {
		reject("expected direct call")
	}
	obj := v.pkg.TypesInfo.ObjectOf(id)
	if env != nil && id.Name == "old" && len(n.Args) == 1 {
		return v.expr(n.Args[0], state{s.path, v.entry.vars}, v.inputs)
	}
	_, builtin := obj.(*types.Builtin)
	if env == nil && v.pkg.TypesInfo.Types[n.Fun].IsType() && len(n.Args) == 1 && types.IsInterface(v.pkg.TypesInfo.TypeOf(n)) {
		return v.box(v.expr(n.Args[0], s, nil), v.pkg.TypesInfo.TypeOf(n.Args[0]))
	}
	if env == nil && v.pkg.TypesInfo.Types[n.Fun].IsType() && len(n.Args) == 1 {
		dst, di := v.pkg.TypesInfo.TypeOf(n).Underlying().(*types.Basic)
		src, si := v.pkg.TypesInfo.TypeOf(n.Args[0]).Underlying().(*types.Basic)
		if di && si && dst.Info()&src.Info()&types.IsInteger != 0 {
			// Go truncates integers modulo 2^width, then interprets the sign bit.
			x := v.expr(n.Args[0], s, nil).integer()
			lo, hi := integerBounds(v.pkg, dst)
			width := new(big.Int).Sub(hi, lo)
			width.Add(width, big.NewInt(1))
			low := numeral(lo.String())
			return v.bind(value{term: fmt.Sprintf("(+ %s (mod (- %s %s) %s))", low, x, low, width)})
		}
	}
	if builtin && id.Name == "new" && len(n.Args) == 1 && v.pkg.TypesInfo.Types[n.Args[0]].IsType() {
		typ := v.pkg.TypesInfo.TypeOf(n.Args[0])
		cell := types.NewVar(token.NoPos, nil, "", typ)
		s.vars[cell] = v.zero(typ)
		return value{data: &aggregate{cell: cell, nilFlag: "false", elem: typ}}
	}
	if builtin && id.Name == "make" && len(n.Args) >= 2 {
		if sl, ok := v.pkg.TypesInfo.TypeOf(n).Underlying().(*types.Slice); ok {
			return v.makeSlice(n, sl, s)
		}
	}
	if builtin && id.Name == "make" && len(n.Args) == 1 {
		if m, ok := v.pkg.TypesInfo.TypeOf(n).Underlying().(*types.Map); ok {
			return v.dictionary(m, "", &s, "empty")
		}
	}
	if builtin && (id.Name == "min" || id.Name == "max") && len(n.Args) > 0 {
		best := v.expr(n.Args[0], s, nil)
		op := "<"
		if id.Name == "max" {
			op = ">"
		}
		for _, arg := range n.Args[1:] {
			x := v.expr(arg, s, nil)
			best = v.bind(value{term: "(ite (" + op + " " + best.integer() + " " + x.integer() + ") " + best.term + " " + x.term + ")"})
		}
		return best
	}
	if (builtin || env != nil) && (id.Name == "len" || id.Name == "cap") && len(n.Args) == 1 {
		if env == nil {
			if c := v.pkg.TypesInfo.Types[n].Value; c != nil {
				return value{term: c.ExactString()}
			}
		}
		x := v.expr(n.Args[0], s, env)
		if x.object().length == "" {
			reject("len expects array or slice")
		}
		if id.Name == "cap" {
			if x.data.text {
				reject("cap of string")
			}
			return value{term: x.data.capacity}
		}
		return value{term: x.data.length}
	}
	if env != nil {
		reject("unsupported contract call %s", id)
	}
	return v.inline(n, s, nil)
}

// Statement calls resume the caller separately for every return path. Calls in
// expressions are pure, so their scalar results can be joined using ite.
func (v *engine) inline(n *ast.CallExpr, s state, resume func(state)) value {
	return v.inlineAssign(n, s, resume, nil)
}

// An assignment is a sequence point. Resume the caller on each return
// path with its own heap and scalar results instead of merging side effects.
func (v *engine) inlineAssign(n *ast.CallExpr, s state, resume func(state), lhs []ast.Expr) value {
	target := v.pkg
	var id *ast.Ident
	var fn *types.Func
	var receiver value
	fun := n.Fun
	switch t := fun.(type) {
	case *ast.IndexExpr:
		fun = t.X
	case *ast.IndexListExpr:
		fun = t.X
	}
	switch fun := fun.(type) {
	case *ast.Ident:
		id = fun
	case *ast.SelectorExpr:
		id = fun.Sel
		if selection := v.pkg.TypesInfo.Selections[fun]; selection != nil {
			if selection.Kind() != types.MethodVal {
				reject("method expression")
			}
			fn, receiver = v.method(fun, s)
		} else {
			base, ok := fun.X.(*ast.Ident)
			if !ok {
				reject("expected package selector")
			}
			pkg, ok := v.pkg.TypesInfo.ObjectOf(base).(*types.PkgName)
			if !ok {
				reject("unsupported external call %s", fun.Sel)
			}
			target = v.pkg.Imports[pkg.Imported().Path()]
		}
	default:
		reject("expected direct call")
	}
	if fn == nil {
		fn, _ = v.pkg.TypesInfo.ObjectOf(id).(*types.Func)
	}
	if fn == nil || fn.Pkg() == nil {
		reject("unsupported call %s", id)
	}
	if v.active[fn] || len(v.active) >= 16 {
		reject("recursive call or call depth exceeded: %s", id)
	}
	var decl *ast.FuncDecl
	if v.plan != nil {
		if node := v.plan.graph.byFunc[fn]; node != nil {
			target, decl = node.pkg, node.decl
		}
	} else if fn.Pkg() != v.pkg.Types {
		target = v.pkg.Imports[fn.Pkg().Path()]
	}
	if target == nil || target.Types != fn.Pkg() || target.IllTyped || len(target.Syntax) == 0 {
		reject("unsupported external call %s", fn.FullName())
	}
	if decl == nil {
		for _, file := range target.Syntax {
			for _, d := range file.Decls {
				if f, ok := d.(*ast.FuncDecl); ok && target.TypesInfo.Defs[f.Name] == fn {
					decl = f
				}
			}
		}
	}
	sig := fn.Signature()
	want := 1
	if resume != nil {
		want = len(lhs)
	}
	// With f(prefix, xs...) Go passes the slice itself, preserving its
	// offset, capacity and backing cell. Packed variadics need a new array.
	if sig.Variadic() != n.Ellipsis.IsValid() {
		reject("unsupported variadic call %s", id)
	}
	if decl == nil || decl.Body == nil || sig.Results().Len() != want || sig.Params().Len() != len(n.Args) {
		reject("unsupported callee %s", id)
	}
	cs, err := contracts(decl.Doc)
	if err != nil {
		reject("%v", err)
	}
	args := make([]value, len(n.Args))
	for i, arg := range n.Args {
		args[i] = v.expr(arg, s, nil)
	}
	local := s.clone()
	callee := &frame{params: map[string]types.Object{}, inputs: map[string]value{}, outputs: sig.Results(), clauses: cs}
	callee.subst = v.instantiate(id, sig)
	if recv := sig.Recv(); recv != nil {
		local.vars[recv] = receiver
		callee.inputs[recv.Name()] = receiver
		callee.params[recv.Name()] = recv
	}
	for i, x := range args {
		param := sig.Params().At(i)
		if _, ok := param.Type().Underlying().(*types.Interface); ok {
			if _, generic := param.Type().(*types.TypeParam); !generic {
				x = v.box(x, v.pkg.TypesInfo.TypeOf(n.Args[i]))
			}
		}
		local.vars[param] = x
		callee.params[param.Name()] = param
		callee.inputs[param.Name()] = x
	}
	parent, parentPkg := v.frame, v.pkg
	callee.pure = parent.pure || resume == nil
	callee.assignResults = len(lhs) > 0
	if n == parent.terminal && !parent.pure {
		callee.disposable = map[types.Object]bool{}
		for _, arg := range args {
			if arg.data == nil || arg.data.cell == nil {
				continue
			}
			cell := arg.data.cell
			if _, entry := parent.entry.vars[cell]; !entry && cell.Pkg() == v.pkg.Types && cell.Parent() != nil && cell.Parent() != v.pkg.Types.Scope() && scalarType(cell.Type()) {
				callee.disposable[cell] = true
			}
		}
	}
	v.frame, v.pkg = callee, target
	v.active[fn] = true
	defer func() { v.frame, v.pkg = parent, parentPkg; delete(v.active, fn) }()
	var result value
	callee.finish = func(end state, x value) {
		if resume != nil {
			caller := s.clone()
			caller.path = end.path
			for obj, y := range end.vars {
				// Include new anonymous storage reachable through receiver fields.
				if _, ok := caller.vars[obj]; ok || obj.Pkg() == nil && obj.Name() == "" {
					caller.vars[obj] = y
				}
			}
			v.frame, v.pkg = parent, parentPkg
			delete(v.active, fn)
			for i, dst := range lhs {
				y := end.vars[sig.Results().At(i)]
				if !transferable(y, sig.Results().At(i).Type(), caller) {
					reject("unsupported escaping storage")
				}
				v.write(dst, y, &caller)
			}
			resume(caller)
			v.frame, v.pkg = callee, target
			v.active[fn] = true
			return
		}
		if x.data != nil {
			reject("only scalar callee results supported")
		}
		if result.term == "" {
			result = x
			return
		}
		result = v.bind(value{term: "(ite " + end.path + " " + x.term + " " + result.term + ")", boolean: x.boolean})
	}
	v.enter(&local, false)
	if v.plan != nil && resume == nil {
		if clauses := v.plan.relations[fn]; (v.http != nil || v.plan.useRelations) && len(clauses) > 0 {
			return v.applyRelation(fn, local, clauses)
		}
		if expr := v.plan.exact[fn]; expr != nil {
			// enter has emitted obligations for every precondition on this path.
			name := v.plan.graph.byFunc[fn].Name
			if !slices.Contains(v.reused, name) {
				v.reused = append(v.reused, name)
			}
			return v.expr(expr, local, v.inputs)
		}
	}
	v.run(decl.Body.List, local, v.end)
	if resume == nil && result.term == "" {
		reject("missing return in %s", id)
	}
	return result
}

func (v *engine) assignmentCall(c *ast.CallExpr, a *ast.AssignStmt) bool {
	for _, l := range a.Lhs {
		if _, ok := l.(*ast.Ident); !ok || v.pkg.TypesInfo.TypeOf(l) != nil && types.IsInterface(v.pkg.TypesInfo.TypeOf(l)) {
			return false
		}
	}
	switch f := c.Fun.(type) {
	case *ast.Ident:
		fn, ok := v.pkg.TypesInfo.ObjectOf(f).(*types.Func)
		if !ok {
			return false
		}
		if len(a.Lhs) > 1 {
			return true
		}
		out := fn.Signature().Results()
		return fn.Pkg() == v.pkg.Types && out.Len() == 1 && referenceResult(out.At(0).Type())
	case *ast.SelectorExpr:
		sel := v.pkg.TypesInfo.Selections[f]
		return sel != nil && sel.Kind() == types.MethodVal
	}
	return false
}

// Limit returned references to slices and flat iterator records. A pointer
// into a named callee local cannot be reused across invocations.
func referenceResult(t types.Type) bool {
	switch b := t.Underlying().(type) {
	case *types.Slice:
		return scalarType(b.Elem())
	case *types.Pointer:
		st, ok := b.Elem().Underlying().(*types.Struct)
		if !ok {
			return false
		}
		for f := range st.Fields() {
			if sl, ok := f.Type().Underlying().(*types.Slice); ok && scalarType(sl.Elem()) {
				continue
			}
			if !scalarType(f.Type()) {
				return false
			}
		}
		return true
	}
	return false
}
func transferable(x value, t types.Type, s state) bool {
	if x.data == nil {
		return x.term != ""
	}
	if !referenceResult(t) || len(x.data.projection) != 0 {
		return false
	}
	if x.data.cell == nil {
		return x.data.nilFlag == "true" && x.data.elem != nil
	}
	obj, ok := s.vars[x.data.cell]
	if !ok || obj.data == nil {
		return false
	}
	if _, ok := t.Underlying().(*types.Slice); ok {
		return obj.data.array != ""
	}
	if obj.data.fields == nil {
		return false
	}
	for _, f := range obj.data.fields {
		if f.data != nil && f.data.cell != nil {
			if _, ok := s.vars[f.data.cell]; !ok {
				return false
			}
		}
	}
	return true
}

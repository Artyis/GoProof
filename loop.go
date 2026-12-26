package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	goversion "go/version"
	"strconv"
	"strings"
)

func (v *engine) invariants(n ast.Stmt) []clause {
	fs := v.pkg.Fset
	for _, file := range v.pkg.Syntax {
		if n.Pos() < file.Pos() || n.End() > file.End() {
			continue
		}
		var start token.Pos
		for _, d := range file.Decls {
			if f, ok := d.(*ast.FuncDecl); ok && f.Body != nil && f.Pos() < n.Pos() && n.End() <= f.End() {
				start = f.Body.Pos()
				break
			}
		}
		for _, g := range file.Comments {
			if g.Pos() < start {
				continue
			}
			if fs.PositionFor(g.End(), false).Line+1 != fs.PositionFor(n.Pos(), false).Line {
				continue
			}
			var out []clause
			for _, c := range g.List {
				text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
				if !strings.HasPrefix(text, "proof:") {
					continue
				}
				parts := strings.Fields(text)
				if parts[0] != "proof:invariant" {
					reject("invalid loop directive %s", text)
				}
				e, err := parser.ParseExpr(strings.TrimSpace(text[len(parts[0]):]))
				if err != nil {
					reject("invalid invariant: %v", err)
				}
				out = append(out, clause{expr: e, text: text})
			}
			return out
		}
	}
	return nil
}

type loopSpec struct {
	limit     string
	body      *ast.BlockStmt
	condition func(state) string
	post      func(*state)
	before    func(*state)
	counter   types.Object
}

func (v *engine) loop(stmt ast.Stmt, s state, next func(state)) {
	l := loopSpec{before: func(*state) {}}
	switch n := stmt.(type) {
	case *ast.ForStmt:
		l.body = n.Body
		if n.Init != nil {
			v.update(n.Init, &s)
		}
		l.condition = func(st state) string {
			if n.Cond == nil {
				return "true"
			}
			return v.expr(n.Cond, st, nil).predicate()
		}
		l.post = func(st *state) {
			if n.Post != nil {
				// Propagate small literal counters for fixed bounds. Always keep
				// the normal update and its overflow obligation.
				var counter types.Object
				var literal string
				if inc, ok := n.Post.(*ast.IncDecStmt); ok && inc.Tok == token.INC {
					if id, ok := inc.X.(*ast.Ident); ok {
						if cmp, ok := n.Cond.(*ast.BinaryExpr); ok && v.pkg.TypesInfo.Types[cmp.Y].Value != nil {
							counter = v.pkg.TypesInfo.ObjectOf(id)
							literal = st.vars[counter].term
						}
					}
				}
				v.update(n.Post, st)
				if i, e := strconv.ParseUint(literal, 10, 31); e == nil && scalarType(counter.Type()) {
					st.vars[counter] = value{term: strconv.FormatUint(i+1, 10)}
				}
			}
		}
	case *ast.RangeStmt:
		if n.Tok != token.DEFINE {
			reject("expected range with :=")
		}
		key, ok := n.Key.(*ast.Ident)
		if !ok {
			reject("expected range identifier")
		}
		seq := v.expr(n.X, s, nil)
		if seq.object().length == "" || seq.data.text {
			reject("range requires an array or slice")
		}
		l.body = n.Body
		i := types.NewVar(n.Pos(), nil, "", types.Typ[types.Int])
		l.counter = i
		l.limit = seq.data.length
		s.vars[i] = value{term: "0"}
		l.condition = func(st state) string {
			idx := st.vars[i].term
			if a, e := strconv.Atoi(idx); e == nil {
				if b, e := strconv.Atoi(seq.data.length); e == nil {
					return strconv.FormatBool(a < b)
				}
			}
			return "(< " + idx + " " + seq.data.length + ")"
		}
		l.before = func(st *state) {
			v.write(key, st.vars[i], st)
			if n.Value != nil {
				v.write(n.Value, v.read(seq, st.vars[i], *st), st)
			}
		}
		l.post = func(st *state) {
			if k, e := strconv.ParseUint(st.vars[i].term, 10, 31); e == nil {
				st.vars[i] = value{term: strconv.FormatUint(k+1, 10)}
				return
			}
			st.vars[i] = v.bind(value{term: "(+ " + st.vars[i].term + " 1)"})
		}
	}
	inv := v.invariants(stmt)
	if len(inv) == 0 && v.inferGuard {
		inv = descendingGuard(stmt)
	}
	// Go allocates distinct per-iteration locals. Avoid conflating their
	// addresses with a single go/types object across loop iterations.
	ast.Inspect(stmt, func(node ast.Node) bool {
		// Snapshot only read-only scalar captures at the end of a Go 1.22+
		// iteration. Earlier defers may observe a later write to their cell.
		if d, ok := node.(*ast.DeferStmt); ok {
			ast.Inspect(d.Call, func(ref ast.Node) bool {
				id, ok := ref.(*ast.Ident)
				if !ok {
					return true
				}
				obj, ok := v.pkg.TypesInfo.Uses[id].(*types.Var)
				if ok && !obj.IsField() && obj.Pos() >= stmt.Pos() && obj.Pos() < d.Pos() {
					if len(inv) > 0 || !v.finalCapture(l.body, d, obj) {
						reject("defer captures loop variable %s", id.Name)
					}
					if v.captures == nil {
						v.captures = map[*ast.DeferStmt][]types.Object{}
					}
					v.captures[d] = append(v.captures[d], obj)
				}
				return true
			})
		}
		if a, ok := node.(*ast.SliceExpr); ok {
			r, header := stmt.(*ast.RangeStmt)
			// The range operand is evaluated once, before the first iteration.
			if _, array := v.pkg.TypesInfo.TypeOf(a.X).Underlying().(*types.Array); array && !(header && ast.Unparen(r.X) == a) {
				reject("array view in loop unsupported")
			}
		}
		if a, ok := node.(*ast.UnaryExpr); ok && a.Op == token.AND {
			reject("address in loop unsupported")
		}
		return true
	})
	if len(inv) == 0 {
		// Check that no execution can enter one more iteration at the cutoff.
		limit := 16
		if v.plan != nil && v.plan.unroll > 0 {
			limit = v.plan.unroll
		}
		var unfold func(state, int)
		unfold = func(st state, depth int) {
			cond := l.condition(st)
			if cond == "false" {
				next(st)
				return
			}
			if cond != "true" {
				exit := st.clone()
				exit.path = v.guard(st.path, "(not "+cond+")")
				next(exit)
				st.path = v.guard(st.path, cond)
			}
			if depth == limit {
				v.checks = append(v.checks, check{st.path, fmt.Sprintf("unsupported loop beyond %d iterations without invariant", limit), true})
				return
			}
			l.before(&st)
			v.run(l.body.List, st, func(end state) { l.post(&end); unfold(end, depth+1) })
		}
		unfold(s, 0)
		return
	}
	if v.finish != nil {
		reject("inductive loop inside callee unsupported")
	}
	// Lookup at the header excludes variables declared inside the body.
	scope := v.pkg.TypesInfo.Scopes[stmt]
	if scope == nil {
		reject("missing loop scope")
	}
	checkInv := func(st *state, phase string) {
		env := map[string]value{}
		for obj, x := range st.vars {
			if obj.Name() == "" {
				continue
			}
			if _, visible := scope.LookupParent(obj.Name(), l.body.Lbrace); visible == obj {
				env[obj.Name()] = x
			}
		}
		if r, ok := stmt.(*ast.RangeStmt); ok {
			env[r.Key.(*ast.Ident).Name] = st.vars[l.counter]
		}
		for _, c := range inv {
			pred := v.expr(c.expr, *st, env).predicate()
			if phase != "assume" {
				v.fail(st.path, "(not "+pred+")", phase+" "+c.text)
			}
			st.path = v.guard(st.path, pred)
		}
	}
	checkInv(&s, "entry")
	step := func(st state, phase string) {
		cond := l.condition(st)
		exit := st.clone()
		exit.path = v.guard(st.path, "(not "+cond+")")
		next(exit)
		st.path = v.guard(st.path, cond)
		l.before(&st)
		v.run(l.body.List, st, func(end state) { l.post(&end); checkInv(&end, phase) })
	}
	// Retain concrete witnesses for entry and the first step. An arbitrary
	// induction state need not be reachable and cannot supply a counterexample.
	step(s.clone(), "first step")
	prior := v.abstract
	v.abstract = true
	defer func() { v.abstract = prior }()
	head := s.clone()
	modified := map[types.Object]bool{}
	mark := func(lhs ast.Expr) {
		id, ok := ast.Unparen(lhs).(*ast.Ident)
		if !ok {
			reject("induction requires direct variable updates")
		}
		obj := v.pkg.TypesInfo.ObjectOf(id)
		if _, ok := head.vars[obj]; ok {
			modified[obj] = true
		}
	}
	visit := func(node ast.Node) bool {
		switch a := node.(type) {
		case *ast.AssignStmt:
			// Induction havocs scalar destinations only, not a callee's heap.
			if len(a.Rhs) == 1 {
				if c, ok := ast.Unparen(a.Rhs[0]).(*ast.CallExpr); ok && (v.builtinName(c) == "copy" || v.assignmentCall(c, a)) {
					reject("effectful assignment in inductive loop unsupported")
				}
			}
			for _, target := range a.Lhs {
				mark(target)
			}
		case *ast.IncDecStmt:
			mark(a.X)
		case *ast.ExprStmt, *ast.DeferStmt:
			reject("procedure in inductive loop unsupported")
		}
		return true
	}
	ast.Inspect(l.body, visit)
	if n, ok := stmt.(*ast.ForStmt); ok && n.Post != nil {
		ast.Inspect(n.Post, visit)
	}
	for o := range modified {
		if x := head.vars[o]; x.data != nil {
			reject("induction requires scalar updates")
		}
		head.vars[o] = v.scalar(o.Type(), "")
	}
	if l.counter != nil {
		index := v.scalar(types.Typ[types.Int], "")
		head.vars[l.counter] = index
		head.path = v.guard(head.path, "(<= 0 "+index.term+" "+l.limit+")")
	}
	checkInv(&head, "assume")
	step(head, "induction")
}

// A descending index used by a loop guard must stay inside the byte slice.
// The candidate is checked on entry and every symbolic step as usual.
func descendingGuard(n ast.Stmt) []clause {
	loop, ok := n.(*ast.ForStmt)
	if !ok || loop.Cond == nil || len(loop.Body.List) != 1 {
		return nil
	}
	step, ok := loop.Body.List[0].(*ast.IncDecStmt)
	if !ok || step.Tok != token.DEC {
		return nil
	}
	id, ok := step.X.(*ast.Ident)
	if !ok {
		return nil
	}
	var inv []clause
	ast.Inspect(loop.Cond, func(node ast.Node) bool {
		idx, ok := node.(*ast.IndexExpr)
		if !ok {
			return true
		}
		base, ok := idx.X.(*ast.Ident)
		if !ok {
			return true
		}
		key, ok := idx.Index.(*ast.Ident)
		if !ok || key.Name != id.Name {
			return true
		}
		text := "0 <= " + id.Name + " && " + id.Name + " < len(" + base.Name + ")"
		if e, err := parser.ParseExpr(text); err == nil {
			inv = append(inv, clause{expr: e, text: "inferred " + text})
		}
		return true
	})
	return inv
}

func (v *engine) finalCapture(body *ast.BlockStmt, d *ast.DeferStmt, obj types.Object) bool {
	if len(body.List) == 0 || body.List[len(body.List)-1] != d || !scalarType(obj.Type()) {
		return false
	}
	lit, ok := d.Call.Fun.(*ast.FuncLit)
	if !ok {
		return false
	}
	for _, stmt := range lit.Body.List {
		a, ok := stmt.(*ast.AssignStmt)
		if !ok {
			return false
		}
		for _, lhs := range a.Lhs {
			id, ok := ast.Unparen(lhs).(*ast.Ident)
			if !ok || v.pkg.TypesInfo.ObjectOf(id) == obj {
				return false
			}
		}
	}
	for file, ver := range v.pkg.TypesInfo.FileVersions {
		if file.Pos() <= d.Pos() && d.End() <= file.End() {
			return goversion.Compare(ver, "go1.22") >= 0
		}
	}
	return false
}

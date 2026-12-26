package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"math/big"
	"os"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

type unsupported string
type invalidPredicate string

func reject(format string, args ...any) { panic(unsupported(fmt.Sprintf(format, args...))) }

type value struct {
	term    string
	boolean bool
	data    *aggregate
}
type state struct {
	path string
	vars map[types.Object]value
}

func (s state) clone() state { return state{s.path, maps.Clone(s.vars)} }

type check struct {
	condition, reason string
	uncertain         bool
}
type frame struct {
	assignResults bool
	deferred      []deferredCall
	captures      map[*ast.DeferStmt][]types.Object
	terminal      *ast.CallExpr
	disposable    map[types.Object]bool
	subst         map[*types.TypeParam]types.Type
	pure          bool
	params        map[string]types.Object
	inputs        map[string]value
	entry         state
	outputs       *types.Tuple
	clauses       []clause
	finish        func(state, value)
}
type engine struct {
	usedRelation    bool
	http            *httpState
	plan            *proofPlan
	reused          []string
	recoveryDepth   int
	heap            heap
	floatArithmetic bool
	inferGuard      bool
	observe         func(types.Object, bool, string)
	trace           []string
	traces          map[int][]string
	*frame
	pkg         *packages.Package
	script      strings.Builder
	checks      []check
	witnesses   map[string]value
	reads       []observation
	active      map[*types.Func]bool
	references  int
	sliceBases  map[types.Object]string
	intMemory   string
	sharedWrite bool
	abstract    bool
	seq, steps  int
}

func (v *engine) bind(x value) value {
	id := fmt.Sprintf("v%d", v.seq)
	v.seq++
	sort := "Int"
	if x.boolean {
		sort = "Bool"
	}
	// Fresh constants keep shared subexpressions small, including after assignments.
	fmt.Fprintf(&v.script, "(declare-const %s %s)\n", id, sort)
	if x.term != "" {
		fmt.Fprintf(&v.script, "(assert (= %s %s))\n", id, x.term)
	}
	return value{term: id, boolean: x.boolean}
}
func integerBounds(pkg *packages.Package, t types.Type) (*big.Int, *big.Int) {
	b, ok := t.Underlying().(*types.Basic)
	if !ok || b.Info()&types.IsInteger == 0 || b.Info()&types.IsUntyped != 0 {
		reject("unsupported type %s", t)
	}
	bits := uint(pkg.TypesSizes.Sizeof(b) * 8)
	lo := new(big.Int)
	if b.Info()&types.IsUnsigned == 0 {
		bits--
		lo.Neg(new(big.Int).Lsh(big.NewInt(1), bits))
	}
	hi := new(big.Int).Lsh(big.NewInt(1), bits)
	hi.Sub(hi, big.NewInt(1))
	return lo, hi
}
func (v *engine) bounds(t types.Type, x string) string {
	lo, hi := integerBounds(v.pkg, v.concrete(t))
	return fmt.Sprintf("(and (<= %s %s) (<= %s %s))", numeral(lo.String()), x, x, hi)
}
func numeral(s string) string {
	if strings.HasPrefix(s, "-") {
		return "(- " + s[1:] + ")"
	}
	return s
}
func (v *engine) fail(path, cond, why string) {
	if len(v.trace) > 0 {
		if v.traces == nil {
			v.traces = make(map[int][]string)
		}
		v.traces[len(v.checks)] = v.trace
	}
	if v.abstract {
		why = "inconclusive induction: " + why
	}
	uncertain := v.abstract || v.usedRelation || v.sharedWrite
	if v.sharedWrite {
		why = "possible slice overlap: " + why
	}
	if v.http != nil && v.http.approx {
		uncertain = true
		why = "inconclusive HTTP request abstraction: " + why
	}
	// Explicit panic is handled by unwind. For implicit runtime panics we
	// cannot use the normal return path as evidence of a failed contract.
	if v.recoveryDepth > 0 && (strings.HasSuffix(why, " division by zero") || why == "failed type assertion" || why == "nil pointer dereference" || why == "index out of bounds" || why == "invalid slice size" || why == "slice bounds out of range" || why == "assignment to entry in nil map") {
		uncertain = true
		why = "implicit panic under recover: " + why
	}
	v.checks = append(v.checks, check{"(and " + path + " " + cond + ")", why, uncertain})
}
func verify(pkg *packages.Package, f *ast.FuncDecl, name string, cs []clause, solver string, timeout time.Duration) (r result) {
	return verifyCached(pkg, f, name, cs, solver, timeout, nil)
}
func verifyCached(pkg *packages.Package, f *ast.FuncDecl, name string, cs []clause, solver string, timeout time.Duration, c *cache) (r result) {
	return verifyMode(pkg, f, name, cs, solver, timeout, c, "", false)
}
func verifyMode(pkg *packages.Package, f *ast.FuncDecl, name string, cs []clause, solver string, timeout time.Duration, c *cache, cross string, inferGuard bool, plans ...*proofPlan) (r result) {
	r = result{Function: name, Status: "UNKNOWN"}
	defer recoverUnsupported(&r)
	if f.Type.TypeParams != nil || f.Body == nil || f.Name.Name == "_" {
		reject("expected a non-generic function with a body")
	}
	sig := pkg.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	v := engine{inferGuard: inferGuard, pkg: pkg, frame: &frame{params: map[string]types.Object{}, inputs: map[string]value{}, outputs: sig.Results(), clauses: cs}, witnesses: map[string]value{}, active: map[*types.Func]bool{pkg.TypesInfo.Defs[f.Name].(*types.Func): true}}
	if len(plans) > 0 {
		v.plan = plans[0]
	}
	s := state{"true", map[types.Object]value{}}
	if sig.RecvTypeParams().Len() != 0 {
		reject("generic receiver")
	}
	if v.plan != nil && v.plan.http {
		if v.concurrent(f) {
			reject("concurrent HTTP handler")
		}
		v.initHTTP(sig, &s)
	}
	if recv := sig.Recv(); recv != nil {
		used := false
		ast.Inspect(f.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && pkg.TypesInfo.Uses[id] == recv {
				used = true
			}
			return !used
		})
		if v.http == nil || used {
			if recv.Name() == "" || recv.Name() == "_" {
				reject("expected named receiver")
			}
			var x value
			if v.http != nil && v.plan.projectReceiver {
				x = v.entryReceiver(f, recv, &s)
			} else {
				x = v.fresh(recv.Type(), recv.Name(), &s)
			}
			v.params[recv.Name()] = recv
			v.inputs[recv.Name()] = x
			s.vars[recv] = x
			if v.http != nil && x.data != nil && x.data.nilFlag != "" {
				fmt.Fprintf(&v.script, "(assert (not %s))\n", x.data.nilFlag)
			}
		}
	}
	for p := range sig.Params().Variables() {
		if v.http != nil {
			continue
		}
		if p.Name() == "" || p.Name() == "_" {
			reject("parameters must be named")
		}
		x := v.fresh(p.Type(), p.Name(), &s)
		v.params[p.Name()] = p
		v.inputs[p.Name()] = x
		// Prefer inputs whose individual magnitudes fit in half a word.
		// Their product can overflow even when a subsequent division fits.
		if v.plan != nil && v.plan.overflowOnly && !x.boolean && x.data == nil {
			bits := pkg.TypesSizes.Sizeof(p.Type()) * 4
			limit := new(big.Int).Lsh(big.NewInt(1), uint(bits))
			if v.plan.unroll > 16 {
				// Keep deeper witnesses small enough for concrete replay.
				limit.SetInt64(int64(v.plan.unroll) + 1)
			}
			fmt.Fprintf(&v.script, "(assert (< (abs %s) %s))\n", x.integer(), limit)
		}
		s.vars[p] = x
	}
	v.globals(f, &s)
	v.enter(&s, true)
	if v.concurrent(f) {
		v.explore(f, s, timeout)
	} else if v.plan != nil && v.plan.overflowOnly && v.plan.probeFirstLoop {
		// A later unsupported statement cannot invalidate an earlier
		// overflow. Never use a prefix to establish safety.
		end := 0
		for i, stmt := range f.Body.List {
			switch stmt.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				end = i + 1
			}
			if end > 0 {
				break
			}
		}
		if end == 0 {
			reject("no loop prefix")
		}
		v.run(f.Body.List[:end], s, func(state) {})
	} else {
		v.run(f.Body.List, s, v.end)
	}
	if len(v.checks) == 0 {
		reject("no properties to check")
	}
	if v.http != nil && v.http.drained {
		r.Auto = &automaticReport{Scope: "http-query-20-bytes-standard-body-discard"}
	}
	if v.http != nil && v.http.reader {
		if v.http.drained {
			reject("combined body and reader models unsupported")
		}
		r.Auto = &automaticReport{Scope: "http-query-20-bytes-bounded-reader"}
	}
	r.Reused = v.reused
	var path string
	if c != nil {
		path = v.cachePath(c, name)
		if hit, ok := cached(path, name); ok {
			return hit
		}
	}
	r.Status, r.Reason, r.Inputs = v.solve(solver, timeout)
	v.cross(cross, timeout, r.Status)
	if r.Status == "FAILED" {
		r.Trace = v.trace
	}
	if path != "" && r.Status != "UNKNOWN" {
		if err := writeJSON(path, record{r, checksum(path, r)}); err != nil {
			fmt.Fprintln(os.Stderr, "cache:", err)
		}
	}
	return r
}
func isBool(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsBoolean != 0
}
func (x value) predicate() string {
	if !x.boolean {
		reject("expected boolean expression")
	}
	return x.term
}

// Preserve unsupported Go constructs as inconclusive. An ill-typed
// specification is a configuration error even in baseline mode.
func (v *engine) contractPredicate(c clause, s state, env map[string]value) string {
	defer func() {
		if p := recover(); p != nil {
			if msg, ok := p.(unsupported); ok {
				switch msg {
				case "expected boolean expression", "integer expected", "incompatible operands", "integer operands expected", "invalid aggregate operator":
					panic(invalidPredicate(string(msg)))
				}
				if strings.HasPrefix(string(msg), "unknown or unsupported variable ") {
					panic(invalidPredicate(string(msg)))
				}
			}
			panic(p)
		}
	}()
	return v.expr(c.expr, s, env).predicate()
}

func (v *engine) enter(s *state, root bool) {
	for o := range v.outputs.Variables() {
		s.vars[o] = v.zero(o.Type())
	}
	v.entry = s.clone()
	valid := "true"
	for _, c := range v.clauses {
		if !c.requires {
			continue
		}
		before := len(v.checks)
		pred := v.contractPredicate(c, *s, v.inputs)
		if root {
			// Keep undefined preconditions visible even if a later assumption
			// would exclude the offending input.
			for i := before; i < len(v.checks); i++ {
				c := &v.checks[i]
				c.uncertain = true
				c.reason = "undefined precondition: " + c.reason
				valid = v.guard(valid, "(not "+c.condition+")")
			}
			fmt.Fprintf(&v.script, "(assert (=> %s %s))\n", valid, pred)
		} else {
			v.fail(s.path, "(not "+pred+")", "callee "+c.text)
		}
	}
}
func (v *engine) end(s state) {
	if v.outputs.Len() != 0 {
		reject("path without return")
	}
	v.returned(nil, s)
}
func (v *engine) returned(results []ast.Expr, s state) {
	if len(v.deferred) > 0 {
		v.unwind(results, s, false)
		return
	}
	v.postconditions(results, s)
}
func (v *engine) postconditions(results []ast.Expr, s state) {
	if v.http != nil && v.finish == nil && !v.plan.httpPrefix {
		// On normal return net/http supplies 200 unless a final header was sent.
		status := s.vars[v.http.status].integer()
		v.fail(s.path, "(not (<= 100 "+status+" 999))", "invalid final HTTP status")
	}
	env := maps.Clone(v.inputs)
	var returned []value
	var x value
	if len(results) > 0 && len(results) != v.outputs.Len() {
		reject("multi-value expression")
	}
	for i := 0; i < v.outputs.Len(); i++ {
		o := v.outputs.At(i)
		name := o.Name()
		if name == "" && v.outputs.Len() == 1 {
			name = "result"
		}
		if v.assignResults && (name == "" || name == "_") {
			name = fmt.Sprintf("$%d", i)
		}
		if name == "" || name == "_" {
			reject("name each return value")
		}
		if _, exists := env[name]; exists {
			reject("ambiguous result name %s", name)
		}
		x = s.vars[o]
		if len(results) > 0 {
			// A final scalar call may mutate local cells that are dead on
			// return. No other operand, defer or caller can observe them.
			if v.finish == nil && v.outputs.Len() == 1 && len(v.deferred) == 0 && v.observe == nil && v.http == nil {
				e := ast.Unparen(results[i])
				if b, ok := e.(*ast.BinaryExpr); ok && v.pkg.TypesInfo.Types[b.Y].Value != nil {
					e = ast.Unparen(b.X)
				}
				v.terminal, _ = e.(*ast.CallExpr)
			}
			if c, ok := ast.Unparen(results[i]).(*ast.CallExpr); ok && len(results) == 1 && v.builtinName(c) == "copy" {
				x = v.copySlice(c, &s)
			} else {
				x = v.expr(results[i], s, nil)
			}
			v.terminal = nil
			if types.IsInterface(v.concrete(o.Type())) {
				x = v.box(x, v.pkg.TypesInfo.TypeOf(results[i]))
			}
		}
		env[name] = x
		if v.assignResults {
			returned = append(returned, x)
		}
	}
	for _, c := range v.clauses {
		if !c.requires {
			if c.text == "proof:concurrent" {
				continue
			}
			scope := env
			if strings.HasPrefix(c.text, "proof:invariant") || strings.HasPrefix(c.text, "proof:transition") {
				scope = maps.Clone(env)
				for name, obj := range v.params {
					scope[name] = s.vars[obj]
				}
			}
			post := v.contractPredicate(c, s, scope)
			v.fail(s.path, "(not "+post+")", c.text)
		}
	}
	if v.finish != nil {
		for i, y := range returned {
			s.vars[v.outputs.At(i)] = y
		}
		v.finish(s, x)
	}
}

func prepend(list, tail []ast.Stmt) []ast.Stmt { return append(append([]ast.Stmt{}, list...), tail...) }

func (v *engine) run(stmts []ast.Stmt, s state, done func(state)) {
	for len(stmts) > 0 {
		v.steps++
		if v.steps > 4096 {
			reject("path budget exceeded")
		}
		stmt := stmts[0]
		stmts = stmts[1:]
		switch n := stmt.(type) {
		case *ast.ReturnStmt:
			v.returned(n.Results, s)
			return
		case *ast.AssignStmt, *ast.IncDecStmt, *ast.DeclStmt:
			if a, ok := stmt.(*ast.AssignStmt); ok && v.http != nil && v.httpDrain(a, stmts, s) {
				stmts = stmts[1:]
				continue
			}
			if a, ok := stmt.(*ast.AssignStmt); ok && v.http == nil && v.observe == nil && len(a.Rhs) == 1 && (a.Tok == token.ASSIGN || a.Tok == token.DEFINE) {
				if call, ok := ast.Unparen(a.Rhs[0]).(*ast.CallExpr); ok && v.assignmentCall(call, a) {
					v.inlineAssign(call, s, func(next state) { v.run(stmts, next, done) }, a.Lhs)
					return
				}
			}
			v.update(stmt, &s)
		case *ast.DeferStmt:
			lit, ok := n.Call.Fun.(*ast.FuncLit)
			if !ok || len(n.Call.Args) != 0 || lit.Type.Results != nil || lit.Type.Params.NumFields() != 0 || v.finish != nil {
				reject("expected inline defer func() without arguments")
			}
			prior := v.recoveryDepth
			ast.Inspect(lit.Body, func(node ast.Node) bool {
				if call, ok := node.(*ast.CallExpr); ok && v.builtinName(call) == "recover" {
					v.recoveryDepth++
				}
				return true
			})
			old := v.deferred
			d := deferredCall{body: lit.Body}
			for _, obj := range v.captures[n] {
				if d.saved == nil {
					d.saved = map[types.Object]value{}
				}
				d.saved[obj] = s.vars[obj]
			}
			v.deferred = append(old, d)
			v.run(stmts, s, done)
			v.deferred = old
			v.recoveryDepth = prior
			return
		case *ast.ExprStmt:
			call, ok := n.X.(*ast.CallExpr)
			if !ok {
				reject("unsupported expression statement")
			}
			if v.http != nil && v.httpResponse(call, &s) {
				continue
			}
			if v.builtinName(call) == "panic" {
				if v.finish != nil {
					reject("panic across calls")
				}
				v.expr(call.Args[0], s, nil)
				v.unwind(nil, s, true)
				return
			}
			if v.builtinName(call) == "copy" {
				v.copySlice(call, &s)
				continue
			}
			if v.builtinName(call) == "delete" {
				v.putMap(v.expr(call.Args[0], s, nil), v.expr(call.Args[1], s, nil), value{}, &s, true)
				continue
			}
			v.inline(call, s, func(next state) { v.run(stmts, next, done) })
			return
		case *ast.SwitchStmt:
			v.runSwitch(n, s, stmts, done)
			return
		case *ast.IfStmt:
			if n.Init != nil {
				v.update(n.Init, &s)
			}
			cond := v.expr(n.Cond, s, nil).predicate()
			yes := s.clone()
			yes.path = v.guard(s.path, cond)
			v.run(prepend(n.Body.List, stmts), yes, done)
			s.path = v.guard(s.path, "(not "+cond+")")
			if n.Else != nil {
				stmts = append([]ast.Stmt{n.Else}, stmts...)
			}
		case *ast.ForStmt, *ast.RangeStmt:
			v.loop(n, s, func(next state) { v.run(stmts, next, done) })
			return
		case *ast.BlockStmt:
			stmts = prepend(n.List, stmts)
		case *ast.EmptyStmt:
		default:
			reject("unsupported statement %T", n)
		}
	}
	done(s)
}
func (v *engine) guard(path, cond string) string {
	return v.bind(value{term: "(and " + path + " " + cond + ")", boolean: true}).term
}

func recoverUnsupported(r *result) {

	if p := recover(); p != nil {
		if err, ok := p.(invalidPredicate); ok {
			r.Status = "UNKNOWN"
			r.Reason = string(err)
			r.invalidContract = true
			return
		}
		if msg, ok := p.(unsupported); ok {
			r.Status = "UNKNOWN"
			r.Reason = string(msg)
		} else {
			panic(p)
		}
	}
}

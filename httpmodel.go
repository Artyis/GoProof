package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"

	"golang.org/x/tools/go/packages"
)

func httpHandler(p *packages.Package, f *ast.FuncDecl) bool {
	if f.Body == nil || f.Name.Name == "_" {
		return false
	}
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	return sig.Params().Len() == 2 && sig.Results().Len() == 0 && types.TypeString(sig.Params().At(0).Type(), nil) == "net/http.ResponseWriter" && types.TypeString(sig.Params().At(1).Type(), nil) == "*net/http.Request"
}

// A failure before an unsupported dependency remains a real witness.
// Never promote a successful fragment to a proof of the whole function.
func (o options) verifyHTTP(p *packages.Package, f *ast.FuncDecl, name string) result {
	plan := o.httpPlan()
	run := func(decl *ast.FuncDecl) result {
		r := verifyMode(p, decl, name, nil, o.solver, o.timeout, nil, o.cross, false, plan)
		if r.Status != "VERIFIED" && len(plan.relations) > 0 {
			// A weak postcondition cannot witness a concrete failure. Re-evaluate the implementation.
			concrete := *plan
			concrete.relations = nil
			r = verifyMode(p, decl, name, nil, o.solver, o.timeout, nil, o.cross, false, &concrete)
		}
		if r.Auto == nil {
			r.Auto = &automaticReport{Scope: "http-query-20-bytes"}
		}
		return r
	}
	full := run(f)
	if full.Status != "UNKNOWN" {
		return full
	}
	plan.projectReceiver = true
	if f.Recv != nil {
		projected := run(f)
		if projected.Status != "UNKNOWN" {
			return projected
		}
	}
	if key := o.nilEntry(p, f); key != "" {
		return result{Function: name, Status: "FAILED", Reason: "unconditional dereference through nil receiver field " + key, Inputs: map[string]string{"receiver": "zero fields", key: "nil"}, Auto: &automaticReport{Scope: "http-entry-nil"}}
	}
	full.Handoff = forwardingEvidence(p, f, name)
	full.Conditions = o.httpConditions(p, f, name)
	proof := partialResponses(p, o.plan, f)
	// Retry only intact entry statements. An artificial early return would
	// run deferred calls at the wrong time, so never cut after a defer.
	prefix, body := *f, *f.Body
	prefix.Body = &body
	plan.httpPrefix = true
prefixLoop:
	for i, stmt := range f.Body.List {
		if i == len(f.Body.List)-1 || i >= 12 || hasDefer(stmt) {
			break
		}
		body.List = f.Body.List[:i+1]
		r := run(&prefix)
		switch r.Status {
		case "FAILED":
			r.Auto.Scope = "http-entry-20-bytes"
			return r
		case "VERIFIED":
			proof.PrefixLine = p.Fset.PositionFor(stmt.End(), false).Line
		case "UNKNOWN":
			if r.Reason != "no properties to check" {
				break prefixLoop
			}
		}
	}
	if proof.PrefixLine != 0 || len(proof.Responses) != 0 {
		full.Status = "PARTIAL"
		full.Auto.Scope = "http-partial"
	}
	if full.Status == "PARTIAL" || len(proof.Boundaries) > 0 {
		full.Partial = &proof
	}
	return full
}

func hasDefer(stmt ast.Stmt) bool {
	found := false
	ast.Inspect(stmt, func(n ast.Node) bool {
		if _, ok := n.(*ast.DeferStmt); ok {
			found = true
		}
		return !found
	})
	return found
}
func ignoredError(n *ast.AssignStmt) bool {
	if len(n.Lhs) != 2 || len(n.Rhs) != 1 {
		return false
	}
	id, ok := n.Lhs[1].(*ast.Ident)
	return ok && id.Name == "_"
}

type httpState struct {
	reader            bool
	drained           bool
	approx            bool
	sentinels         map[*types.Var]value
	writer, request   *aggregate
	query             map[string]value
	committed, status types.Object
}

func (v *engine) initHTTP(sig *types.Signature, s *state) {
	h := &httpState{
		writer:    &aggregate{boxed: true, opaqueInterface: true, nilFlag: "false"},
		request:   &aggregate{nilFlag: "false"},
		query:     map[string]value{},
		status:    types.NewVar(token.NoPos, nil, "", types.Typ[types.Int]),
		committed: types.NewVar(token.NoPos, nil, "", types.Typ[types.Bool]),
	}
	v.http = h
	s.vars[h.status] = value{term: "200"}
	s.vars[h.committed] = value{boolean: true, term: "false"}
	s.vars[sig.Params().At(0)] = value{data: h.writer}
	s.vars[sig.Params().At(1)] = value{data: h.request}
	h.request.cell = types.NewVar(token.NoPos, nil, "", sig.Params().At(1).Type())
	s.vars[h.request.cell] = value{data: &aggregate{fields: map[string]value{"Method": v.stringValue("request.Method", nil), "ContentLength": v.fresh(types.Typ[types.Int64], "request.ContentLength", s)}}}
}

func (v *engine) httpQuery(n *ast.CallExpr, s state) (value, bool) {
	get, ok := n.Fun.(*ast.SelectorExpr)
	if !ok || get.Sel.Name != "Get" || len(n.Args) != 1 {
		return value{}, false
	}
	call, ok := get.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return value{}, false
	}
	q, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || q.Sel.Name != "Query" {
		return value{}, false
	}
	u, ok := q.X.(*ast.SelectorExpr)
	if !ok || u.Sel.Name != "URL" || v.expr(u.X, s, nil).data != v.http.request {
		return value{}, false
	}
	key := v.expr(n.Args[0], s, nil).object().literal
	if key == nil {
		reject("expected constant query key")
	}
	if x, ok := v.http.query[*key]; ok {
		return x, true
	}
	x := v.stringValue("query("+strconv.Quote(*key)+")", nil)
	fmt.Fprintf(&v.script, "(assert (<= %s 20))\n", x.data.length)
	v.http.query[*key] = x
	return x, true
}

func (v *engine) httpResponse(n *ast.CallExpr, s *state) bool {
	var writer, code ast.Expr
	if v.encodeJSON(n, s) {
		return true
	}
	if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Set" && len(n.Args) == 2 {
		if header, ok := sel.X.(*ast.CallExpr); ok && len(header.Args) == 0 {
			if h, ok := header.Fun.(*ast.SelectorExpr); ok && h.Sel.Name == "Header" && v.expr(h.X, *s, nil).data == v.http.writer {
				if v.pure {
					reject("header side effect")
				}
				for _, arg := range n.Args {
					v.expr(arg, *s, nil)
				}
				return true
			}
		}
	}
	switch v.callName(n) {
	case "log/slog.Error":
		// Logging may run a user callback. Only an unreachable call is safe.
		v.fail(s.path, "true", "unmodelled logging callback")
		v.checks[len(v.checks)-1].uncertain = true
		return true
	case "net/http.NotFound":
		if v.pure || len(n.Args) != 2 || v.expr(n.Args[0], *s, nil).data != v.http.writer || v.expr(n.Args[1], *s, nil).data != v.http.request {
			reject("unknown NotFound arguments")
		}
		v.fail(s.path, s.vars[v.http.committed].predicate(), v.location(n)+" repeated final HTTP response")
		s.vars[v.http.committed] = value{term: "true", boolean: true}
		s.vars[v.http.status] = value{term: "404"}
		return true
	case "net/http.Error":
		if len(n.Args) != 3 {
			return false
		}
		writer, code = n.Args[0], n.Args[2]
		v.expr(n.Args[1], *s, nil)
	case "net/http.Redirect":
		if len(n.Args) != 4 {
			return false
		}
		writer, code = n.Args[0], n.Args[3]
		if v.expr(n.Args[1], *s, nil).data != v.http.request {
			reject("unknown redirect request")
		}
		v.expr(n.Args[2], *s, nil)
	default:
		sel, ok := n.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "WriteHeader" || len(n.Args) != 1 {
			return false
		}
		writer, code = sel.X, n.Args[0]
	}
	if v.pure {
		reject("response side effect in expression call")
	}
	if v.expr(writer, *s, nil).data != v.http.writer {
		reject("unknown response writer")
	}
	status := v.expr(code, *s, nil).integer()
	v.fail(s.path, "(not (<= 100 "+status+" 999))", v.location(n)+" invalid HTTP status")
	if v.callName(n) != "" {
		// Helpers may implicitly commit via a subsequent body write.
		v.fail(s.path, "(< "+status+" 200)", "informational response via HTTP helper")
		v.checks[len(v.checks)-1].uncertain = true
	}
	prev := s.vars[v.http.committed].predicate()
	v.fail(s.path, prev, v.location(n)+" repeated final HTTP response")
	final := v.bind(value{boolean: true, term: "(or (= " + status + " 101) (>= " + status + " 200))"})
	s.vars[v.http.committed] = final
	s.vars[v.http.status] = v.bind(value{term: "(ite " + final.term + " " + status + " 200)"})
	return true
}

// An entry fragment may use a few simple fields of a large receiver. Keep
// only direct selections, never manufacture a zero value for missing state.
// Direct struct pointers expose scalar fields. Other references are nil-only.
func (v *engine) entryReceiver(f *ast.FuncDecl, recv *types.Var, s *state) value {
	info := v.pkg.TypesInfo
	fields := map[string]value{}
	nilTests := map[ast.Expr]bool{}
	allowed := map[*ast.Ident]bool{}
	ast.Inspect(f.Body, func(n ast.Node) bool {
		switch e := n.(type) {
		case *ast.BinaryExpr:
			if e.Op == token.EQL || e.Op == token.NEQ {
				if info.Types[e.X].IsNil() {
					nilTests[ast.Unparen(e.Y)] = true
				}
				if info.Types[e.Y].IsNil() {
					nilTests[ast.Unparen(e.X)] = true
				}
			}
		case *ast.SelectorExpr:
			id, ok := ast.Unparen(e.X).(*ast.Ident)
			if !ok || info.Uses[id] != recv {
				return true
			}
			sel := info.Selections[e]
			if sel == nil || sel.Kind() != types.FieldVal || len(sel.Index()) != 1 {
				reject("non-direct receiver selection")
			}
			allowed[id] = true
			key := e.Sel.Name
			name := recv.Name() + "." + key
			typ := sel.Type()
			if b, ok := typ.Underlying().(*types.Basic); ok && b.Info()&(types.IsString|types.IsBoolean|types.IsInteger) != 0 {
				if _, ok := fields[key]; !ok {
					fields[key] = v.fresh(typ, name, s)
				}
			} else {
				if ptr, ok := typ.(*types.Pointer); ok {
					if st, ok := ptr.Elem().Underlying().(*types.Struct); ok {
						if _, exists := fields[key]; !exists {
							fields[key] = v.projectPointer(ptr, st, name, s)
						}
						return true
					}
				}
				if !nilTests[e] {
					reject("receiver field requires a dependency model")
				}
				if _, ok := fields[key]; !ok {
					fields[key] = value{data: &aggregate{boxed: true, opaqueInterface: true, nilFlag: v.scalar(types.Typ[types.Bool], "nil("+name+")").term}}
				}
			}
		case *ast.Ident:
			if info.Uses[e] == recv && !allowed[e] {
				reject("whole receiver required")
			}
		}
		return true
	})
	obj := value{data: &aggregate{fields: fields}}
	if ptr, ok := recv.Type().Underlying().(*types.Pointer); ok {
		cell := types.NewVar(token.NoPos, nil, "", ptr.Elem())
		s.vars[cell] = obj
		v.references++
		return value{data: &aggregate{cell: cell, nilFlag: "false", elem: ptr.Elem()}}
	}
	return obj
}

// Unknown fields are absent. An attempt to access one rejects the proof.
// Alias-sensitive writes are disabled on projected pointers.
func (v *engine) projectPointer(ptr *types.Pointer, st *types.Struct, name string, s *state) value {
	cell := types.NewVar(token.NoPos, nil, "", ptr.Elem())
	fields := map[string]value{}
	for f := range st.Fields() {
		if f.Embedded() || f.Name() == "_" {
			continue
		}
		if scalarType(f.Type()) {
			fields[f.Name()] = v.fresh(f.Type(), name+"."+f.Name(), s)
		}
	}
	s.vars[cell] = value{data: &aggregate{fields: fields}}
	v.references++
	v.heap.uncertain = true
	return value{data: &aggregate{projected: true, cell: cell, elem: ptr.Elem(), nilFlag: v.scalar(types.Typ[types.Bool], "nil("+name+")").term}}
}

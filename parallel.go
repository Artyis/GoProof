package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
)

// Compile acyclic goroutines to events. In particular a send evaluates
// its operand before it can block, and a receive writes its target afterwards.
const maxThreads = 8

type event struct {
	choices []event
	kind    string
	obj     types.Object
	stmt    ast.Stmt
	expr    ast.Expr
	arg     int
	params  []types.Object
}
type program struct {
	cancels   map[types.Object]types.Object
	v         *engine
	threads   [][]event
	resources map[types.Object]string
}

func (v *engine) concurrent(f *ast.FuncDecl) bool {
	for _, c := range v.clauses {
		if c.text == "proof:concurrent" {
			return true
		}
	}
	found := false
	ast.Inspect(f.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.SelectorExpr:
			if fn, ok := v.pkg.TypesInfo.ObjectOf(n.Sel).(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == "context" && fn.Name() == "WithCancel" {
				found = true
			}
		case *ast.GoStmt, *ast.SendStmt, *ast.SelectStmt:
			found = true
		case *ast.UnaryExpr:
			if n.Op == token.ARROW {
				found = true
			}
		case *ast.Ident:
			if o := v.pkg.TypesInfo.Defs[n]; o != nil && syncKind(o.Type()) != "" {
				found = true
			}
		}
		return !found
	})
	return found
}
func syncKind(t types.Type) string {
	n, ok := types.Unalias(t).(*types.Named)
	if ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "sync" {
		switch n.Obj().Name() {
		case "Mutex":
			return "mutex"
		case "WaitGroup":
			return "group"
		}
	}
	return ""
}
func scalarType(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&(types.IsInteger|types.IsBoolean) != 0
}
func (p *program) object(x ast.Expr) types.Object {
	id, ok := ast.Unparen(x).(*ast.Ident)
	if !ok {
		reject("expected direct variable")
	}
	o := p.v.pkg.TypesInfo.ObjectOf(id)
	if o == nil {
		reject("unresolved variable %s", id)
	}
	return o
}
func (p *program) resource(x ast.Expr, kind string) types.Object {
	o := p.object(x)
	if p.resources[o] != kind {
		reject("expected local %s, got %s", kind, o)
	}
	return o
}
func (p *program) builtin(c *ast.CallExpr, name string) bool {
	id, ok := c.Fun.(*ast.Ident)
	if !ok {
		return false
	}
	b, ok := p.v.pkg.TypesInfo.ObjectOf(id).(*types.Builtin)
	return ok && b.Name() == name
}
func (p *program) scalar(e ast.Expr) {
	ast.Inspect(e, func(node ast.Node) bool {
		switch n := node.(type) {
		case nil, *ast.BasicLit, *ast.BinaryExpr, *ast.ParenExpr:
		case *ast.Ident:
			if n.Name != "_" && !scalarType(p.object(n).Type()) {
				reject("concurrent expressions require scalar variables")
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND || n.Op == token.ARROW {
				reject("unsupported nested concurrency operation")
			}
		default:
			reject("unsupported concurrent expression %T", n)
		}
		return true
	})
}
func (p *program) channel(c *ast.CallExpr, o types.Object) event {
	t, ok := o.Type().Underlying().(*types.Chan)
	if !ok || (len(c.Args) != 1 && len(c.Args) != 2) {
		reject("expected make(chan T, constant)")
	}
	if !scalarType(t.Elem()) {
		st, ok := t.Elem().Underlying().(*types.Struct)
		if !ok || st.NumFields() != 0 {
			reject("unsupported channel element")
		}
	}
	cap := int64(0)
	if len(c.Args) == 2 {
		x := p.v.pkg.TypesInfo.Types[c.Args[1]].Value
		if x == nil || x.Kind() != constant.Int {
			reject("expected constant capacity")
		}
		cap, ok = constant.Int64Val(x)
		if !ok || cap < 0 || cap > 64 {
			reject("channel capacity outside 0..64")
		}
	}
	p.resources[o] = "channel"
	return event{kind: "make", obj: o, arg: int(cap)}
}
func (p *program) method(c *ast.CallExpr) event {
	if id, ok := c.Fun.(*ast.Ident); ok && len(c.Args) == 0 {
		if ctx := p.cancels[p.v.pkg.TypesInfo.ObjectOf(id)]; ctx != nil {
			return event{kind: "cancel", obj: ctx}
		}
	}
	if p.builtin(c, "close") && len(c.Args) == 1 {
		return event{kind: "close", obj: p.resource(c.Args[0], "channel")}
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if ok && sel.Sel.Name == "Add" && len(c.Args) == 1 {
		x := p.v.pkg.TypesInfo.Types[c.Args[0]].Value
		if x == nil || x.Kind() != constant.Int {
			reject("WaitGroup requires constant Add")
		}
		count, valid := constant.Int64Val(x)
		if !valid || count < 1 || count > maxThreads {
			reject("unsupported WaitGroup.Add count")
		}
		return event{kind: "Add", obj: p.resource(sel.X, "group"), arg: int(count)}
	}
	if ok && len(c.Args) == 0 && (sel.Sel.Name == "Wait" || sel.Sel.Name == "Done") {
		return event{kind: sel.Sel.Name, obj: p.resource(sel.X, "group")}
	}
	if !ok || len(c.Args) != 0 || (sel.Sel.Name != "Lock" && sel.Sel.Name != "Unlock") {
		reject("unsupported concurrent call")
	}
	return event{kind: sel.Sel.Name, obj: p.resource(sel.X, "mutex")}
}
func (p *program) compile(body *ast.BlockStmt, root bool) int {
	id := len(p.threads)
	if id >= maxThreads {
		reject("goroutine limit exceeded")
	}
	p.threads = append(p.threads, nil)
	var code, defers []event
	var returns []int
	var block func(*ast.BlockStmt, bool)
	block = func(body *ast.BlockStmt, nested bool) {
		for pos, stmt := range body.List {
			add := func(e event) { e.stmt = stmt; code = append(code, e) }
			switch n := stmt.(type) {
			case *ast.SelectStmt:
				at := len(code)
				add(event{kind: "select"})
				var exits []int
				for _, entry := range n.Body.List {
					clause := entry.(*ast.CommClause)
					option, assign := p.option(clause, len(code))
					code[at].choices = append(code[at].choices, option)
					if assign.kind != "" {
						code = append(code, assign)
					}
					block(&ast.BlockStmt{List: clause.Body}, true)
					exits = append(exits, len(code))
					add(event{kind: "jump"})
				}
				for _, exit := range exits {
					code[exit].arg = len(code)
				}
			case *ast.IfStmt:
				if n.Init != nil {
					reject("concurrent if initializer unsupported")
				}
				p.scalar(n.Cond)
				cond := len(code)
				add(event{kind: "if", expr: n.Cond})
				block(n.Body, true)
				jump := len(code)
				add(event{kind: "jump"})
				code[cond].arg = len(code)
				if n.Else != nil {
					other, ok := n.Else.(*ast.BlockStmt)
					if !ok {
						reject("use an explicit else block")
					}
					block(other, true)
				}
				code[jump].arg = len(code)
			case *ast.GoStmt:
				lit, ok := n.Call.Fun.(*ast.FuncLit)
				if !ok || lit.Type.Results != nil {
					reject("expected goroutine literal")
				}
				sig := p.v.pkg.TypesInfo.TypeOf(lit).(*types.Signature)
				if sig.Variadic() || sig.Params().Len() != len(n.Call.Args) {
					reject("unsupported goroutine arguments")
				}
				spawn := event{kind: "spawn"}
				for i, arg := range n.Call.Args {
					param := sig.Params().At(i)
					if !scalarType(param.Type()) {
						reject("expected scalar goroutine arguments")
					}
					p.scalar(arg)
					spawn.params = append(spawn.params, param)
				}
				spawn.arg = p.compile(lit.Body, false)
				add(spawn)
			case *ast.DeclStmt:
				d := n.Decl.(*ast.GenDecl)
				if d.Tok != token.VAR || len(d.Specs) != 1 {
					reject("expected single var declaration")
				}
				spec := d.Specs[0].(*ast.ValueSpec)
				if len(spec.Names) != 1 {
					reject("expected one variable")
				}
				o := p.object(spec.Names[0])
				if len(spec.Values) == 1 {
					if c, ok := spec.Values[0].(*ast.CallExpr); ok && p.builtin(c, "make") {
						add(p.channel(c, o))
						continue
					}
				}
				if kind := syncKind(o.Type()); kind != "" && len(spec.Values) == 0 {
					p.resources[o] = kind
					add(event{kind: kind, obj: o})
				} else if _, ok := o.Type().Underlying().(*types.Chan); ok && len(spec.Values) == 0 {
					p.resources[o] = "channel"
					add(event{kind: "nil", obj: o})
				} else {
					if !scalarType(o.Type()) {
						reject("unsupported shared type %s", o.Type())
					}
					for _, x := range spec.Values {
						p.scalar(x)
					}
					add(event{kind: "update"})
				}
			case *ast.AssignStmt:
				if len(n.Lhs) == 2 && len(n.Rhs) == 1 {
					if ev, ok := p.cancelContext(n); ok {
						add(ev)
						continue
					}
					if u, ok := ast.Unparen(n.Rhs[0]).(*ast.UnaryExpr); ok && u.Op == token.ARROW {
						for _, l := range n.Lhs {
							p.scalar(l)
						}
						add(event{kind: "receive", obj: p.receiveResource(u.X)})
						add(event{kind: "pair"})
						continue
					}
				}
				if len(n.Lhs) != 1 || len(n.Rhs) != 1 {
					reject("expected single concurrent assignment")
				}
				x := ast.Unparen(n.Rhs[0])
				if c, ok := x.(*ast.CallExpr); ok && p.builtin(c, "make") && n.Tok == token.DEFINE {
					add(p.channel(c, p.object(n.Lhs[0])))
					continue
				}
				if lit, ok := x.(*ast.CompositeLit); ok && len(lit.Elts) == 0 && n.Tok == token.DEFINE {
					o := p.object(n.Lhs[0])
					if kind := syncKind(o.Type()); kind != "" {
						p.resources[o] = kind
						add(event{kind: kind, obj: o})
						continue
					}
				}
				p.scalar(n.Lhs[0])
				if u, ok := x.(*ast.UnaryExpr); ok && u.Op == token.ARROW {
					if n.Tok != token.ASSIGN && n.Tok != token.DEFINE {
						reject("compound receive unsupported")
					}
					add(event{kind: "receive", obj: p.receiveResource(u.X)})
					add(event{kind: "assign", expr: n.Lhs[0]})
				} else {
					p.scalar(x)
					add(event{kind: "update"})
				}
			case *ast.IncDecStmt:
				p.scalar(n.X)
				add(event{kind: "update"})
			case *ast.SendStmt:
				o := p.resource(n.Chan, "channel")
				if lit, ok := n.Value.(*ast.CompositeLit); ok && len(lit.Elts) == 0 {
					add(event{kind: "unit"})
				} else {
					p.scalar(n.Value)
					add(event{kind: "eval", expr: n.Value})
				}
				add(event{kind: "send", obj: o})
			case *ast.ExprStmt:
				switch x := ast.Unparen(n.X).(type) {
				case *ast.CallExpr:
					m := p.method(x)
					if m.kind == "Add" && (!root || nested || len(p.threads) > 1) {
						reject("WaitGroup.Add must precede all launches")
					}
					add(m)
				case *ast.UnaryExpr:
					if x.Op != token.ARROW {
						reject("unsupported unary expression")
					}
					add(event{kind: "receive", obj: p.receiveResource(x.X)})
				default:
					reject("unsupported concurrent expression")
				}
			case *ast.DeferStmt:
				if nested || len(returns) > 0 {
					reject("conditional defer unsupported")
				}
				d := p.method(n.Call)
				if d.kind != "Unlock" && d.kind != "Done" && d.kind != "cancel" {
					reject("expected defer Unlock or Done")
				}
				d.stmt = n
				defers = append(defers, d)
			case *ast.ReturnStmt:
				if !root && nested || pos != len(body.List)-1 {
					reject("expected final return")
				}
				if root {
					if len(n.Results) == 1 {
						if u, ok := ast.Unparen(n.Results[0]).(*ast.UnaryExpr); ok && u.Op == token.ARROW {
							add(event{kind: "receive", obj: p.receiveResource(u.X)})
							returns = append(returns, len(code))
							add(event{kind: "return", expr: u})
							continue
						}
					}
					for _, x := range n.Results {
						p.scalar(x)
					}
					returns = append(returns, len(code))
					add(event{kind: "return"})
				}
			default:
				reject("unsupported concurrent statement %T", n)
			}
		}
	}
	block(body, false)
	if root && (len(code) == 0 || code[len(code)-1].kind != "return") {
		// Reaching this implicit return with results is rejected by end.
		returns = append(returns, len(code))
		code = append(code, event{kind: "return", stmt: body})
	}
	// Early returns skip the remaining branch and jump to the epilogue.
	for _, pc := range returns {
		code[pc].arg = len(code)
	}
	for i := len(defers) - 1; i >= 0; i-- {
		code = append(code, defers[i])
	}
	p.threads[id] = code
	return id
}
func (p *program) describe(i int, e event) string {
	name := e.kind
	if e.obj != nil {
		name += " " + e.obj.Name()
	}
	return fmt.Sprintf("g%d:%d %s", i, p.v.pkg.Fset.Position(e.stmt.Pos()).Line, name)
}

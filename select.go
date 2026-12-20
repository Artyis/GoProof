package main

import (
	"go/ast"
	"go/token"
	"go/types"
)

func (p *program) receiveResource(e ast.Expr) types.Object {
	if call, ok := ast.Unparen(e).(*ast.CallExpr); ok {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Done" && len(call.Args) == 0 {
			return p.resource(sel.X, "context")
		}
	}
	return p.resource(e, "channel")
}
func (p *program) cancelContext(a *ast.AssignStmt) (event, bool) {
	if a.Tok != token.DEFINE {
		return event{}, false
	}
	call, ok := a.Rhs[0].(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !p.isContext(call, "WithCancel") {
		return event{}, false
	}
	base, ok := call.Args[0].(*ast.CallExpr)
	if !ok || !(p.isContext(base, "Background") || p.isContext(base, "TODO")) {
		reject("expected a non-cancellable parent context")
	}
	ctx, cancel := p.object(a.Lhs[0]), p.object(a.Lhs[1])
	if ctx.Name() == "_" || cancel.Name() == "_" {
		reject("expected named context and cancel")
	}
	p.resources[ctx] = "context"
	p.cancels[cancel] = ctx
	return event{kind: "make", obj: ctx}, true
}
func (p *program) isContext(c *ast.CallExpr, name string) bool {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	fn, ok := p.v.pkg.TypesInfo.ObjectOf(sel.Sel).(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == "context" && fn.Name() == name
}

func (p *program) option(cl *ast.CommClause, target int) (event, event) {
	e := event{kind: "receive", arg: target, stmt: cl}
	var rhs ast.Expr
	var assign event
	switch comm := cl.Comm.(type) {
	case nil:
		e.kind = "default"
		return e, assign
	case *ast.SendStmt:
		if p.v.pkg.TypesInfo.Types[comm.Value].Value == nil {
			reject("select send requires a scalar constant")
		}
		e.kind = "send"
		e.obj = p.resource(comm.Chan, "channel")
		e.expr = comm.Value
		return e, assign
	case *ast.ExprStmt:
		rhs = comm.X
	case *ast.AssignStmt:
		if comm.Tok != token.DEFINE && comm.Tok != token.ASSIGN {
			reject("unsupported select assignment")
		}
		for _, lhs := range comm.Lhs {
			p.scalar(lhs)
		}
		rhs = comm.Rhs[0]
		assign = event{kind: "assign", stmt: comm, expr: comm.Lhs[0]}
		if len(comm.Lhs) == 2 {
			assign.kind = "pair"
		}
	default:
		reject("unsupported select clause")
	}
	u, ok := ast.Unparen(rhs).(*ast.UnaryExpr)
	if !ok || u.Op != token.ARROW {
		reject("expected channel receive")
	}
	e.obj = p.receiveResource(u.X)
	return e, assign
}

// Each ready operation and its program-counter change form one scheduler
// transition. Default is enabled only when the ready set is empty.
func (sc *scheduler) choose(w world, i int, e event) bool {
	var fallback *event
	ready := false
	for _, option := range e.choices {
		if option.kind == "default" {
			fallback = &option
			continue
		}
		c := w.channels[option.obj]
		if c.disabled {
			continue
		}
		if !c.closed {
			if c.capacity == 0 && sc.resources[option.obj] != "context" {
				reject("unsupported unbuffered select rendezvous")
			}
			if option.kind == "receive" && len(c.queue) == 0 || option.kind == "send" && len(c.queue) == c.capacity {
				continue
			}
		}
		ready = true
		b := w.fork()
		b.trace = append(b.trace, sc.describe(i, option))
		sc.v.trace = b.trace
		if option.kind == "send" {
			b.threads[i].temp = sc.v.expr(option.expr, b.state, nil)
		}
		if sc.step(&b, i, option) {
			b.threads[i].pc = option.arg
			sc.search(b)
		}
	}
	if !ready && fallback != nil {
		b := w.fork()
		b.threads[i].at[i]++
		b.threads[i].pc = fallback.arg
		b.trace = append(b.trace, sc.describe(i, *fallback))
		sc.search(b)
		return true
	}
	return ready
}

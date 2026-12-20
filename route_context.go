package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"time"

	"golang.org/x/tools/go/packages"
)

// Instrument only a direct method value on a pointer variable with a
// constant pattern. No second evaluation of an arbitrary receiver expression.
func routeBinding(p *packages.Package, call *ast.CallExpr) string {
	if p.TypesInfo.Types[call.Args[0]].Value == nil {
		return ""
	}
	m, ok := ast.Unparen(call.Args[1]).(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	id, ok := m.X.(*ast.Ident)
	sel := p.TypesInfo.Selections[m]
	if !ok || sel == nil || sel.Kind() != types.MethodVal || len(sel.Index()) != 1 {
		return ""
	}
	if _, ok := sel.Recv().(*types.Pointer); !ok {
		return ""
	}
	fn, ok := sel.Obj().(*types.Func)
	if !ok || fn.Pkg() != p.Types || !types.Identical(fn.Signature().Recv().Type(), sel.Recv()) {
		return ""
	}
	for _, file := range p.Syntax {
		for _, decl := range file.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if !ok || p.TypesInfo.Defs[f.Name] != fn || !httpHandler(p, f) {
				continue
			}
			field, test := receiverGuard(p, f, fn)
			return fmt.Sprintf(".bound(%s,%q,%q,%q)", id.Name, qualified(p, f), field, test)
		}
	}
	return ""
}

func receiverGuard(p *packages.Package, f *ast.FuncDecl, fn *types.Func) (string, string) {
	if len(f.Body.List) == 0 {
		return "", ""
	}
	first, ok := f.Body.List[0].(*ast.IfStmt)
	if !ok || first.Init != nil {
		return "", ""
	}
	test, ok := ast.Unparen(first.Cond).(*ast.BinaryExpr)
	for ok && test.Op == token.LOR {
		test, ok = ast.Unparen(test.X).(*ast.BinaryExpr)
	}
	if !ok || test.Op != token.EQL || !p.TypesInfo.Types[test.Y].IsNil() {
		return "", ""
	}
	field, ok := ast.Unparen(test.X).(*ast.SelectorExpr)
	if !ok || !directField(p, field, fn.Signature().Recv()) {
		return "", ""
	}
	if _, ok := p.TypesInfo.TypeOf(field).Underlying().(*types.Pointer); !ok {
		return "", ""
	}
	return field.Sel.Name, render(test)
}

type routeContext struct {
	Status string `json:"status"`
	Scope  string `json:"scope"`
}

func (g *routeGraph) verifyTargets(target string, report effectReport) {
	o := options{mode: "verify", http: true, solver: defaultZ3(), timeout: 5 * time.Second, unroll: 16, jobs: 4}
	rows := report.attach(o.scan([]string{target}))
	targets := map[string]result{}
	for _, r := range rows {
		targets[r.Function] = r
	}
	for i := range g.Routes {
		e := &g.Routes[i]
		if e.Mount {
			continue
		}
		e.Context = &routeContext{"UNKNOWN", "unresolved callback"}
		r, ok := targets[e.Handler]
		if !ok || !e.Bound || len(e.Path) == 0 || r.Auto == nil {
			continue
		}
		e.Context.Scope = "incomplete target proof"
		if r.Status == "VERIFIED" {
			e.Context = &routeContext{"PROVED", r.Auto.Scope}
		} else if r.Status == "PARTIAL" && e.NilGuard != "" {
			for _, c := range r.Conditions {
				if c.Scope == "returning guard" && c.Result == "PROVED" && c.When == e.NilGuard {
					e.Context = &routeContext{"PROVED", "returning guard: " + c.When}
				}
			}
		}
	}
}

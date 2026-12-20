package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Prove only the direct forwarding operation in the selected toolchain.
// This is independent of route selection, middleware and the target's body.
type handoff struct {
	Function string `json:"function"`
	Status   string `json:"status"`
	Property string `json:"property"`
}

func handoffProofs() ([]handoff, error) {
	roots, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, "net/http")
	if err != nil || len(roots) != 1 || roots[0].IllTyped {
		return nil, fmt.Errorf("cannot type-check net/http for dispatch")
	}
	p := roots[0]
	claims := forwardingClaims()
	for _, file := range p.Syntax {
		for _, d := range file.Decls {
			f, ok := d.(*ast.FuncDecl)
			if !ok || f.Name.Name != "ServeHTTP" || !httpHandler(p, f) {
				continue
			}
			name := qualified(p, f)
			for i, c := range claims {
				if c.Function == name {
					claims[i] = *forwardingEvidence(p, f, name)
				}
			}
		}
	}
	return claims, nil
}
func forwardingClaims() []handoff {
	return []handoff{
		{"net/http.(HandlerFunc).ServeHTTP", "UNKNOWN", "direct call with original writer and request"},
		{"net/http.(*ServeMux).ServeHTTP", "UNKNOWN", "non-star dispatch: no direct writer use before final delegation, arguments preserved"},
	}

}
func forwardingEvidence(p *packages.Package, f *ast.FuncDecl, name string) *handoff {
	for i, c := range forwardingClaims() {
		if c.Function == name {
			if directHandoff(p, f, i == 1) {
				c.Status = "PROVED"
			}
			return &c
		}
	}
	return nil
}
func directHandoff(p *packages.Package, f *ast.FuncDecl, mux bool) bool {
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	w, r := sig.Params().At(0), sig.Params().At(1)
	list := f.Body.List
	if len(list) == 0 {
		return false
	}
	last, ok := list[len(list)-1].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := last.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 || !matchesObject(p, call.Args[0], w) || !matchesObject(p, call.Args[1], r) {
		return false
	}
	if !mux {
		return len(list) == 1 && matchesObject(p, call.Fun, sig.Recv())
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "ServeHTTP" || types.TypeString(p.TypesInfo.TypeOf(sel.X), nil) != "net/http.Handler" {
		return false
	}
	if _, ok := sel.X.(*ast.Ident); !ok {
		return false
	}
	guard, ok := list[0].(*ast.IfStmt)
	if !ok || guard.Init != nil || guard.Else != nil {
		return false
	}
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.EQL {
		return false
	}
	field, ok := cond.X.(*ast.SelectorExpr)
	if !ok || field.Sel.Name != "RequestURI" || !directField(p, field, r) {
		return false
	}
	k := p.TypesInfo.Types[cond.Y].Value
	if k == nil || k.Kind() != constant.String || constant.StringVal(k) != "*" {
		return false
	}
	safe := true
	for _, stmt := range list[1 : len(list)-1] {
		ast.Inspect(stmt, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				if p.TypesInfo.ObjectOf(x) == w {
					safe = false
				}
			case *ast.GoStmt, *ast.DeferStmt, *ast.BranchStmt, *ast.FuncLit, *ast.ReturnStmt:
				safe = false
			case *ast.AssignStmt:
				for _, lhs := range x.Lhs {
					if matchesObject(p, lhs, r) {
						safe = false
					}
				}
			case *ast.UnaryExpr:
				if x.Op == token.AND && matchesObject(p, x.X, r) {
					safe = false
				}
			case *ast.RangeStmt:
				if matchesObject(p, x.Key, r) || matchesObject(p, x.Value, r) {
					safe = false
				}
			}
			return safe
		})
	}
	return safe
}

// Preserve each obligation's status when joining the dispatch trace to direct
// call contracts. A missing binding cannot silently pass CI.
func (g *routeGraph) linkEffects(report effectReport) {
	g.Effects = report.Results
	linked := make(map[int]bool)
	for i, route := range g.Routes {
		if len(route.Path) == 0 {
			continue
		}
		g.Routes[i].Effects = report.chain(route.Handler)
		for _, j := range g.Routes[i].Effects {
			linked[j] = true
		}
	}
	for i, res := range report.Results {
		if !linked[i] {
			g.Gaps = append(g.Gaps, "unbound contract "+res.Rule.Function)
		}
		if res.Status != "PROVED" {
			g.Gaps = append(g.Gaps, strings.TrimSpace("unproved contract "+res.Rule.Function+" "+res.Reason))
		}
	}
}

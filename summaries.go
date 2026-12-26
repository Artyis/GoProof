package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"
)

// Each plan belongs to one typed source snapshot. It is built bottom-up and
// becomes read-only before parallel verification starts.
type proofPlan struct {
	overflowOnly    bool
	probeFirstLoop  bool
	useRelations    bool
	relations       map[*types.Func][]clause
	httpCFG         *sync.Map
	httpPrefix      bool
	projectReceiver bool
	http            bool
	unroll          int
	graph           *callGraph
	exact           map[*types.Func]ast.Expr
	checked         map[*types.Func]result
}

// Substitution requires a total expression of the scalar inputs. A weaker
// postcondition could invent impossible counterexamples. Other calls inline.
func exactResult(n *node, cs []clause) ast.Expr {
	sig := n.fn.Signature()
	if n.Recursive || n.Dynamic > 0 || sig.Recv() != nil || sig.Variadic() || sig.TypeParams().Len() != 0 || sig.Results().Len() != 1 || !scalarType(sig.Results().At(0).Type()) {
		return nil
	}
	for p := range sig.Params().Variables() {
		if !scalarType(p.Type()) {
			return nil
		}
	}
	result := sig.Results().At(0).Name()
	if result == "" {
		result = "result"
	}
	for _, c := range cs {
		if !strings.HasPrefix(c.text, "proof:ensures") {
			continue
		}
		eq, ok := ast.Unparen(c.expr).(*ast.BinaryExpr)
		if !ok || eq.Op != token.EQL {
			continue
		}
		id, ok := ast.Unparen(eq.X).(*ast.Ident)
		if !ok || id.Name != result {
			continue
		}
		independent := true
		ast.Inspect(eq.Y, func(a ast.Node) bool {
			if ref, ok := a.(*ast.Ident); ok && ref.Name == result {
				independent = false
			}
			return independent
		})
		if independent {
			return eq.Y
		}
	}
	return nil
}

// A single scalar expression can supply a candidate without annotations.
// It is checked against the actual typed program before substitution: even
// a syntactically identical sum must first be proved free of overflow.
func derivedEquation(n *node) []clause {
	sig := n.fn.Signature()
	if sig.Results().Len() != 1 || !scalarType(sig.Results().At(0).Type()) || len(n.decl.Body.List) != 1 {
		return nil
	}
	ret, ok := n.decl.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil
	}
	simple := true
	ast.Inspect(ret.Results[0], func(a ast.Node) bool {
		switch a.(type) {
		case nil, *ast.BasicLit, *ast.Ident, *ast.ParenExpr, *ast.BinaryExpr, *ast.UnaryExpr:
		default:
			simple = false
		}
		return simple
	})
	if !simple {
		return nil
	}
	name := sig.Results().At(0).Name()
	if name == "" {
		name = "result"
	}
	eq := &ast.BinaryExpr{X: ast.NewIdent(name), Op: token.EQL, Y: ret.Results[0]}
	return []clause{{expr: eq, text: "proof:ensures " + render(eq)}}
}

func (o options) prepare(pkgs []*packages.Package) *proofPlan {
	g := buildGraph(pkgs)
	plan := &proofPlan{unroll: o.unroll, graph: g, exact: map[*types.Func]ast.Expr{}, checked: map[*types.Func]result{}}
	if o.http {
		plan.httpCFG = new(sync.Map)
	}
	if o.http || o.deps != "" {
		plan.relations = map[*types.Func][]clause{}
	}
	needed := map[*node]bool{}
	modular := map[*node]bool{}
	var reach func(*node, map[*node]bool)
	reach = func(n *node, seen map[*node]bool) {
		for _, c := range n.children {
			if !seen[c] {
				seen[c] = true
				reach(c, seen)
			}
		}
	}
	for _, n := range g.Nodes {
		if o.http && n.Root && o.matches(n.pkg, n.decl) && httpHandler(n.pkg, n.decl) {
			reach(n, modular)
		}
		if n.Root && o.matches(n.pkg, n.decl) && (o.mode == "audit" || len(rules(n.decl)) > 0) {
			if o.deps != "" {
				reach(n, modular)
			} else {
				reach(n, needed)
			}
		}
	}
	for _, n := range g.order {
		if !needed[n] && (!modular[n] || len(rules(n.decl)) == 0) {
			continue
		}
		cs, err := contracts(n.decl.Doc)
		if err != nil {
			continue
		}
		if len(cs) == 0 && needed[n] {
			cs = derivedEquation(n)
		}
		if modular[n] && len(rules(n.decl)) > 0 && scalarContract(n, cs, plan.relations) {
			// Check the actual implementation; do not use cached or inferred facts.
			r := verifyMode(n.pkg, n.decl, n.Name, cs, o.solver, o.timeout, nil, o.cross, false, &proofPlan{graph: g, unroll: o.unroll})
			if r.Status == "VERIFIED" {
				plan.relations[n.fn] = cs
			}
		}
		if !needed[n] {
			continue
		}
		expr := exactResult(n, cs)
		if expr == nil {
			continue
		}
		r := verifyMode(n.pkg, n.decl, n.Name, cs, o.solver, o.timeout, o.cache, o.cross, false, plan)
		if r.Status == "VERIFIED" {
			plan.exact[n.fn] = expr
			plan.checked[n.fn] = r
		}
	}
	return plan
}

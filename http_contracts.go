package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
)

func (o options) httpPlan() *proofPlan {
	return &proofPlan{http: true, graph: o.plan.graph, unroll: o.unroll, relations: o.plan.relations}
}

// A relational summary may hide a body only when the caller can observe
// its scalar result alone. Restrict the contract language to total terms.
func scalarContract(n *node, cs []clause, proved map[*types.Func][]clause) bool {
	sig := n.fn.Signature()
	if n.Recursive || n.Dynamic != 0 || sig.Recv() != nil || sig.Variadic() || sig.TypeParams().Len() != 0 || sig.Results().Len() != 1 || !scalarType(sig.Results().At(0).Type()) {
		return false
	}
	names := map[string]bool{"true": true, "false": true}
	for p := range sig.Params().Variables() {
		if !scalarType(p.Type()) || p.Name() == "" || p.Name() == "_" {
			return false
		}
		names[p.Name()] = true
	}
	result := sig.Results().At(0).Name()
	if result == "" {
		result = "result"
	}
	valid, post := true, false
	for _, c := range cs {
		if strings.HasPrefix(c.text, "proof:ensures") {
			post = true
		} else if !strings.HasPrefix(c.text, "proof:requires") {
			return false
		}
		ast.Inspect(c.expr, func(a ast.Node) bool {
			if !valid {
				return false
			}
			switch e := a.(type) {
			case nil, *ast.ParenExpr, *ast.BasicLit:
			case *ast.Ident:
				valid = names[e.Name] || !c.requires && e.Name == result
			case *ast.UnaryExpr:
				valid = e.Op == token.NOT || e.Op == token.ADD || e.Op == token.SUB
			case *ast.BinaryExpr:
				valid = operators[e.Op] != ""
			default:
				valid = false
			}
			return valid
		})
		if !valid {
			return false
		}
	}
	if !post {
		return false
	}
	ast.Inspect(n.decl.Body, func(a ast.Node) bool {
		if !valid {
			return false
		}
		switch x := a.(type) {
		case *ast.Ident:
			if obj, ok := n.pkg.TypesInfo.ObjectOf(x).(*types.Var); ok {
				if obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope() || !scalarType(obj.Type()) {
					valid = false
				}
			}
		case *ast.CallExpr:
			var id *ast.Ident
			switch e := x.Fun.(type) {
			case *ast.Ident:
				id = e
			case *ast.SelectorExpr:
				id = e.Sel
			}
			if id == nil {
				valid = false
				break
			}
			fn, _ := n.pkg.TypesInfo.ObjectOf(id).(*types.Func)
			valid = len(proved[fn]) > 0
		case *ast.FuncLit, *ast.GoStmt, *ast.DeferStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SendStmt, *ast.BranchStmt:
			valid = false
		}
		return valid
	})
	return valid
}

func (v *engine) remember(name string) {
	if !slices.Contains(v.reused, name) {
		v.reused = append(v.reused, name)
	}
}

func (v *engine) applyRelation(fn *types.Func, s state, cs []clause) value {
	// enter already emitted every requires obligation. Never constrain a path
	// that does not meet it: a vacuous contract must not mask that failure.
	guard := s.path
	for _, c := range cs {
		if c.requires {
			guard = v.guard(guard, v.expr(c.expr, s, v.inputs).predicate())
		}
	}
	out := fn.Signature().Results().At(0)
	name := out.Name()
	if name == "" {
		name = "result"
	}
	x := v.scalar(out.Type(), "")
	env := maps.Clone(v.inputs)
	env[name] = x
	for _, c := range cs {
		if !c.requires {
			pred := v.expr(c.expr, s, env).predicate()
			fmt.Fprintf(&v.script, "(assert (=> %s %s))\n", guard, pred)
		}
	}
	v.usedRelation = true
	v.remember(v.plan.graph.byFunc[fn].Name)
	return x
}

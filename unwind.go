package main

import (
	"go/ast"
	"go/token"
	"go/types"
)

type deferredCall struct {
	body  *ast.BlockStmt
	saved map[types.Object]value
}

// Retain the defer stack for this path only. A closure sees named results
// after return expressions have been evaluated, and runs in LIFO order.
func (v *engine) unwind(results []ast.Expr, s state, panicking bool) {
	if len(results) > 0 {
		if len(results) != v.outputs.Len() {
			reject("deferred multi-value return")
		}
		values := make([]value, len(results))
		for i, e := range results {
			values[i] = v.expr(e, s, nil)
		}
		for i, x := range values {
			o := v.outputs.At(i)
			if v.zero(o.Type()).data != nil {
				reject("aggregate return with defer")
			}
			s.vars[o] = x
		}
	}
	for i := len(v.deferred) - 1; i >= 0; i-- {
		for obj, x := range v.deferred[i].saved {
			s.vars[obj] = x
		}
		for _, stmt := range v.deferred[i].body.List {
			switch st := stmt.(type) {
			case *ast.AssignStmt, *ast.IncDecStmt:
				v.update(stmt, &s)
			case *ast.IfStmt:
				cmp, ok := st.Cond.(*ast.BinaryExpr)
				if !ok || st.Init != nil || st.Else != nil || (cmp.Op != token.NEQ && cmp.Op != token.EQL) {
					reject("expected if recover() != nil")
				}
				call, ok := cmp.X.(*ast.CallExpr)
				if !ok || v.builtinName(call) != "recover" || v.expr(cmp.Y, s, nil) != nilValue {
					reject("expected direct recover comparison")
				}
				take := panicking == (cmp.Op == token.NEQ)
				panicking = false
				if take {
					for _, step := range st.Body.List {
						v.update(step, &s)
					}
				}
			case *ast.ExprStmt:
				call, ok := st.X.(*ast.CallExpr)
				if !ok || v.builtinName(call) != "recover" {
					reject("unsupported deferred expression")
				}
				panicking = false
			default:
				reject("unsupported deferred statement")
			}
		}
	}
	if panicking {
		v.fail(s.path, "true", "unrecovered panic")
		return
	}
	v.postconditions(nil, s)
}

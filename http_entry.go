package main

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/packages"
)

func isBlankRange(x ast.Expr) bool { id, ok := x.(*ast.Ident); return ok && id.Name == "_" }

func firstEvaluation(f *ast.FuncDecl) ast.Expr {
	if f == nil || f.Body == nil {
		return nil
	}
	for _, stmt := range f.Body.List {
		switch n := stmt.(type) {
		case *ast.DeclStmt:
			d, ok := n.Decl.(*ast.GenDecl)
			if !ok {
				return nil
			}
			for _, spec := range d.Specs {
				v, ok := spec.(*ast.ValueSpec)
				if !ok || len(v.Values) != 0 {
					return nil
				}
			}
			continue
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if _, ok := lhs.(*ast.Ident); !ok {
					return nil
				}
			}
			return n.Rhs[0]
		case *ast.ExprStmt:
			return n.X
		case *ast.ReturnStmt:
			if len(n.Results) > 0 {
				return n.Results[0]
			}
		case *ast.RangeStmt:
			if n.Value != nil && !isBlankRange(n.Value) {
				return n.X
			}
		}
		return nil
	}
	return nil
}

// Peel method chains and plain function wrappers. No short-circuiting,
// conversions with hidden calls or potentially effectful preceding arguments.
func firstSelection(p *packages.Package, e ast.Expr) (*ast.SelectorExpr, *ast.CallExpr) {
	var call *ast.CallExpr
	for e != nil {
		switch n := ast.Unparen(e).(type) {
		case *ast.CallExpr:
			if id, ok := n.Fun.(*ast.Ident); ok {
				if _, ok := p.TypesInfo.ObjectOf(id).(*types.Func); !ok {
					return nil, nil
				}
				e = nil
				for _, a := range n.Args {
					if _, ok := a.(*ast.Ident); !ok {
						e = a
						break
					}
				}
				call = nil
			} else {
				e = n.Fun
				call = n
			}
		case *ast.SelectorExpr:
			if _, ok := n.X.(*ast.CallExpr); !ok {
				return n, call
			}
			e = n.X
		default:
			return nil, nil
		}
	}
	return nil, nil
}

func directField(p *packages.Package, sel *ast.SelectorExpr, recv *types.Var) bool {
	id, ok := sel.X.(*ast.Ident)
	s := p.TypesInfo.Selections[sel]
	return ok && p.TypesInfo.ObjectOf(id) == recv && s != nil && s.Kind() == types.FieldVal && len(s.Index()) == 1
}

// Find a concrete panic for a non-nil zero struct. Follow only the first
// evaluation, before any guard, defer, mutation or opaque call. In particular
// a method invocation on a nil pointer alone is NOT evidence of a panic.
func (o options) nilEntry(p *packages.Package, f *ast.FuncDecl) string {
	if f.Recv == nil || o.plan == nil || o.plan.graph == nil {
		return ""
	}
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	if sig.RecvTypeParams().Len() != 0 {
		return ""
	}
	sel, call := firstSelection(p, firstEvaluation(f))
	if sel == nil {
		return ""
	}
	field, ok := sel.X.(*ast.SelectorExpr)
	if !ok || !directField(p, field, sig.Recv()) {
		return ""
	}
	ptr, ok := p.TypesInfo.TypeOf(field).(*types.Pointer)
	if !ok {
		return ""
	}
	if _, ok := ptr.Elem().Underlying().(*types.Struct); !ok {
		return ""
	}
	selection := p.TypesInfo.Selections[sel]
	if selection == nil || len(selection.Index()) != 1 {
		return ""
	}
	if selection.Kind() == types.FieldVal {
		return field.Sel.Name
	}
	if selection.Kind() != types.MethodVal || call == nil || call.Fun != sel {
		return ""
	}
	for _, arg := range call.Args {
		if p.TypesInfo.Types[arg].Value != nil {
			continue
		}
		c, ok := arg.(*ast.CallExpr)
		if !ok {
			return ""
		}
		m, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		id, ok := m.X.(*ast.Ident)
		if !ok || p.TypesInfo.ObjectOf(id) != sig.Params().At(1) {
			return ""
		}
		if m.Sel.Name == "Context" && len(c.Args) == 0 {
			continue
		}
		if m.Sel.Name != "PathValue" || len(c.Args) != 1 || p.TypesInfo.Types[c.Args[0]].Value == nil {
			return ""
		}
	}
	fn, ok := selection.Obj().(*types.Func)
	if !ok {
		return ""
	}
	n := o.plan.graph.byFunc[fn]
	if n == nil {
		return ""
	}
	first, _ := firstSelection(n.pkg, firstEvaluation(n.decl))
	if first == nil {
		return ""
	}
	for {
		if directField(n.pkg, first, fn.Signature().Recv()) {
			return field.Sel.Name
		}
		inner, ok := first.X.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		first = inner
	}
}

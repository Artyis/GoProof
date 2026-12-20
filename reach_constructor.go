package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

// This fact applies at the literal only. Escape, subsequent writes and other
// construction sites preclude lifting it to a process-wide invariant.
type constructionFact struct {
	Field   string `json:"field"`
	Factory string `json:"factory"`
	Literal string `json:"literal"`
}

func stableLocal(p *packages.Package, f *ast.FuncDecl, obj types.Object) bool {
	if obj == nil || obj.Parent() == p.Types.Scope() {
		return false
	}
	stable := true
	ast.Inspect(f.Body, func(a ast.Node) bool {
		switch x := a.(type) {
		case *ast.AssignStmt:
			for _, lhs := range x.Lhs {
				if matchesObject(p, lhs, obj) && p.TypesInfo.Defs[ast.Unparen(lhs).(*ast.Ident)] != obj {
					stable = false
				}
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{x.Key, x.Value} {
				if e != nil && matchesObject(p, e, obj) {
					stable = false
				}
			}
		case *ast.UnaryExpr:
			if x.Op == token.AND && matchesObject(p, x.X, obj) {
				stable = false
			}
		case *ast.BranchStmt:
			if x.Tok == token.GOTO {
				stable = false
			}
		}
		return stable
	})
	return stable
}

func errGuard(p *packages.Package, cond *ast.IfStmt) types.Object {
	b, ok := cond.Cond.(*ast.BinaryExpr)
	if !ok || b.Op != token.NEQ || !p.TypesInfo.Types[b.Y].IsNil() || len(cond.Body.List) != 1 {
		return nil
	}
	if _, ok := cond.Body.List[0].(*ast.ReturnStmt); !ok {
		return nil
	}
	id, ok := b.X.(*ast.Ident)
	if !ok {
		return nil
	}
	return p.TypesInfo.ObjectOf(id)
}

func addressLiteral(e ast.Expr) bool {
	a, ok := e.(*ast.UnaryExpr)
	if !ok || a.Op != token.AND {
		return false
	}
	_, ok = a.X.(*ast.CompositeLit)
	return ok
}

// Restricted summary: every normal return allocates a pointer or carries
// an error proven non-nil on the same return edge.
func nonNilOnSuccess(n *node) bool {
	if n == nil || n.decl.Body == nil || n.fn.Signature().Recv() != nil {
		return false
	}
	p, f := n.pkg, n.decl
	out := n.fn.Signature().Results()
	if out.Len() < 1 || out.Len() > 2 || out.Len() == 2 && !types.Identical(out.At(1).Type(), types.Universe.Lookup("error").Type()) {
		return false
	}
	if _, ok := out.At(0).Type().(*types.Pointer); !ok {
		return false
	}
	for v := range out.Variables() {
		if v.Name() != "" {
			return false
		}
	}
	alloc := map[types.Object]bool{}
	for _, stmt := range f.Body.List {
		a, ok := stmt.(*ast.AssignStmt)
		if !ok || a.Tok != token.DEFINE || len(a.Lhs) != 1 || len(a.Rhs) != 1 || !addressLiteral(a.Rhs[0]) {
			continue
		}
		if id, ok := a.Lhs[0].(*ast.Ident); ok {
			obj := p.TypesInfo.Defs[id]
			if stableLocal(p, f, obj) {
				alloc[obj] = true
			}
		}
	}
	edges := map[*ast.ReturnStmt]types.Object{}
	ast.Inspect(f.Body, func(a ast.Node) bool {
		if _, ok := a.(*ast.FuncLit); ok {
			return false
		}
		if c, ok := a.(*ast.IfStmt); ok {
			if err := errGuard(p, c); err != nil {
				edges[c.Body.List[0].(*ast.ReturnStmt)] = err
			}
		}
		return true
	})
	valid, found := true, false
	ast.Inspect(f.Body, func(a ast.Node) bool {
		if _, ok := a.(*ast.FuncLit); ok {
			return false
		}
		if b, ok := a.(*ast.BranchStmt); ok && b.Tok == token.GOTO {
			valid = false
		}
		ret, ok := a.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		if len(ret.Results) != out.Len() {
			valid = false
			return false
		}
		id, _ := ret.Results[0].(*ast.Ident)
		if addressLiteral(ret.Results[0]) || id != nil && alloc[p.TypesInfo.ObjectOf(id)] {
			found = true
			return false
		}
		if out.Len() != 2 {
			valid = false
			return false
		}
		if !p.TypesInfo.Types[ret.Results[0]].IsNil() {
			valid = false
			return false
		}
		err := ret.Results[1]
		if matchesObject(p, err, edges[ret]) {
			return false
		}
		if call, ok := err.(*ast.CallExpr); ok {
			v := engine{pkg: p}
			switch v.callName(call) {
			case "errors.New":
				return false
			case "errors.Join":
				if len(call.Args) > 0 && matchesObject(p, call.Args[0], edges[ret]) {
					return false
				}
			}
		}
		valid = false
		return false
	})
	return valid && found
}

func constructionFacts(root *packages.Package, hook string, target *packages.Package) []constructionFact {
	fn, variable, ok := strings.Cut(hook, ".")
	if !ok {
		return nil
	}
	graph := buildGraph([]*packages.Package{root})
	var facts []constructionFact
	for _, n := range graph.Nodes {
		if !n.Root || n.fn.Name() != fn || n.decl.Recv != nil {
			continue
		}
		p, f := n.pkg, n.decl
		factories := map[types.Object]string{}
		literals := map[types.Object]*ast.CompositeLit{}
		for i, stmt := range f.Body.List {
			a, ok := stmt.(*ast.AssignStmt)
			if !ok || a.Tok != token.DEFINE || len(a.Rhs) != 1 {
				continue
			}
			id, ok := a.Lhs[0].(*ast.Ident)
			if !ok {
				continue
			}
			obj := p.TypesInfo.Defs[id]
			if obj == nil {
				continue
			}
			if lit, ok := a.Rhs[0].(*ast.CompositeLit); ok {
				if id.Name == variable {
					for _, item := range lit.Elts {
						kv, ok := item.(*ast.KeyValueExpr)
						if !ok || render(kv.Key) != "Handler" {
							continue
						}
						call, ok := kv.Value.(*ast.CallExpr)
						if !ok {
							continue
						}
						sel, ok := call.Fun.(*ast.SelectorExpr)
						if !ok {
							continue
						}
						recv, ok := sel.X.(*ast.Ident)
						if !ok {
							continue
						}
						instance := literals[p.TypesInfo.ObjectOf(recv)]
						if instance == nil {
							continue
						}
						for _, item := range instance.Elts {
							field, ok := item.(*ast.KeyValueExpr)
							if !ok {
								continue
							}
							value, ok := field.Value.(*ast.Ident)
							if !ok {
								continue
							}
							if factory := factories[p.TypesInfo.ObjectOf(value)]; factory != "" {
								facts = append(facts, constructionFact{render(field.Key), factory, types.TypeString(p.TypesInfo.TypeOf(instance), nil)})
							}
						}
					}
					break
				}
				if named, ok := p.TypesInfo.TypeOf(lit).(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == target.PkgPath {
					literals[obj] = lit
				}
				continue
			}
			call, ok := a.Rhs[0].(*ast.CallExpr)
			if !ok || !stableLocal(p, f, obj) {
				continue
			}
			var dest *types.Func
			switch x := call.Fun.(type) {
			case *ast.Ident:
				dest, _ = p.TypesInfo.ObjectOf(x).(*types.Func)
			case *ast.SelectorExpr:
				dest, _ = p.TypesInfo.ObjectOf(x.Sel).(*types.Func)
			}
			factory := graph.byFunc[dest]
			if !nonNilOnSuccess(factory) {
				continue
			}
			if len(a.Lhs) == 2 {
				if i+1 >= len(f.Body.List) {
					continue
				}
				guard, ok := f.Body.List[i+1].(*ast.IfStmt)
				if !ok || guard.Init != nil || !matchesObject(p, a.Lhs[1], errGuard(p, guard)) {
					continue
				}
			}
			factories[obj] = factory.Name
		}
	}
	slices.SortFunc(facts, func(a, b constructionFact) int { return strings.Compare(a.Field, b.Field) })
	return facts
}

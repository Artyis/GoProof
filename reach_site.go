package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Instrument only a direct pointer field load or an interface dispatch.
// Never evaluate an arbitrary expression a second time. An ambiguous site
// yields no probe, even if another file shares the same basename.
type siteProbe struct {
	pkg  *packages.Package
	stmt ast.Stmt
	expr string
}

func locateSite(pkgs []*packages.Package, site string) (siteProbe, bool) {
	file, line, ok := strings.Cut(site, ":")
	number, err := strconv.Atoi(line)
	if !ok || err != nil || number <= 0 {
		return siteProbe{}, false
	}
	var candidates []siteProbe
	for _, p := range pkgs {
		if p.IllTyped {
			continue
		}
		for _, f := range p.Syntax {
			if filepath.Base(p.Fset.PositionFor(f.Pos(), false).Filename) != file {
				continue
			}
			ast.Inspect(f, func(a ast.Node) bool {
				b, ok := a.(*ast.BlockStmt)
				if !ok {
					return true
				}
				for _, stmt := range b.List {
					if p.Fset.PositionFor(stmt.Pos(), false).Line != number {
						continue
					}
					var expression string
					ambiguous := false
					ast.Inspect(stmt, func(node ast.Node) bool {
						switch sel := node.(type) {
						case *ast.BlockStmt, *ast.FuncLit:
							return false
						case *ast.SelectorExpr:
							if p.Fset.PositionFor(sel.Pos(), false).Line != number {
								return false
							}
							s := p.TypesInfo.Selections[sel]
							if s == nil || len(s.Index()) != 1 {
								return true
							}
							switch s.Kind() {
							case types.FieldVal:
								if _, ok := s.Recv().Underlying().(*types.Pointer); !ok {
									return true
								}
							case types.MethodVal:
								if !types.IsInterface(s.Recv()) {
									return true
								}
							default:
								return true
							}
							var x string
							switch base := sel.X.(type) {
							case *ast.Ident:
								x = base.Name
							case *ast.SelectorExpr:
								id, ok := base.X.(*ast.Ident)
								field := p.TypesInfo.Selections[base]
								if !ok || field == nil || len(field.Index()) != 1 || field.Kind() != types.FieldVal {
									return true
								}
								if _, ptr := field.Recv().Underlying().(*types.Pointer); ptr {
									return true
								}
								x = id.Name + "." + base.Sel.Name
							default:
								return true
							}
							if expression != "" && expression != x {
								ambiguous = true
							}
							expression = x
						}
						return true
					})
					if !ambiguous && expression != "" {
						candidates = append(candidates, siteProbe{p, stmt, expression})
					}
				}
				return true
			})
		}
	}
	if len(candidates) != 1 {
		return siteProbe{}, false
	}
	return candidates[0], true
}

func addSiteProbes(pkgs []*packages.Package, rows []reachRow, marker string, patch reachOverlay) {
	seen := map[string]bool{}
	for i, r := range rows {
		site, ok := strings.CutPrefix(r.Original, "runtime error: invalid memory address or nil pointer dereference at ")
		if !ok {
			continue
		}
		probe, ok := locateSite(pkgs, site)
		if !ok {
			probe, ok = relayedProbe(pkgs, site)
		}
		if !ok {
			continue
		}
		pos := probe.pkg.Fset.PositionFor(probe.stmt.Pos(), false)
		site = fmt.Sprintf("%s:%d", filepath.Base(pos.Filename), pos.Line)
		rows[i].Site = site
		rows[i].Operand = probe.expr
		if !seen[site] {
			tag := marker + "site:" + site
			patch.add(probe.pkg, probe.stmt.Pos(), fmt.Sprintf("if %s==nil{println(%q)}else{println(%q)};", probe.expr, tag+"=nil", tag+"=set"))
			seen[site] = true
		}
	}
}

type replayTrace struct {
	files  map[string]string
	marker string
	logs   []string
}

func (tr *replayTrace) segment(log string, i int) (string, error) {
	tag := fmt.Sprintf("%s%d", tr.marker, i)
	_, tail, ok := strings.Cut(log, tag+"-start\n")
	body, _, end := strings.Cut(tail, tag+"-finish\n")
	if !ok || !end {
		return "", fmt.Errorf("missing scenario boundary %d", i)
	}
	return body, nil
}

// A wrapper may recover a panic on a worker and re-panic on the caller.
// Look for a single interface dispatch in the worker forwarding recover()
// through the same channel. Both runs must still observe nil at this call.
func relayedProbe(pkgs []*packages.Package, site string) (siteProbe, bool) {
	var matches []siteProbe
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			for _, decl := range file.Decls {
				f, ok := decl.(*ast.FuncDecl)
				if !ok || f.Body == nil {
					continue
				}
				var channel types.Object
				ast.Inspect(f.Body, func(node ast.Node) bool {
					clause, ok := node.(*ast.CommClause)
					if !ok || len(clause.Body) != 1 {
						return true
					}
					pos := p.Fset.PositionFor(clause.Body[0].Pos(), false)
					if fmt.Sprintf("%s:%d", filepath.Base(pos.Filename), pos.Line) != site {
						return true
					}
					a, ok := clause.Comm.(*ast.AssignStmt)
					if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
						return true
					}
					v, ok := a.Lhs[0].(*ast.Ident)
					if !ok {
						return true
					}
					read, ok := a.Rhs[0].(*ast.UnaryExpr)
					if !ok || read.Op != token.ARROW {
						return true
					}
					ch, ok := read.X.(*ast.Ident)
					if !ok {
						return true
					}
					st, ok := clause.Body[0].(*ast.ExprStmt)
					if !ok {
						return true
					}
					call, ok := st.X.(*ast.CallExpr)
					if !ok || len(call.Args) != 1 {
						return true
					}
					id, ok := call.Fun.(*ast.Ident)
					if !ok || p.TypesInfo.ObjectOf(id) != types.Universe.Lookup("panic") {
						return true
					}
					arg, ok := call.Args[0].(*ast.Ident)
					if ok && p.TypesInfo.ObjectOf(arg) == p.TypesInfo.ObjectOf(v) {
						channel = p.TypesInfo.ObjectOf(ch)
					}
					return true
				})
				if channel == nil {
					continue
				}
				for _, stmt := range f.Body.List {
					g, ok := stmt.(*ast.GoStmt)
					if !ok {
						continue
					}
					lit, ok := g.Call.Fun.(*ast.FuncLit)
					if !ok {
						continue
					}
					forwarded := false
					for _, s := range lit.Body.List {
						d, ok := s.(*ast.DeferStmt)
						if !ok {
							continue
						}
						def, ok := d.Call.Fun.(*ast.FuncLit)
						if !ok || len(def.Body.List) != 1 {
							continue
						}
						cond, ok := def.Body.List[0].(*ast.IfStmt)
						if !ok || len(cond.Body.List) != 1 {
							continue
						}
						a, ok := cond.Init.(*ast.AssignStmt)
						if !ok || len(a.Rhs) != 1 || len(a.Lhs) != 1 {
							continue
						}
						recv, ok := a.Lhs[0].(*ast.Ident)
						if !ok {
							continue
						}
						call, ok := a.Rhs[0].(*ast.CallExpr)
						if !ok {
							continue
						}
						id, ok := call.Fun.(*ast.Ident)
						if !ok || p.TypesInfo.ObjectOf(id) != types.Universe.Lookup("recover") {
							continue
						}
						send, ok := cond.Body.List[0].(*ast.SendStmt)
						if !ok {
							continue
						}
						ch, ok := send.Chan.(*ast.Ident)
						if !ok || p.TypesInfo.ObjectOf(ch) != channel {
							continue
						}
						arg, ok := send.Value.(*ast.Ident)
						if ok && p.TypesInfo.ObjectOf(arg) == p.TypesInfo.ObjectOf(recv) {
							forwarded = true
						}
					}
					if !forwarded {
						continue
					}
					for _, s := range lit.Body.List {
						st, ok := s.(*ast.ExprStmt)
						if !ok {
							continue
						}
						c, ok := st.X.(*ast.CallExpr)
						if !ok {
							continue
						}
						sel, ok := c.Fun.(*ast.SelectorExpr)
						if !ok || !types.IsInterface(p.TypesInfo.TypeOf(sel.X)) {
							continue
						}
						field, ok := sel.X.(*ast.SelectorExpr)
						if !ok || !directField(p, field, p.TypesInfo.Defs[f.Name].Type().(*types.Signature).Recv()) {
							continue
						}
						matches = append(matches, siteProbe{p, st, render(field)})
					}
				}
			}
		}
	}
	if len(matches) != 1 {
		return siteProbe{}, false
	}
	return matches[0], true
}

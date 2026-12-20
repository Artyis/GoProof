package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"slices"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Discover module boundaries without parsing the entire standard library.
// The second load type-checks every local dependency in one type universe.
// Only explicitly requested roots contribute results and coverage.
func load(patterns []string, cfg *packages.Config, deps ...string) ([]*packages.Package, error) {
	meta := *cfg
	meta.Mode = packages.NeedName | packages.NeedImports | packages.NeedDeps | packages.NeedModule
	roots, err := packages.Load(&meta, patterns...)
	if err != nil {
		return nil, err
	}
	modules := map[string]bool{}
	selected := map[string]bool{}
	for _, p := range roots {
		selected[p.PkgPath] = true
		if p.Module != nil {
			modules[p.Module.Path] = true
		}
	}
	var extra []string
	requested := map[string]bool{}
	for _, path := range deps {
		requested[path] = false
	}
	packages.Visit(roots, func(p *packages.Package) bool {
		_, explicit := requested[p.PkgPath]
		if explicit {
			requested[p.PkgPath] = true
		}
		if selected[p.PkgPath] {
			return true
		}
		if !explicit && p.PkgPath != modelPath && (p.Module == nil || !modules[p.Module.Path]) {
			return false
		}
		extra = append(extra, p.PkgPath)
		return true
	}, nil)
	for path, ok := range requested {
		if !ok {
			return nil, fmt.Errorf("dependency %q not reachable in selected source packages", path)
		}
	}
	slices.Sort(extra)
	cfg.Mode |= packages.NeedModule
	all, err := packages.Load(cfg, append(slices.Clone(patterns), extra...)...)
	if err != nil {
		return nil, err
	}
	if len(extra) == 0 {
		return all, nil
	}
	return slices.DeleteFunc(all, func(p *packages.Package) bool { return !selected[p.PkgPath] }), nil
}

func localPackages(roots []*packages.Package) []*packages.Package {
	var out []*packages.Package
	packages.Visit(roots, func(p *packages.Package) bool {
		if len(p.Syntax) == 0 {
			return false
		}
		out = append(out, p)
		return true
	}, nil)
	sort.Slice(out, func(i, j int) bool { return out[i].PkgPath < out[j].PkgPath })
	return out
}

type node struct {
	Name      string   `json:"function"`
	Root      bool     `json:"root"`
	Calls     []string `json:"calls,omitempty"`
	External  []string `json:"external,omitempty"`
	Dynamic   int      `json:"dynamic,omitempty"`
	Recursive bool     `json:"recursive,omitempty"`
	pkg       *packages.Package
	decl      *ast.FuncDecl
	fn        *types.Func
	children  []*node
}
type callGraph struct {
	Nodes  []*node `json:"nodes"`
	byFunc map[*types.Func]*node
	order  []*node
}

func buildGraph(roots []*packages.Package) *callGraph {
	g := &callGraph{byFunc: map[*types.Func]*node{}}
	for _, p := range localPackages(roots) {
		if p.IllTyped || p.TypesInfo == nil {
			continue
		}
		for _, file := range p.Syntax {
			for _, d := range file.Decls {
				f, ok := d.(*ast.FuncDecl)
				if !ok || f.Body == nil {
					continue
				}
				fn, ok := p.TypesInfo.Defs[f.Name].(*types.Func)
				if !ok {
					continue
				}
				name := qualified(p, f)
				if f.Name.Name == "init" || f.Name.Name == "_" {
					name += "@" + p.Fset.PositionFor(f.Pos(), false).String()
				}
				n := &node{Name: name, Root: slices.Contains(roots, p), pkg: p, decl: f, fn: fn}
				g.Nodes = append(g.Nodes, n)
				g.byFunc[fn] = n
			}
		}
	}
	sort.Slice(g.Nodes, func(i, j int) bool { return g.Nodes[i].Name < g.Nodes[j].Name })
	for _, n := range g.Nodes {
		info := n.pkg.TypesInfo
		ast.Inspect(n.decl.Body, func(a ast.Node) bool {
			c, ok := a.(*ast.CallExpr)
			if !ok || info.Types[c.Fun].IsType() {
				return true
			}
			fun := ast.Unparen(c.Fun)
			switch x := fun.(type) {
			case *ast.IndexExpr:
				fun = ast.Unparen(x.X)
			case *ast.IndexListExpr:
				fun = ast.Unparen(x.X)
			}
			var obj types.Object
			switch x := fun.(type) {
			case *ast.Ident:
				obj = info.ObjectOf(x)
			case *ast.SelectorExpr:
				if sel := info.Selections[x]; sel != nil && types.IsInterface(sel.Recv()) {
					n.Dynamic++
					return true
				}
				obj = info.ObjectOf(x.Sel)
			}
			if _, ok := obj.(*types.Builtin); ok {
				return true
			}
			fn, ok := obj.(*types.Func)
			if !ok {
				n.Dynamic++
				return true
			}
			if t := g.byFunc[fn.Origin()]; t != nil {
				if !slices.Contains(n.children, t) {
					n.children = append(n.children, t)
					n.Calls = append(n.Calls, t.Name)
				}
			} else {
				n.External = append(n.External, fn.FullName())
			}
			return true
		})
		slices.Sort(n.Calls)
		slices.Sort(n.External)
		n.External = slices.Compact(n.External)
	}
	// Tarjan components: callees precede callers. Never assume a recursive
	// contract while establishing that same contract.
	indices, low := map[*node]int{}, map[*node]int{}
	stacked := map[*node]bool{}
	var stack []*node
	var visit func(*node)
	visit = func(n *node) {
		indices[n] = len(indices) + 1
		low[n] = indices[n]
		stack = append(stack, n)
		stacked[n] = true
		for _, c := range n.children {
			if indices[c] == 0 {
				visit(c)
				low[n] = min(low[n], low[c])
			} else if stacked[c] {
				low[n] = min(low[n], indices[c])
			}
		}
		if low[n] != indices[n] {
			return
		}
		start := len(stack) - 1
		for stack[start] != n {
			start--
		}
		cycle := len(stack)-start > 1 || slices.Contains(n.children, n)
		for _, m := range stack[start:] {
			m.Recursive = cycle
			stacked[m] = false
			g.order = append(g.order, m)
		}
		stack = stack[:start]
	}
	for _, n := range g.Nodes {
		if indices[n] == 0 {
			visit(n)
		}
	}
	return g
}
func graphCLI(args []string) error {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	jsonMode := fs.Bool("json", false, "print machine-readable call graph")
	if err := fs.Parse(args); err != nil {
		return err
	}
	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"."}
	}
	roots, err := loadOverlay(patterns, nil)
	if err != nil {
		return err
	}
	g, err := checkedGraph(roots)
	if err != nil {
		return err
	}

	if *jsonMode {
		return json.NewEncoder(os.Stdout).Encode(g)
	}
	for _, n := range g.Nodes {
		fmt.Printf("%s -> [%s] external=[%s] dynamic=%d recursive=%t\n", n.Name, strings.Join(n.Calls, ", "), strings.Join(n.External, ", "), n.Dynamic, n.Recursive)
	}
	return nil
}

func checkedGraph(roots []*packages.Package) (*callGraph, error) {
	if len(roots) == 0 {
		return nil, fmt.Errorf("no matching packages")
	}
	for _, p := range roots {
		if len(p.Errors) > 0 {
			return nil, p.Errors[0]
		}
		if p.IllTyped {
			return nil, fmt.Errorf("ill-typed package %s", p.PkgPath)
		}
	}
	return buildGraph(roots), nil
}

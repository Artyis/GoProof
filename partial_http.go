package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/cfg"
	"golang.org/x/tools/go/packages"
)

// This is a separate, finite proof about the visible response protocol.
// It never proves a handler correct or supplies assumptions to Verify.
type responseContract struct {
	Function  string `json:"function"`
	WriterArg int    `json:"writerArg"`
	In        string `json:"in"`
	Out       string `json:"out"`
	True      string `json:"ifTrue,omitempty"`
	False     string `json:"ifFalse,omitempty"`
}

func (s responseSet) String() string {
	switch s {
	case openResponse:
		return "open"
	case finalResponse:
		return "final"
	case openResponse | finalResponse:
		return "open|final"
	}
	return ""
}

type httpProof struct {
	Helpers    []responseContract `json:"writerContracts,omitempty"`
	PrefixLine int                `json:"prefixThroughLine,omitempty"`
	Responses  []string           `json:"responseSites,omitempty"`
	Boundaries []string           `json:"boundaries,omitempty"`
}

// Union at a join retains both possible writer states. Unknown conditions
// take both edges. A possible violation is inconclusive, never a witness.
type responseSet uint8

const (
	openResponse responseSet = 1 << iota
	finalResponse
)

type responseKey struct {
	fn  *types.Func
	arg int
	in  responseSet
}
type outcomes struct{ yes, no responseSet }

func (r outcomes) all() responseSet { return r.yes | r.no }
func either(s responseSet) outcomes { return outcomes{s, s} }

type protocol struct {
	root          *packages.Package
	pkg           *packages.Package
	plan          *proofPlan
	seen          map[responseKey]outcomes
	active        map[*types.Func]bool
	sites, limits map[string]bool
	inconclusive  bool
}

func (a *protocol) location(n ast.Node) string {
	p := a.pkg.Fset.PositionFor(n.Pos(), false)
	loc := fmt.Sprintf("%s:%d:%d", filepath.Base(p.Filename), p.Line, p.Column)
	if a.pkg != a.root {
		return a.pkg.PkgPath + "/" + loc
	}
	return loc
}

// Unsupported access to the writer ends just this path. In particular we
// never continue with an assumed fresh writer after a delegated response.
func (a *protocol) stop(n ast.Node, why string) outcomes {
	a.limits[a.location(n)+" "+why] = true
	return outcomes{}
}

func (a *protocol) visit(k responseKey) outcomes {
	if r, ok := a.seen[k]; ok {
		return r
	}
	n := a.plan.graph.byFunc[k.fn]
	if n == nil || n.pkg.IllTyped || n.decl.Body == nil || a.active[k.fn] || len(a.active) >= 12 || len(a.seen) > 128 {
		a.inconclusive = true
		return outcomes{}
	}
	caller := a.pkg
	a.pkg = n.pkg
	defer func() { a.pkg = caller }()
	a.active[k.fn] = true
	defer delete(a.active, k.fn)
	sig := k.fn.Signature()
	writer := sig.Params().At(k.arg)
	// A defer can change named return values after the return statement.
	correlate := sig.Results().Len() == 1 && sig.Results().At(0).Name() == ""
	// Cache only control flow within this typed snapshot. Results still
	// depend on the caller's writer state and are local to each analysis.
	makeCFG, _ := a.plan.httpCFG.LoadOrStore(n.decl, sync.OnceValue(func() *cfg.CFG {
		return cfg.New(n.decl.Body, func(*ast.CallExpr) bool { return true })
	}))
	g := makeCFG.(func() *cfg.CFG)()
	entry := g.Blocks[0]
	pending := []*cfg.Block{entry}
	inputs := map[*cfg.Block]responseSet{entry: k.in}
	var ret outcomes
	for len(pending) > 0 && !a.inconclusive {
		block := pending[0]
		pending = pending[1:]
		next := either(inputs[block])
		for _, node := range block.Nodes {
			if next.all() == 0 {
				break
			}
			next = a.step(node, writer, next.all())
			if r, ok := node.(*ast.ReturnStmt); ok {
				if correlate && len(r.Results) == 1 {
					if c := a.pkg.TypesInfo.Types[r.Results[0]].Value; c != nil && c.Kind() == constant.Bool {
						if constant.BoolVal(c) {
							next.no = 0
						} else {
							next.yes = 0
						}
					}
				}
				ret.yes |= next.yes
				ret.no |= next.no
			}
		}
		for i, succ := range block.Succs {
			paths := next.all()
			if len(block.Succs) == 2 && block.Succs[0].Kind == cfg.KindIfThen {
				paths = next.yes
				if i == 1 {
					paths = next.no
				}
			}
			if paths&^inputs[succ] != 0 {
				inputs[succ] |= paths
				pending = append(pending, succ)
			}
		}
	}
	a.seen[k] = ret
	return ret
}

func (a *protocol) step(node ast.Node, w *types.Var, in responseSet) outcomes {
	info := a.pkg.TypesInfo
	var ref *ast.Ident
	count := 0
	ast.Inspect(node, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && info.ObjectOf(id) == w {
			ref = id
			count++
		}
		return true
	})
	if count == 0 {
		return either(in)
	}
	if count != 1 {
		return a.stop(node, "multiple writer references")
	}
	var e ast.Expr
	switch x := node.(type) {
	case *ast.ExprStmt:
		e = x.X
	case ast.Expr:
		e = x
	case *ast.AssignStmt:
		if len(x.Rhs) == 1 {
			e = x.Rhs[0]
		}
	}
	if e == nil {
		return a.stop(node, "writer escapes local analysis")
	}
	e = ast.Unparen(e)
	neg := false
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.NOT {
		neg = true
		e = ast.Unparen(u.X)
	}
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return a.stop(node, "unsupported writer use")
	}
	r := a.call(call, ref, in)
	if neg {
		return outcomes{r.no, r.yes}
	}
	return r
}

func (a *protocol) call(c *ast.CallExpr, w *ast.Ident, in responseSet) outcomes {
	info := a.pkg.TypesInfo
	var fn *types.Func
	switch f := ast.Unparen(c.Fun).(type) {
	case *ast.Ident:
		fn, _ = info.ObjectOf(f).(*types.Func)
	case *ast.SelectorExpr:
		fn, _ = info.ObjectOf(f.Sel).(*types.Func)
		if ast.Unparen(f.X) == w {
			switch f.Sel.Name {
			case "WriteHeader":
				return a.status(c, c.Args[0], in)
			case "Write":
				return either(finalResponse)
			case "Header":
				return either(in)
			}
		}
		if inner, ok := f.X.(*ast.CallExpr); ok {
			if sel, ok := inner.Fun.(*ast.SelectorExpr); ok && sel.X == w && sel.Sel.Name == "Header" && len(inner.Args) == 0 {
				switch f.Sel.Name {
				case "Set", "Add", "Del":
					return either(in)
				}
			}
			if len(inner.Args) == 1 && inner.Args[0] == w {
				v := engine{pkg: a.pkg}
				switch v.callName(inner) + "." + f.Sel.Name {
				case "encoding/json.NewEncoder.Encode", "net/http.NewResponseController.Flush":
					return either(in | finalResponse)
				}
			}
		}
	}
	if fn == nil || fn.Pkg() == nil {
		return a.stop(c, "dynamic writer call")
	}
	for i, x := range c.Args {
		if ast.Unparen(x) != w {
			continue
		}
		if i == 0 && fn.Pkg().Path() == "net/http" && fn.Signature().Recv() == nil {
			switch fn.Name() {
			case "Error", "Redirect":
				return a.status(c, c.Args[len(c.Args)-1], in)
			case "NotFound":
				return a.response(c, 404, in)
			case "MaxBytesReader":
				return either(in)
			}
		}
		sig := fn.Signature()
		if a.plan.graph.byFunc[fn] != nil && sig.Recv() == nil && i < sig.Params().Len() && types.Identical(sig.Params().At(i).Type(), info.TypeOf(w)) {
			return a.visit(responseKey{fn, i, in})
		}
	}
	return a.stop(c, "unmodelled writer call "+fn.FullName())
}

func (a *protocol) status(c *ast.CallExpr, x ast.Expr, in responseSet) outcomes {
	k := a.pkg.TypesInfo.Types[x].Value
	if k == nil || k.Kind() != constant.Int {
		return a.stop(c, "dynamic HTTP status")
	}
	code, _ := constant.Int64Val(k)
	return a.response(c, code, in)
}
func (a *protocol) response(c *ast.CallExpr, code int64, in responseSet) outcomes {
	if code < 100 || code > 999 || in&finalResponse != 0 {
		a.inconclusive = true
		return a.stop(c, "possible invalid or repeated HTTP response")
	}
	a.sites[fmt.Sprintf("%s HTTP %d", a.location(c), code)] = true
	if code < 200 && code != 101 {
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "WriteHeader" {
			return either(in)
		}
		return either(in | finalResponse)
	}
	return either(finalResponse)
}

func partialResponses(p *packages.Package, plan *proofPlan, f *ast.FuncDecl) httpProof {
	a := protocol{root: p, pkg: p, plan: plan, active: map[*types.Func]bool{}, seen: map[responseKey]outcomes{}, sites: map[string]bool{}, limits: map[string]bool{}}
	a.visit(responseKey{p.TypesInfo.Defs[f.Name].(*types.Func), 0, openResponse})
	var report httpProof
	if !a.inconclusive {
		for site := range a.sites {
			report.Responses = append(report.Responses, site)
		}
	}
	// Summaries describe the observed writer parameter only. Never export
	// a relation computed with a stopped path or a recursive approximation.
	if !a.inconclusive && len(a.limits) == 0 {
		for key, r := range a.seen {
			if key.fn == p.TypesInfo.Defs[f.Name] || r.all() == 0 {
				continue
			}
			c := responseContract{Function: a.plan.graph.byFunc[key.fn].Name, WriterArg: key.arg, In: key.in.String(), Out: r.all().String()}
			if r.yes != r.no {
				c.True = r.yes.String()
				c.False = r.no.String()
			}
			report.Helpers = append(report.Helpers, c)
		}
		slices.SortFunc(report.Helpers, func(a, b responseContract) int {
			if a.Function != b.Function {
				return strings.Compare(a.Function, b.Function)
			}
			if a.WriterArg != b.WriterArg {
				return a.WriterArg - b.WriterArg
			}
			return strings.Compare(a.In, b.In)
		})
	}
	for limit := range a.limits {
		report.Boundaries = append(report.Boundaries, limit)
	}
	slices.Sort(report.Responses)
	slices.Sort(report.Boundaries)
	return report
}

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// An effect contract is a necessary sequence of direct operations before
// every direct call to Effect. It does not assert that the sink is reachable.
type effectRule struct {
	CommitAudit *auditEvent  `json:"commitAudit,omitempty"`
	PublishFile bool         `json:"publishFile,omitempty"`
	Function    string       `json:"function"`
	Effect      string       `json:"effect"`
	Before      []effectStep `json:"before"`
}
type effectStep struct {
	Call  string `json:"call"`
	Check string `json:"check"`
	// Zero-based Go arguments excluding the receiver, matched as constants.
	Strings map[int]string `json:"strings,omitempty"`
	// Equal labels require the same SSA value or the same field address.
	Receiver string `json:"receiver,omitempty"`
}
type effectResult struct {
	Callee   string     `json:"callee,omitempty"`
	Rule     effectRule `json:"contract"`
	Status   string     `json:"status"`
	Reason   string     `json:"reason,omitempty"`
	Evidence [][]string `json:"evidence,omitempty"`
}
type effectReport struct {
	Schema  string         `json:"schema"`
	Version string         `json:"version"`
	Results []effectResult `json:"results"`
}

func effectsCLI(args []string) int {
	fs := flag.NewFlagSet("effects", flag.ContinueOnError)
	file := fs.String("contracts", "", "JSON array of direct-call order contracts")
	if fs.Parse(args) != nil || *file == "" || fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: goproof effects -contracts effects.json ./api")
		return 2
	}
	rep, err := checkEffects(*file, fs.Args())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if json.NewEncoder(os.Stdout).Encode(rep) != nil {
		return 2
	}
	for _, r := range rep.Results {
		if r.Status != "PROVED" {
			return 2
		}
	}
	return 0
}

func checkEffects(file string, patterns []string) (report effectReport, err error) {
	roots, err := loadOverlay(patterns, nil)
	if err != nil {
		return report, err
	}
	return effectsLoaded(file, roots)
}
func effectsLoaded(file string, roots []*packages.Package) (report effectReport, err error) {
	f, err := os.Open(file)
	if err != nil {
		return report, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var rules []effectRule
	if err = dec.Decode(&rules); err != nil {
		return report, err
	}
	if len(rules) == 0 || dec.Decode(new(any)) != io.EOF {
		return report, fmt.Errorf("expected a nonempty array of contracts")
	}
	g, err := checkedGraph(roots)
	if err != nil {
		return report, err
	}
	// Build serially so unsupported SSA constructs fail closed in this command.
	defer func() {
		if x := recover(); x != nil {
			err = fmt.Errorf("cannot build effect proof: %v", x)
		}
	}()
	// An overlay can cause go/packages to parse dependency bodies with
	// incomplete type information. Only build bodies in the selected modules.
	modules := map[string]bool{}
	for _, p := range roots {
		if p.Module != nil {
			modules[p.Module.Path] = true
		}
	}
	bodies := slices.DeleteFunc(localPackages(roots), func(p *packages.Package) bool {
		return !slices.Contains(roots, p) && (p.Module == nil || !modules[p.Module.Path])
	})
	prog, _ := ssautil.Packages(bodies, ssa.BuildSerially)
	prog.Build()
	nodes := map[string]*node{}
	for _, n := range g.Nodes {
		nodes[n.Name] = n
	}
	report = effectReport{Schema: "goproof.effects.v1", Version: version}
	for _, r := range rules {
		if r.Function == "" || r.Effect == "" || len(r.Before) == 0 {
			return report, fmt.Errorf("incomplete contract")
		}
		if a := r.CommitAudit; a != nil && (a.Call == "" || len(a.Strings) == 0 || r.PublishFile) {
			return report, fmt.Errorf("invalid audit model for %s", r.Function)
		}
		if r.PublishFile {
			if len(r.Before) != 5 {
				return report, fmt.Errorf("file model requires five operations")
			}
			for i, s := range r.Before {
				if (i == 1 && s.Check != "deferred") || (i != 1 && s.Check != "nil") {
					return report, fmt.Errorf("missing file outcome check")
				}
			}
		}
		for _, s := range r.Before {
			if s.Call == "" || !slices.Contains([]string{"called", "deferred", "nil", "true"}, s.Check) {
				return report, fmt.Errorf("invalid prerequisite for %s", r.Function)
			}
		}
		result := effectResult{Rule: r, Status: "UNKNOWN", Reason: "function unavailable"}
		if n := nodes[r.Function]; n != nil {
			if fn := prog.FuncValue(n.fn); fn != nil {
				result = proveEffects(n, fn, r)
				for _, child := range n.children {
					if child.fn.FullName() == r.Effect {
						result.Callee = child.Name
					}
				}
			}
		}
		report.Results = append(report.Results, result)
	}
	return report, nil
}

func effectName(i ssa.CallInstruction) string {
	c := i.Common().StaticCallee()
	if c != nil {
		if fn, ok := c.Object().(*types.Func); ok {
			return fn.FullName()
		}
	}
	return ""
}
func precedes(a, b ssa.Instruction) bool {
	if a.Block() != b.Block() {
		return a.Block().Dominates(b.Block())
	}
	return slices.Index(a.Block().Instrs, a) < slices.Index(b.Block().Instrs, b)
}
func sameResource(a, b ssa.Value) bool {
	if a == b {
		return true
	}
	x, ok := a.(*ssa.FieldAddr)
	if !ok {
		return false
	}
	y, ok := b.(*ssa.FieldAddr)
	return ok && x.Field == y.Field && sameResource(x.X, y.X)
}

// A successful branch must dominate the operation via a single-entry edge.
// A join that is also reachable from an error branch is not sufficient.
func successEdge(v ssa.Value, check string, sink *ssa.Call) bool {
	for _, block := range sink.Parent().Blocks {
		if len(block.Instrs) == 0 {
			continue
		}
		branch, ok := block.Instrs[len(block.Instrs)-1].(*ssa.If)
		if !ok {
			continue
		}
		edge := 0
		if check == "true" {
			if branch.Cond != v || !types.Identical(v.Type(), types.Typ[types.Bool]) {
				continue
			}
		} else {
			cmp, ok := branch.Cond.(*ssa.BinOp)
			if !ok || (cmp.Op != token.EQL && cmp.Op != token.NEQ) || !isError(v.Type()) {
				continue
			}
			other := cmp.Y
			if cmp.Y == v {
				other = cmp.X
			} else if cmp.X != v {
				continue
			}
			k, ok := other.(*ssa.Const)
			if !ok || !k.IsNil() {
				continue
			}
			if cmp.Op == token.NEQ {
				edge = 1
			}
		}
		next := block.Succs[edge]
		if len(next.Preds) == 1 && next.Dominates(sink.Block()) {
			return true
		}
	}
	return false
}

// Recognize errors.Join only for a newly allocated variadic argument array.
// Each slot must be written once, with no escaping array or slice aliases.
func joinedError(v ssa.Value, join *ssa.Call) bool {
	if effectName(join) != "errors.Join" || len(join.Call.Args) != 1 {
		return false
	}
	view, ok := join.Call.Args[0].(*ssa.Slice)
	if !ok || view.Low != nil || view.High != nil || view.Max != nil || view.Referrers() == nil || len(*view.Referrers()) != 1 {
		return false
	}
	arr, ok := view.X.(*ssa.Alloc)
	if !ok || arr.Referrers() == nil {
		return false
	}
	found := false
	seen := map[int64]bool{}
	for _, use := range *arr.Referrers() {
		if use == view {
			continue
		}
		slot, ok := use.(*ssa.IndexAddr)
		if !ok || slot.Referrers() == nil || len(*slot.Referrers()) != 1 {
			return false
		}
		idx, ok := slot.Index.(*ssa.Const)
		if !ok || idx.Value == nil {
			return false
		}
		j, ok := constant.Int64Val(idx.Value)
		if !ok || seen[j] {
			return false
		}
		seen[j] = true
		store, ok := (*slot.Referrers())[0].(*ssa.Store)
		if !ok || store.Addr != slot || !precedes(store, join) {
			return false
		}
		if store.Val == v {
			found = true
		}
	}
	return found
}

func checkedBefore(c *ssa.Call, check string, sink *ssa.Call, calls []ssa.CallInstruction) bool {
	values := []ssa.Value{c}
	if t, ok := c.Type().(*types.Tuple); ok {
		values = nil
		for _, ref := range *c.Referrers() {
			if x, ok := ref.(*ssa.Extract); ok && x.Index == t.Len()-1 {
				values = append(values, x)
			}
		}
	}
	for _, v := range values {
		if successEdge(v, check, sink) {
			return true
		}
		if check == "nil" && isError(v.Type()) {
			for _, i := range calls {
				if j, ok := i.(*ssa.Call); ok && precedes(j, sink) && joinedError(v, j) && successEdge(j, "nil", sink) {
					return true
				}
			}
		}
	}
	return false
}

func matchesEffect(c ssa.CallInstruction, s effectStep, resources map[string]ssa.Value) bool {
	if effectName(c) != s.Call {
		return false
	}
	args := c.Common().Args
	if c.Common().Signature().Recv() != nil {
		if len(args) == 0 {
			return false
		}
		if prev := resources[s.Receiver]; prev != nil && !sameResource(prev, args[0]) {
			return false
		}
		args = args[1:]
	} else if s.Receiver != "" {
		return false
	}
	for idx, str := range s.Strings {
		if idx < 0 || idx >= len(args) {
			return false
		}
		k, ok := args[idx].(*ssa.Const)
		if !ok || k.Value == nil || k.Value.Kind() != constant.String || constant.StringVal(k.Value) != str {
			return false
		}
	}
	return true
}

func effectLocation(n *node, ins ssa.Instruction) string {
	p := n.pkg.Fset.PositionFor(ins.Pos(), false)
	return filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line)
}

func proveEffects(n *node, fn *ssa.Function, rule effectRule) effectResult {
	r := effectResult{Rule: rule, Status: "UNKNOWN"}
	// Every textual reference to the sink must resolve to a direct, ordinary
	// call in this body. Reject callbacks, aliases, go/defer and dead references.
	references, auditRefs := 0, 0
	direct := map[*ast.Ident]bool{}
	ast.Inspect(n.decl.Body, func(a ast.Node) bool {
		if call, ok := a.(*ast.CallExpr); ok {
			switch f := ast.Unparen(call.Fun).(type) {
			case *ast.Ident:
				direct[f] = true
			case *ast.SelectorExpr:
				direct[f.Sel] = true
			}
		}
		if id, ok := a.(*ast.Ident); ok {
			f, ok := n.pkg.TypesInfo.Uses[id].(*types.Func)
			if ok && rule.CommitAudit != nil && f.FullName() == rule.CommitAudit.Call {
				auditRefs++
				if !direct[id] {
					r.Reason = "indirect audit reference"
				}
			}
			if ok && f.FullName() == rule.Effect {
				references++
				if !direct[id] {
					r.Reason = "indirect effect reference"
				}
			}
		}
		return true
	})
	if r.Reason != "" {
		return r
	}
	var calls []ssa.CallInstruction
	var sinks []*ssa.Call
	for _, block := range fn.Blocks {
		for _, ins := range block.Instrs {
			c, ok := ins.(ssa.CallInstruction)
			if !ok {
				continue
			}
			calls = append(calls, c)
			if rule.CommitAudit != nil && effectName(c) == rule.CommitAudit.Call {
				auditRefs--
			}
			if effectName(c) == rule.Effect {
				if call, ok := c.(*ssa.Call); ok {
					sinks = append(sinks, call)
				}
			}
		}
	}
	if auditRefs != 0 {
		r.Reason = "missing or indirect audit"
		return r
	}
	if len(sinks) == 0 || len(sinks) != references {
		r.Reason = "missing or indirect effect"
		return r
	}
	for _, sink := range sinks {
		if cyclicEffect(sink.Block()) {
			r.Reason = "repeated effect in loop"
			return r
		}
		resources := map[string]ssa.Value{}
		var steps []ssa.CallInstruction
		var prior ssa.CallInstruction
		var path []string
		for _, step := range rule.Before {
			var chosen ssa.CallInstruction
			for _, c := range calls {
				if !precedes(c, sink) || prior != nil && !precedes(prior, c) || !matchesEffect(c, step, resources) || cyclicEffect(c.Block()) {
					continue
				}
				switch step.Check {
				case "deferred":
					if _, ok := c.(*ssa.Defer); !ok {
						continue
					}
				default:
					call, ok := c.(*ssa.Call)
					if !ok {
						continue
					}
					if step.Check != "called" && !checkedBefore(call, step.Check, sink, calls) {
						continue
					}
				}
				if chosen == nil || precedes(c, chosen) {
					chosen = c
				}
			}
			if chosen == nil {
				r.Reason = fmt.Sprintf("%s: cannot prove %s %s before %s", effectLocation(n, sink), step.Call, step.Check, rule.Effect)
				return r
			}
			if step.Receiver != "" {
				resources[step.Receiver] = chosen.Common().Args[0]
			}
			path = append(path, effectLocation(n, chosen))
			prior = chosen
			steps = append(steps, chosen)
		}
		path = append(path, effectLocation(n, sink))
		if rule.PublishFile && !filePublication(sink, steps) {
			r.Reason = "cannot bind publication to created file and cleanup"
			return r
		}
		if a := rule.CommitAudit; a != nil {
			audit := auditTransition(sink, calls, *a)
			if len(sinks) != 1 || audit == nil {
				r.Reason = "cannot prove one completion audit on success and none on error"
				return r
			}
			path = append(path, effectLocation(n, audit))
		}
		r.Evidence = append(r.Evidence, path)
	}
	r.Status = "PROVED"
	return r
}

// A dominating operation in a previous iteration does not establish a
// per-iteration guard. Do not rely on cyclic sites.
func cyclicEffect(b *ssa.BasicBlock) bool {
	seen := map[*ssa.BasicBlock]bool{}
	todo := slices.Clone(b.Succs)
	for len(todo) > 0 {
		cur := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if cur == b {
			return true
		}
		if seen[cur] {
			continue
		}
		seen[cur] = true
		todo = append(todo, cur.Succs...)
	}
	return false
}

func (rep effectReport) chain(root string) []int {
	var indexes []int
	visited := map[string]bool{}
	var walk func(string)
	walk = func(name string) {
		if name == "" || visited[name] {
			return
		}
		visited[name] = true
		for j, res := range rep.Results {
			if res.Rule.Function != name {
				continue
			}
			indexes = append(indexes, j)
			walk(res.Callee)
		}
	}
	walk(root)
	return indexes
}

func (rep effectReport) attach(rows []result) []result {
	used := map[int]bool{}
	for i := range rows {
		r := &rows[i]
		for _, j := range rep.chain(r.Function) {
			used[j] = true
			e := rep.Results[j]
			r.Effects = append(r.Effects, e)
			if e.Status != "PROVED" && r.Status == "VERIFIED" {
				r.Status = "UNKNOWN"
				r.Reason = "unproved effect contract: " + e.Reason
			}
		}
	}
	for j, e := range rep.Results {
		if !used[j] {
			rows = append(rows, result{Function: e.Rule.Function, Status: "UNKNOWN", Reason: "effect contract outside selected call chains", Effects: []effectResult{e}})
		}
	}
	return rows
}

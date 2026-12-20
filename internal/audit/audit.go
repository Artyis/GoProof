// Package audit discovers candidate properties from typed Go code. A diagnostic
// is a hypothesis until its generated test has failed with the expected marker.
package audit

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

type Finding struct {
	SiteGuard     string            `json:"site_guard,omitempty"`
	NilSource     string            `json:"nil_source,omitempty"`
	Rule          string            `json:"rule"`
	Function      string            `json:"function"`
	Location      string            `json:"location"`
	Status        string            `json:"status"`
	Inputs        map[string]string `json:"inputs,omitempty"`
	Scope         string            `json:"scope"`
	Reason        string            `json:"reason"`
	Evidence      []string          `json:"evidence,omitempty"`
	Witness       string            `json:"witness,omitempty"`
	Test          string            `json:"test,omitempty"`
	pkg           *packages.Package
	body, imports string
}
type Unresolved struct {
	Function string `json:"function"`
	Reason   string `json:"reason"`
}
type Report struct {
	Blockers       []Blocker           `json:"blockers,omitempty"`
	Guarantees     map[string][]string `json:"result_guarantees,omitempty"`
	Inferred       []Inference         `json:"inferred_conditions,omitempty"`
	Context        *ContextReport      `json:"context,omitempty"`
	SummaryUses    map[string][]string `json:"contract_reused,omitempty"`
	Unresolved     []Unresolved        `json:"unknown_details,omitempty"`
	IntervalChecks map[string]int      `json:"interval_checks,omitempty"`
	Structural     []string            `json:"ssa_proved,omitempty"`
	Reused         map[string][]string `json:"ssa_reused,omitempty"`
	Packages       int                 `json:"packages"`
	Functions      int                 `json:"functions"`
	Proved         []string            `json:"proved,omitempty"`
	ScalarVerified int                 `json:"safety_verified"`
	Unknown        int                 `json:"unresolved"`
	Findings       []Finding           `json:"findings"`
}
type function struct {
	seeds map[*types.Var]int
	p     *packages.Package
	decl  *ast.FuncDecl
	fn    *ssa.Function
}

func (f function) finding(rule, scope, why string, pos token.Pos) Finding {
	return Finding{Rule: rule, Function: f.fn.String(), Location: f.p.Fset.Position(pos).String(), Status: "CANDIDATE", Scope: scope, Reason: why, pkg: f.p}
}

// Safety is the contract-free entry point of the existing symbolic executor.
type Safety func(*packages.Package, *ast.FuncDecl) (string, string, map[string]string)

func Analyze(pkgs []*packages.Package, safety Safety) (Report, error) {
	return AnalyzeFrom(pkgs, safety, "")
}

// AnalyzeFrom optionally replaces executable roots with a named SSA entry.
func AnalyzeFrom(pkgs []*packages.Package, safety Safety, entry string) (Report, error) {
	report := Report{Packages: len(pkgs), Findings: []Finding{}}
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			return report, p.Errors[0]
		}
		if p.IllTyped {
			return report, fmt.Errorf("ill-typed package %s", p.PkgPath)
		}
	}
	if len(pkgs) == 0 {
		return report, fmt.Errorf("no matching packages")
	}
	var local []*packages.Package
	packages.Visit(pkgs, func(p *packages.Package) bool {
		if len(p.Syntax) == 0 {
			return false
		}
		local = append(local, p)
		return true
	}, nil)
	prog, _ := ssautil.Packages(local, ssa.InstantiateGenerics)
	memo := summaries{proofs: map[*ssa.Function]*summary{}, sizes: pkgs[0].TypesSizes, literals: literalBounds(local)}
	unknown := func(name, why string) {
		report.Unknown++
		report.Unresolved = append(report.Unresolved, Unresolved{name, why})
	}
	prog.Build()
	var roots []*ssa.Function
	targets := map[*ssa.Function]ssa.Instruction{}
	for _, p := range pkgs {
		if entry == "" && p.Name == "main" {
			pkg := prog.Package(p.Types)
			if pkg != nil && pkg.Func("main") != nil {
				roots = append(roots, pkg.Func("init"), pkg.Func("main"))
			}
		}
	}
	// Seed synthetic inputs from constant initializers. Keep only lengths;
	// do not export literal contents in reports or generated tests.
	seeds := map[*types.Var]int{}
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			ast.Inspect(file, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				id, ok := kv.Key.(*ast.Ident)
				if !ok {
					return true
				}
				key, ok := p.TypesInfo.Uses[id].(*types.Var)
				if !ok || !key.IsField() {
					return true
				}
				value := p.TypesInfo.Types[kv.Value].Value
				if value != nil && value.Kind() == constant.String {
					size := len(constant.StringVal(value))
					if size > 0 && size <= 65536 && (seeds[key] == 0 || size < seeds[key]) {
						seeds[key] = size
					}
				}
				return true
			})
		}
	}
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			for _, d := range file.Decls {
				decl, ok := d.(*ast.FuncDecl)
				if !ok || decl.Body == nil {
					continue
				}
				report.Functions++
				obj, ok := p.TypesInfo.Defs[decl.Name].(*types.Func)
				if !ok {
					unknown(p.PkgPath+"."+decl.Name.Name, "no function object")
					continue
				}
				fn := prog.FuncValue(obj)
				if fn == nil || len(fn.Blocks) == 0 {
					unknown(obj.FullName(), "no SSA body")
					continue
				}
				if entry != "" && fn.String() == entry {
					roots = append(roots, fn)
				}
				f := function{seeds, p, decl, fn}
				start := len(report.Findings)
				for _, block := range fn.Blocks {
					for _, instr := range block.Instrs {
						if convert, ok := instr.(*ssa.Convert); ok {
							if r := f.truncated(convert); r != nil {
								report.Findings = append(report.Findings, *r)
							}
						}
						call, ok := instr.(*ssa.Call)
						if !ok {
							continue
						}
						for _, issue := range []*Finding{f.lostError(call), f.lifetime(call)} {
							if issue != nil {
								report.Findings = append(report.Findings, *issue)
							}
						}
						var row *Finding
						switch callee(call) {
						case "fmt.Sprintf":
							row = f.precision(call)
						case "context.WithCancel", "context.WithTimeout", "context.WithDeadline", "context.WithCancelCause", "context.WithTimeoutCause", "context.WithDeadlineCause":
							row = f.discarded(call, 1, "cancel-lost", "cancellation function discarded")
						case "database/sql.Begin", "database/sql.BeginTx", "database/sql.Query", "database/sql.QueryContext":
							row = f.discarded(call, 0, "sql-handle-lost", "transaction or rows handle discarded")
						case "time.AddDate":
							row = f.calendar(call)
						default:
							if target := call.Common().StaticCallee(); target != nil && target.Pkg != nil && len(target.Blocks) > 0 {
								row = f.budget(call, target)
							}
						}
						if row != nil {
							report.Findings = append(report.Findings, *row)
						}
					}
				}
				if safety != nil {
					report.collect(fn, memo.check(fn))
				}
				if safety != nil && eligible(fn.Signature) {
					status, reason, inputs := safety(p, decl)
					switch status {
					case "VERIFIED":
						report.ScalarVerified++
						report.Proved = append(report.Proved, fn.String())
					case "FAILED":
						row := f.finding("go-safety", "function", reason, decl.Pos())
						row.Status = "FAILED"
						row.Inputs = inputs
						f.safetyTest(&row)
						report.Findings = append(report.Findings, row)
					default:
						if status != "UNKNOWN" || len(report.Findings) != start {
							unknown(fn.String(), reason)
							continue
						}
						proof := memo.check(fn)
						if (proof.checks > 0 || proof.reusedConditions) && proof.failure(fn) == "" {
							report.recordProof(fn, proof)
						} else if proof.reason == "" && proof.failure(fn) != "" {
							unknown(fn.String(), proof.failure(fn))
						} else {
							unknown(fn.String(), reason)
						}
					}
				} else if len(report.Findings) == start {
					if safety == nil {
						unknown(fn.String(), "safety analysis disabled")
						continue
					}
					proof := memo.check(fn)
					if why := proof.failure(fn); why != "" {
						if witness, site := f.nilWitness(); witness != nil {
							targets[fn] = site
							report.Findings = append(report.Findings, *witness)
						} else {
							unknown(fn.String(), why)
						}
						continue
					}
					report.recordProof(fn, proof)
				}
			}
		}
	}
	proved := map[string]bool{}
	for _, name := range report.Proved {
		proved[name] = true
	}
	for fn, p := range memo.proofs {
		if !proved[fn.String()] {
			continue
		}
		if facts := p.guarantees(fn, memo.sizes); len(facts) > 0 {
			if report.Guarantees == nil {
				report.Guarantees = map[string][]string{}
			}
			report.Guarantees[fn.String()] = facts
		}
	}
	if entry != "" && len(roots) != 1 {
		return report, fmt.Errorf("expected one entry matching %q, got %d", entry, len(roots))
	}
	if len(roots) > 0 {
		report.Context = contexts(roots, targets, memo, report.Unresolved)
	}
	report.Blockers = blockers(report.Unresolved, memo)
	sort.Slice(report.Inferred, func(i, j int) bool { return report.Inferred[i].Function < report.Inferred[j].Function })
	sort.SliceStable(report.Findings, func(i, j int) bool { return report.Findings[i].Location < report.Findings[j].Location })
	return report, nil
}
func eligible(sig *types.Signature) bool {
	if sig.Recv() != nil || sig.TypeParams().Len() != 0 {
		return false
	}
	for _, list := range []*types.Tuple{sig.Params(), sig.Results()} {
		for v := range list.Variables() {
			t := v.Type().Underlying()
			switch a := t.(type) {
			case *types.Map:
				t = a.Elem().Underlying()
			case *types.Pointer:
				t = a.Elem().Underlying()
			case *types.Slice:
				t = a.Elem().Underlying()
			case *types.Array:
				t = a.Elem().Underlying()
			}
			b, ok := t.(*types.Basic)
			if !ok || b.Info()&(types.IsBoolean|types.IsInteger|types.IsString) == 0 {
				return false
			}
		}
	}
	return true
}
func callee(c *ssa.Call) string {
	if b, ok := c.Call.Value.(*ssa.Builtin); ok {
		return b.Name()
	}
	if f := c.Call.StaticCallee(); f != nil && f.Pkg != nil {
		return f.Pkg.Pkg.Path() + "." + f.Name()
	}
	return ""
}
func integer(x ssa.Value) (int64, bool) {
	c, ok := x.(*ssa.Const)
	if !ok || c.Value == nil || c.Value.Kind() != constant.Int {
		return 0, false
	}
	return constant.Int64Val(c.Value)
}
func text(x ssa.Value) string {
	if c, ok := x.(*ssa.Const); ok && c.Value != nil && c.Value.Kind() == constant.String {
		return constant.StringVal(c.Value)
	}
	return ""
}
func field(addr *ssa.FieldAddr) string {
	ptr, ok := addr.X.Type().Underlying().(*types.Pointer)
	if !ok {
		return ""
	}
	t, ok := ptr.Elem().Underlying().(*types.Struct)
	if !ok {
		return ""
	}
	return t.Field(addr.Field).Name()
}
func loadedField(x ssa.Value) *ssa.FieldAddr {
	if u, ok := x.(*ssa.UnOp); ok && u.Op == token.MUL {
		a, _ := u.X.(*ssa.FieldAddr)
		return a
	}
	return nil
}

// Backward data slice. Follow direct SSA operands and the stores through
// compiler-created local arrays (varargs) and struct literals.
func dependencies(root ssa.Value) []ssa.Value {
	var result []ssa.Value
	seen := map[ssa.Value]bool{}
	var walk func(ssa.Value)
	walk = func(v ssa.Value) {
		if v == nil || seen[v] || len(seen) >= 1024 {
			return
		}
		seen[v] = true
		result = append(result, v)
		if _, ok := v.(*ssa.Alloc); ok {
			for _, use := range *v.Referrers() {
				switch a := use.(type) {
				case *ssa.Store:
					if a.Addr == v {
						walk(a.Val)
					}
				case *ssa.IndexAddr:
					for _, s := range stores(a) {
						walk(s.Val)
					}
				case *ssa.FieldAddr:
					for _, s := range stores(a) {
						walk(s.Val)
					}
				}
			}
			return
		}
		if op, ok := v.(ssa.Instruction); ok {
			for _, ref := range op.Operands(nil) {
				if ref != nil {
					walk(*ref)
				}
			}
		}
	}
	walk(root)
	return result
}
func stores(v ssa.Value) []*ssa.Store {
	var out []*ssa.Store
	if refs := v.Referrers(); refs != nil {
		for _, use := range *refs {
			if s, ok := use.(*ssa.Store); ok && s.Addr == v {
				out = append(out, s)
			}
		}
	}
	return out
}
func reaches(v, want ssa.Value) bool {
	for _, x := range dependencies(v) {
		if x == want {
			return true
		}
	}
	return false
}
func containsCall(v ssa.Value, name string) *ssa.Call {
	for _, x := range dependencies(v) {
		if c, ok := x.(*ssa.Call); ok && callee(c) == name {
			return c
		}
	}
	return nil
}
func (f function) returns(v ssa.Value) bool {
	for _, b := range f.fn.Blocks {
		for _, i := range b.Instrs {
			if ret, ok := i.(*ssa.Return); ok {
				for _, r := range ret.Results {
					if reaches(r, v) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (f function) precision(call *ssa.Call) *Finding {
	sig := f.fn.Signature
	if sig.Recv() != nil || sig.Params().Len() != 1 || sig.Results().Len() != 1 || !types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) || len(call.Call.Args) != 2 || !strings.Contains(text(call.Call.Args[0]), "%d") {
		return nil
	}
	t, ok := sig.Params().At(0).Type().(*types.Named)
	if !ok || t.Obj().Pkg() != f.p.Types || t.TypeArgs().Len() != 0 {
		return nil
	}
	if _, ok := t.Underlying().(*types.Struct); !ok {
		return nil
	}
	for _, v := range dependencies(call.Call.Args[1]) {
		div, ok := v.(*ssa.BinOp)
		if !ok || div.Op != token.QUO {
			continue
		}
		scale, ok := integer(div.Y)
		if !ok || scale < 2 || scale > 1<<29 {
			continue
		}
		a := loadedField(div.X)
		if a == nil || field(a) == "" || !types.Identical(a.X.Type(), types.NewPointer(t)) || !f.returns(call) {
			continue
		}
		typ, ok := div.X.Type().Underlying().(*types.Basic)
		if !ok || typ.Info()&types.IsInteger == 0 || f.p.TypesSizes.Sizeof(typ) < 4 {
			continue
		}
		key := field(a)
		r := f.finding("integer-display", "function", "integer division before formatting may discard a remainder", div.Pos())
		r.Evidence = []string{fmt.Sprintf("%s / %d → fmt.Sprintf → return", key, scale)}
		r.body = fmt.Sprintf(`
 a := %[1]s(%[2]s{%[3]s: %[4]d})
 b := %[1]s(%[2]s{%[3]s: %[5]d})
 next := %[1]s(%[2]s{%[3]s: %[6]d})
 if a == b && b != next { t.Errorf("GOPROOF_WITNESS %[3]s=%[4]d and %[5]d both display %%q", b) }
 `, f.decl.Name.Name, t.Obj().Name(), key, scale, scale*2-1, scale*2)
		return &r
	}
	return nil
}

// Missing tuple components are definite local discards. An escaping handle
// or a deferred closure is left unresolved, never assumed to be a leak.
func (f function) discarded(c *ssa.Call, index int, rule, reason string) *Finding {
	if _, ok := c.Type().(*types.Tuple); !ok {
		return nil
	}
	for _, u := range *c.Referrers() {
		x, ok := u.(*ssa.Extract)
		if !ok {
			return nil
		}
		if x.Index == index && len(*x.Referrers()) > 0 {
			return nil
		}
	}
	r := f.finding(rule, "call", reason, c.Pos())
	r.Evidence = []string{callee(c)}
	return &r
}

func (report *Report) recordProof(fn *ssa.Function, proof *summary) {
	name := fn.String()
	report.ScalarVerified++
	report.Proved = append(report.Proved, name)
	report.Structural = append(report.Structural, name)
	if proof.checks > 0 {
		if report.IntervalChecks == nil {
			report.IntervalChecks = map[string]int{}
		}
		report.IntervalChecks[name] = proof.checks
	}
	if len(proof.uses) > 0 {
		if report.Reused == nil {
			report.Reused = map[string][]string{}
		}
		report.Reused[name] = proof.uses
	}
}

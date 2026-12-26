package main

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

// Generated properties never enter the signed policy, proof summaries or cache.
type automaticReport struct {
	Via       string   `json:"via,omitempty"`
	Scope     string   `json:"scope"`
	Contracts []string `json:"contracts,omitempty"`
	Rejected  int      `json:"rejected"`
}

func autoEligible(p *packages.Package, f *ast.FuncDecl) bool {
	if f.Body == nil || f.Recv != nil || f.Type.TypeParams != nil || f.Name.Name == "_" {
		return false
	}
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	if sig.Results().Len() != 1 || sig.Params().Len() == 0 {
		return false
	}
	for _, tuple := range []*types.Tuple{sig.Params(), sig.Results()} {
		for v := range tuple.Variables() {
			b, ok := v.Type().Underlying().(*types.Basic)
			if !ok || b.Info()&(types.IsBoolean|types.IsInteger) == 0 {
				return false
			}
		}
	}
	return true
}

func hypotheses(p *packages.Package, f *ast.FuncDecl) []clause {
	fn := p.TypesInfo.Defs[f.Name].(*types.Func)
	sig := fn.Signature()
	output := sig.Results().At(0)
	name := output.Name()
	if name == "" {
		name = "result"
	}
	var cs []clause
	add := func(pred string) {
		e, err := parser.ParseExpr(pred)
		if err != nil {
			reject("invalid generated property: %v", err)
		}
		cs = append(cs, clause{expr: e, text: "proof:ensures " + pred})
	}
	if isBool(output.Type()) {
		// Try envelopes for the accepted inputs, including constants that
		// occur in exclusions. The solver decides which bounds really hold.
		if sig.Params().Len() == 2 && len(f.Body.List) == 1 {
			// For a mask containment test, accepting zero requires a zero mask.
			ret, ok := f.Body.List[0].(*ast.ReturnStmt)
			if !ok || len(ret.Results) != 1 {
				return nil
			}
			eq, ok := ast.Unparen(ret.Results[0]).(*ast.BinaryExpr)
			if !ok || eq.Op != token.EQL {
				return nil
			}
			mask, ok := ast.Unparen(eq.Y).(*ast.Ident)
			and, isAnd := ast.Unparen(eq.X).(*ast.BinaryExpr)
			if !ok || !isAnd || and.Op != token.AND {
				return nil
			}
			a, b := sig.Params().At(0), sig.Params().At(1)
			if p.TypesInfo.ObjectOf(mask) == a {
				a, b = b, a
			}
			if p.TypesInfo.ObjectOf(mask) == b && types.Identical(a.Type(), b.Type()) && a.Name() != "_" {
				add("!" + name + " || (" + a.Name() + " != 0 || " + b.Name() + " == 0)")
			}
			return cs
		}
		if sig.Params().Len() != 1 {
			return nil
		}
		input := sig.Params().At(0)
		if isBool(input.Type()) || input.Name() == "" || input.Name() == "_" {
			return nil
		}
		guard := "!" + name
		// When the switch lists exceptions, infer bounds for rejected inputs.
		if len(f.Body.List) > 0 {
			if sw, ok := f.Body.List[0].(*ast.SwitchStmt); ok {
				for _, stmt := range sw.Body.List {
					c := stmt.(*ast.CaseClause)
					if c.List == nil || len(c.Body) != 1 {
						continue
					}
					if r, ok := c.Body[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
						if k := p.TypesInfo.Types[r.Results[0]].Value; k != nil && !constant.BoolVal(k) {
							guard = name
						}
					}
					break
				}
			}
		}
		var limits []int64
		masked := false
		ast.Inspect(f.Body, func(n ast.Node) bool {
			if bin, ok := n.(*ast.BinaryExpr); ok && bin.Op == token.AND {
				masked = true
			}
			if len(limits) >= 1024 {
				return false
			}
			if e, ok := n.(ast.Expr); ok {
				if c := p.TypesInfo.Types[e].Value; c != nil && c.Kind() == constant.Int {
					if k, ok := constant.Int64Val(c); ok {
						limits = append(limits, k)
					}
					return false
				}
			}
			return true
		})
		if len(limits) > 0 {
			lo, hi := integerBounds(p, input.Type())
			if k := slices.Min(limits); !lo.IsInt64() || k > lo.Int64() {
				add(guard + " || " + input.Name() + " >= " + strconv.FormatInt(k, 10))
			}
			if k := slices.Max(limits); !hi.IsInt64() || k < hi.Int64() {
				op := " <= "
				if masked && k > 0 && k&(k-1) == 0 {
					op = " < "
				}
				add(guard + " || " + input.Name() + op + strconv.FormatInt(k, 10))
			}
		}
		return cs
	}
	if output.Type().Underlying().(*types.Basic).Info()&types.IsUnsigned == 0 {
		add(name + " >= 0")
		add(name + " <= 0")
	}
	var choices []string
	for v := range sig.Params().Variables() {
		if !types.Identical(v.Type(), output.Type()) || v.Name() == "_" || v.Name() == "" {
			continue
		}
		add(name + " >= " + v.Name())
		add(name + " <= " + v.Name())
		choices = append(choices, name+" == "+v.Name())
		if len(choices) == 3 {
			break
		}
	}
	if len(choices) > 1 {
		add(strings.Join(choices, " || "))
	}
	return cs
}

func (o options) autoVerify(p *packages.Package, f *ast.FuncDecl, name string) (r result) {
	a := &automaticReport{Scope: "safety"}
	r = result{Function: name, Auto: a}
	defer recoverUnsupported(&r)
	if o.extended && !autoEligible(p, f) {
		return o.extendedSafety(p, f, name)
	}
	check := func(cs []clause) result {
		x := verifyMode(p, f, name, cs, o.solver, o.timeout, nil, o.cross, false, o.plan)
		x.Auto = a
		return x
	}
	// A guard panic can mask an overflow on a different path. Search a
	// short prefix first, using the same ordered obligations. Only a
	// concrete counterexample can leave this pass; absence proves nothing.
	if o.plan != nil && productLoop(f) {
		probe := *o.plan
		probe.overflowOnly = true
		if probe.unroll == 0 || probe.unroll > 2 {
			probe.unroll = 2
		}
		x := verifyMode(p, f, name, nil, o.solver, min(o.timeout, time.Second), nil, o.cross, false, &probe)
		if x.Status == "FAILED" && strings.Contains(x.Reason, " overflow ") {
			a.Scope = "overflow-review"
			x.Auto = a
			return x
		}
	}
	// No inferred preconditions. A failing guess must never hide a real fault.
	safety := check(nil)
	// Retry an exhausted default budget only to search for a concrete
	// overflow. Never turn a bounded search into a safety proof.
	if safety.Status == "UNKNOWN" && strings.HasPrefix(safety.Reason, "unsupported loop beyond ") && o.plan != nil && (o.plan.unroll == 0 || o.plan.unroll == 16) && productLoop(f) {
		probe := *o.plan
		probe.overflowOnly = true
		probe.unroll = 32
		x := verifyMode(p, f, name, nil, o.solver, min(o.timeout, time.Second), nil, o.cross, false, &probe)
		if x.Status == "FAILED" && strings.Contains(x.Reason, " overflow ") {
			x.Auto = a
			safety = x
		}
	}
	if safety.Status == "FAILED" {
		switch {
		case safety.Reason == "unrecovered panic":
			a.Scope = "explicit-panic-review"
		case strings.Contains(safety.Reason, " overflow "):
			a.Scope = "overflow-review"
		}
		return safety
	}
	if safety.Status == "UNKNOWN" && safety.Reason != "no properties to check" {
		return safety
	}
	cs := hypotheses(p, f)
	if len(cs) > 0 && isBool(p.TypesInfo.Defs[f.Name].Type().(*types.Signature).Results().At(0).Type()) {
		// Require a witness for the antecedent shared by this group.
		pred := cs[0].expr.(*ast.BinaryExpr).X
		probe := clause{expr: pred, text: "proof:ensures " + render(pred)}
		witness := check([]clause{probe})
		if witness.Status != "FAILED" || witness.Reason != probe.text {
			return safety
		}
	}
	for len(cs) > 0 {
		x := check(cs)
		if x.Status == "VERIFIED" {
			a.Scope = "safety+postconditions"
			for _, c := range cs {
				a.Contracts = append(a.Contracts, c.text)
			}
			return x
		}
		if x.Status != "FAILED" {
			return x
		}
		i := slices.IndexFunc(cs, func(c clause) bool { return c.text == x.Reason })
		if i < 0 {
			return x
		}
		cs = slices.Delete(cs, i, i+1)
		a.Rejected++
	}
	return safety
}

func productLoop(f *ast.FuncDecl) bool {
	found := false
	ast.PreorderStack(f.Body, nil, func(n ast.Node, stack []ast.Node) bool {
		if found {
			return false
		}
		switch op := n.(type) {
		case *ast.BinaryExpr:
			if op.Op != token.MUL {
				return true
			}
		case *ast.AssignStmt:
			if op.Tok != token.MUL_ASSIGN {
				return true
			}
		default:
			return true
		}
		for _, a := range stack {
			switch a.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				found = true
			}
		}
		return !found
	})
	return found
}

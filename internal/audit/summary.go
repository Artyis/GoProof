package audit

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// A complete summary proves safety subject to its recorded requirements.
// Only a summary with no remaining requirements is unconditional. Neither
// termination nor application contracts follow from this check.
type summary struct {
	fields           []fieldCondition
	reusedConditions bool
	keys             map[int]bool
	output           *resultBounds
	identity         *ssa.Parameter
	conditions       []condition
	checks           int
	requires         map[int]bool
	returnsPointer   bool
	reason           string
	uses             []string
}
type summaries struct {
	active   map[*ssa.Function]bool
	proofs   map[*ssa.Function]*summary
	sizes    types.Sizes
	literals map[types.Object]int64
}

func (memo summaries) check(fn *ssa.Function) *summary {
	if done := memo.proofs[fn]; done != nil {
		return done
	}
	// A re-entrant call is unresolved until recursion has a separate proof.
	memo.proofs[fn] = &summary{reason: "recursive call"}
	result := &summary{requires: map[int]bool{}}
	defer func() { memo.proofs[fn] = result }()
	decl, _ := fn.Syntax().(*ast.FuncDecl)
	_, literal := fn.Syntax().(*ast.FuncLit)
	bound := strings.HasPrefix(fn.Synthetic, "bound method wrapper for ")
	concrete := (decl != nil || literal) && fn.Synthetic == "" || bound
	for owner := fn.Parent(); owner != nil; owner = owner.Parent() {
		if owner.Signature.TypeParams().Len() != 0 || owner.Signature.RecvTypeParams().Len() != 0 {
			concrete = false
		}
	}
	if !concrete || len(fn.Blocks) == 0 || fn.Signature.TypeParams().Len() != 0 || fn.Signature.RecvTypeParams().Len() != 0 {
		result.reason = "no concrete SSA body"
		return result
	}
	if decl != nil && decl.Doc != nil {
		for _, line := range decl.Doc.List {
			if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(line.Text, "//")), "proof:") {
				result.reason = "contract requires symbolic verification"
				return result
			}
		}
	}
	// Build dependency summaries before computing memory facts.
	for _, block := range fn.Blocks {
		for _, op := range block.Instrs {
			if call, ok := op.(*ssa.Call); ok {
				if child := call.Common().StaticCallee(); child != nil && len(child.Blocks) > 0 {
					memo.check(child)
				}
			}
		}
	}
	return memo.validate(fn, result, nil)
}

// Context-specific validation always gets a fresh result. Never publish an
// assumption about a caller's interface payload as a reusable summary.
func (memo summaries) validate(fn *ssa.Function, result *summary, env bindings) *summary {
	return memo.validateAt(fn, result, env, emptyMemory())
}
func (memo summaries) validateAt(fn *ssa.Function, result *summary, env bindings, initial memory) *summary {
	in := incoming(fn, memo, initial, false)
	seenReturn, allNonNil := false, true
	for _, block := range fn.Blocks {
		m, ok := in[block]
		if !ok {
			continue
		}
		m = m.clone()
		var bounds *intervals
		ranges := func() *intervals {
			if bounds == nil {
				bounds = newIntervals(block, memo)
			}
			return bounds
		}
		for _, op := range block.Instrs {
			if ret, ok := op.(*ssa.Return); ok {
				if len(ret.Results) == 1 {
					result.joinResult(ret.Results[0], ranges(), !seenReturn)
				}
				seenReturn = true
				allNonNil = allNonNil && len(ret.Results) == 1 && m.known(ret.Results[0])
			}
			if why := memo.instruction(op, result, m, env, ranges); why != "" {
				result.reason = why
				return result
			}
			if _, phi := op.(*ssa.Phi); !phi {
				m.step(op, memo)
			}
		}
	}
	if !result.feasible(memo) {
		result.reason = "inconsistent input constraints"
		return result
	}
	result.returnsPointer = seenReturn && allNonNil
	return result
}
func (memo summaries) instruction(op ssa.Instruction, r *summary, m memory, env bindings, ranges func() *intervals) string {
	switch x := op.(type) {
	// Building a closure evaluates the binding operands, not the body.
	// Its body must be checked separately whenever it is invoked.
	case *ssa.MakeClosure, *ssa.Return, *ssa.Jump, *ssa.If, *ssa.Phi, *ssa.Field, *ssa.Extract, *ssa.MakeInterface, *ssa.Alloc, *ssa.DebugRef:
		return ""
	case *ssa.TypeAssert:
		if x.CommaOk {
			return ""
		}
	case *ssa.Convert:
		if ranges().fits(x.X, x.Type(), false) {
			r.checks++
			return ""
		}
	case *ssa.ChangeInterface:
		return ""
	case *ssa.ChangeType:
		if types.Identical(x.X.Type().Underlying(), x.Type().Underlying()) {
			return ""
		}
	case *ssa.FieldAddr:
		if m.require(x.X, r) {
			return ""
		}
	case *ssa.UnOp:
		switch x.Op {
		case token.SUB:
			if ranges().fits(x.X, x.Type(), true) {
				r.checks++
				return ""
			}
		case token.NOT, token.XOR:
			return ""
		case token.MUL:
			if m.require(x.X, r) {
				return ""
			}
		}
		return "unchecked unary " + x.Op.String()
	case *ssa.MakeMap:
		if x.Reserve == nil {
			return ""
		}
		if count, ok := integer(x.Reserve); ok && count >= 0 && count <= 1024 {
			return ""
		}
	case *ssa.MapUpdate:
		if r.key(x.Key) && m.require(x.Map, r) {
			return ""
		}
	case *ssa.Store:
		if m.require(x.Addr, r) {
			return ""
		}
	case *ssa.BinOp:
		switch x.Op {
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM:
			if r.arithmetic(ranges(), x) {
				r.checks++
				return ""
			}
		case token.EQL, token.NEQ:
			if nilValue(x.X) || nilValue(x.Y) || safeKey(x.X.Type()) {
				return ""
			}
		case token.LSS, token.GTR, token.LEQ, token.GEQ, token.AND, token.OR, token.XOR, token.AND_NOT:
			return ""
		}
		return "unchecked binary " + x.Op.String()
	case *ssa.Lookup:
		if _, ok := x.X.Type().Underlying().(*types.Map); ok && r.key(x.Index) {
			return ""
		}
	case *ssa.Index, *ssa.IndexAddr:
		var base, index ssa.Value
		switch a := op.(type) {
		case *ssa.Index:
			base, index = a.X, a.Index
		case *ssa.IndexAddr:
			base, index = a.X, a.Index
		}
		if _, ptr := base.Type().Underlying().(*types.Pointer); ptr && !m.require(base, r) {
			break
		}
		if r.index(ranges(), base, index) {
			r.checks++
			return ""
		}
	case *ssa.Slice:
		if _, ptr := x.X.Type().Underlying().(*types.Pointer); ptr && !m.require(x.X, r) {
			break
		}
		if r.slice(ranges(), x) {
			r.checks++
			return ""
		}
	case *ssa.MakeSlice:
		if ranges().makeSlice(x) {
			r.checks++
			return ""
		}
	case *ssa.Call:
		if builtin, ok := x.Common().Value.(*ssa.Builtin); ok {
			switch builtin.Name() {
			case "append":
				if ranges().appendSafe(x) {
					r.checks++
					return ""
				}
			case "delete":
				if args := x.Common().Args; len(args) == 2 && r.key(args[1]) {
					return ""
				}
			case "copy", "clear":
				return ""
			case "len", "cap", "min", "max", "real", "imag", "complex":
				return ""
			}
			return "unsupported builtin " + builtin.Name()
		}
		env = m.environment(env)
		edges, complete := dispatch(x.Common(), env)
		if !complete {
			return "dynamic call"
		}
		for _, e := range edges {
			target := e.target
			if model, ok := modelAt(e, env, x, ranges); ok {
				if model.needsFirst && (len(e.args) == 0 || !m.require(e.args[0], r)) {
					if !model.derefsFirst {
						return "unchecked destination to " + model.name
					}
					return "unchecked receiver to " + model.name
				}
				r.uses = append(r.uses, model.name)
				continue
			}
			if len(target.Blocks) == 0 {
				return "external call " + target.String()
			}
			_, directClosure := x.Common().Value.(*ssa.MakeClosure)
			child := memo.atCall(e, env, m, directClosure)
			if x.Common().StaticCallee() == nil || len(e.bindings) > 0 || child != memo.proofs[target] {
				r.reusedConditions = true
			}
			if child.reason != "" {
				return "unproved call " + target.String()
			}
			if len(child.fields)+len(child.conditions)+len(child.requires)+len(child.keys) > 0 {
				r.reusedConditions = true
			}
			for _, req := range child.fields {
				loc, ok := req.bind(m, e.args)
				if !ok || !m.requireField(loc, r) {
					return "unchecked field to " + target.String() + ": " + req.label
				}
			}
			for _, req := range child.conditions {
				bound, ok := req.bind(ranges(), e.args)
				if !ok || !r.need(ranges(), bound) {
					return "unchecked precondition to " + target.String() + ": " + req.String()
				}
			}
			for i := range child.keys {
				if i >= len(e.args) || !r.key(e.args[i]) {
					return "unchecked map key to " + target.String()
				}
			}
			for i := range child.requires {
				if i >= len(e.args) || !m.require(e.args[i], r) {
					return "unchecked pointer argument to " + target.String()
				}
			}
			r.uses = append(r.uses, target.String())
		}
		return ""
	}
	return fmt.Sprintf("unchecked %T", op)
}
func nilValue(v ssa.Value) bool {
	c, ok := v.(*ssa.Const)
	return ok && c.IsNil()
}

// An interface comparison, including through a containing struct, may panic
// when the dynamic value is not comparable.
func safeKey(t types.Type) bool {
	switch a := t.Underlying().(type) {
	case *types.Basic, *types.Pointer, *types.Chan:
		return true
	case *types.Array:
		return safeKey(a.Elem())
	case *types.Struct:
		for field := range a.Fields() {
			if !safeKey(field.Type()) {
				return false
			}
		}
		return true
	}
	return false
}

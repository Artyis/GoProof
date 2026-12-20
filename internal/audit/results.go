package audit

import (
	"go/types"
	"math/big"

	"golang.org/x/tools/go/ssa"
)

// A postcondition is joined across all normal returns. It applies only
// to the result value, never to mutable memory reachable through it.
type resultBounds struct {
	kind   string
	lo, hi *big.Int
}

func (r *summary) joinResult(v ssa.Value, a *intervals, first bool) {
	p, _ := v.(*ssa.Parameter)
	if first {
		r.identity = p
	} else if r.identity != p {
		r.identity = nil
	}
	var t term
	kind := ""
	switch b := v.Type().Underlying().(type) {
	case *types.Basic:
		switch {
		case b.Info()&types.IsInteger != 0:
			t = a.value(v)
		case b.Info()&types.IsString != 0:
			kind = "len"
			t = a.measure(v, "len")
		default:
			return
		}
	case *types.Slice:
		kind = "len"
		t = a.measure(v, "len")
	default:
		return
	}
	lo, hi := a.upper(zeroTerm, t), a.upper(t, zeroTerm)
	if lo == nil || hi == nil || lo.Neg(lo).Cmp(hi) > 0 {
		r.output = nil
		return
	}
	if first {
		r.output = &resultBounds{kind, lo, hi}
		return
	}
	if r.output == nil {
		return
	}
	if lo.Cmp(r.output.lo) < 0 {
		r.output.lo = lo
	}
	if hi.Cmp(r.output.hi) > 0 {
		r.output.hi = hi
	}
}

func (a *intervals) applyResult(call *ssa.Call, t term) {
	callee := call.Common().StaticCallee()
	proof := a.proofs[callee]
	if proof == nil || proof.failure(callee) != "" {
		return
	}
	if out := proof.output; out != nil && out.kind == t.measure {
		a.span(t, out.lo, out.hi)
	}
	if proof.identity != nil {
		arg := call.Common().Args[paramIndex(proof.identity)]
		var actual term
		if t.measure == "" {
			actual = a.value(arg)
		} else {
			actual = a.measure(arg, t.measure)
		}
		a.equal(t, actual, new(big.Int))
	}
}

func (r *summary) guarantees(fn *ssa.Function, sizes types.Sizes) []string {
	if fn.Signature.Results().Len() != 1 || r.failure(fn) != "" {
		return nil
	}
	var out []string
	if r.identity != nil {
		out = append(out, "result = "+termName(term{value: r.identity}))
	}
	if r.returnsPointer {
		out = append(out, "result != nil")
	}
	if q := r.output; q != nil {
		name := "result"
		typ := fn.Signature.Results().At(0).Type()
		if q.kind == "len" {
			name = "len(result)"
			typ = types.Typ[types.Int]
		}
		lo, hi := limits(sizes, typ)
		if hi == nil {
			return out
		}
		if q.kind == "len" {
			lo = new(big.Int)
		}
		if q.lo.Cmp(lo) > 0 {
			out = append(out, name+" >= "+q.lo.String())
		}
		if q.hi.Cmp(hi) < 0 {
			out = append(out, name+" <= "+q.hi.String())
		}
	}
	return out
}

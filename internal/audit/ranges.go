package audit

import (
	"go/token"
	"go/types"
	"math/big"

	"golang.org/x/tools/go/ssa"
)

// Facts on the successful edge are about immutable string values only.
func (a *intervals) stringGuard(cond ssa.Value, truth bool) {
	if neg, ok := cond.(*ssa.UnOp); ok && neg != nil && neg.Op == token.NOT {
		cond, truth = neg.X, !truth
	}
	call, ok := cond.(*ssa.Call)
	if a == nil || !truth || !ok || call == nil {
		return
	}
	c := call.Common()
	switch externalName(c.StaticCallee()) {
	case "strings.HasPrefix", "strings.HasSuffix", "strings.Contains":
		a.add(a.measure(c.Args[1], "len"), a.measure(c.Args[0], "len"), new(big.Int))
	}
}

func (a *intervals) stringResult(c *ssa.Call, x term) {
	if a == nil || c == nil {
		return
	}
	call := c.Common()
	switch externalName(call.StaticCallee()) {
	case "strings.TrimSpace", "strings.TrimPrefix", "strings.TrimSuffix", "strings.TrimLeft", "strings.TrimRight", "strings.Trim":
		a.add(x, a.measure(call.Args[0], "len"), new(big.Int))
	case "strconv.Itoa":
		a.span(x, big.NewInt(1), big.NewInt(20))
	}
}

// The gc/amd64 model uses at most 48 heap address bits. This model
// assumes Go-managed strings, excluding unsafe headers and allocation
// failure. Keep the heap ceiling local to the concatenation check.
func (a *intervals) concat(op *ssa.BinOp) bool {
	if a == nil || op == nil || op.X == nil || op.Y == nil {
		return false
	}
	_, maxInt := limits(a.sizes, types.Typ[types.Int])
	if maxInt == nil {
		return false
	}
	sum := new(big.Int)
	for _, v := range []ssa.Value{op.X, op.Y} {
		n := a.upper(a.measure(v, "len"), zeroTerm)
		if n == nil {
			return false
		}
		if a.sizes == types.SizesFor("gc", "amd64") && n.Cmp(big.NewInt(1<<48)) > 0 {
			n = big.NewInt(1 << 48)
		}
		sum.Add(sum, n)
	}
	return sum.Cmp(maxInt) <= 0
}

// Bound the result without using the result's own machine range to
// justify its operands. All divisions below have a positive divisor.
func (a *intervals) computed(op *ssa.BinOp, x term) {
	if a == nil || op == nil {
		return
	}
	n, ok := integer(op.Y)
	if !ok {
		return
	}
	switch op.Op {
	case token.AND:
		if n >= 0 {
			a.span(x, new(big.Int), big.NewInt(n))
		}
	case token.REM, token.QUO:
		if n <= 0 {
			return
		}
		v := a.value(op.X)
		lo, hi := a.upper(zeroTerm, v), a.upper(v, zeroTerm)
		if lo == nil || hi == nil {
			return
		}
		lo.Neg(lo)
		if op.Op == token.QUO {
			d := big.NewInt(n)
			a.span(x, lo.Quo(lo, d), hi.Quo(hi, d))
		} else {
			lower, upper := int64(1-n), n-1
			if lo.Sign() >= 0 {
				lower = 0
			}
			if hi.Sign() <= 0 {
				upper = 0
			}
			a.span(x, big.NewInt(lower), big.NewInt(upper))
		}
	}
}

func (a *intervals) extrema(c *ssa.Call, x term) {
	if a == nil || c == nil {
		return
	}
	b, ok := c.Common().Value.(*ssa.Builtin)
	if !ok || (b.Name() != "min" && b.Name() != "max") {
		return
	}
	// min <= every argument and max >= every argument. The opposite
	// bound must hold for all alternatives.
	var bound *big.Int
	for _, arg := range c.Common().Args {
		v := a.value(arg)
		var d *big.Int
		if b.Name() == "min" {
			a.add(x, v, new(big.Int))
			d = a.upper(zeroTerm, v)
		} else {
			a.add(v, x, new(big.Int))
			d = a.upper(v, zeroTerm)
		}
		if d == nil {
			return
		}
		if bound == nil || d.Cmp(bound) > 0 {
			bound = d
		}
	}
	if b.Name() == "min" {
		a.add(zeroTerm, x, bound)
	} else {
		a.add(x, zeroTerm, bound)
	}
}

// A nonnegative byte index is strictly below len(s). Searching for a
// string is different: LastIndex(s, "") is exactly len(s).
func (a *intervals) searchResult(c *ssa.Call, x term) {
	if a == nil || c == nil {
		return
	}
	call := c.Common()
	name := externalName(call.StaticCallee())
	var delta int64
	switch name {
	case "strings.Compare":
		a.span(x, big.NewInt(-1), big.NewInt(1))
		return
	case "strings.IndexByte", "strings.LastIndexByte", "strings.IndexRune", "strings.IndexAny", "strings.LastIndexAny":
		delta = -1
	case "strings.Index", "strings.LastIndex":
	default:
		return
	}
	a.span(x, big.NewInt(-1), nil)
	a.add(x, a.measure(call.Args[0], "len"), big.NewInt(delta))
}

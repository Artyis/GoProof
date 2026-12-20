package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"math/big"
)

var bitOps = map[token.Token]string{
	token.AND: "bvand", token.OR: "bvor", token.XOR: "bvxor", token.AND_NOT: "bvand",
	token.SHL: "bvshl", token.SHR: "bvlshr",
}

// Use machine-width vectors only for the bit operation. The surrounding
// arithmetic and contract expressions still use mathematical integers.
func (v *engine) bitwise(e ast.Expr, op token.Token, a, b value, s state) value {
	t := v.concrete(v.pkg.TypesInfo.TypeOf(e))
	lo, hi := integerBounds(v.pkg, t)
	w := int(v.pkg.TypesSizes.Sizeof(t) * 8)
	signed := lo.Sign() < 0
	vec := func(x string) string { return fmt.Sprintf("((_ int2bv %d) %s)", w, x) }
	x := vec(a.integer())
	if op == token.XOR && b.term == "" {
		x = "(bvnot " + x + ")"
	} else {
		y := b.integer()
		fn := bitOps[op]
		if op == token.SHL || op == token.SHR {
			v.fail(s.path, "(< "+y+" 0)", v.location(e)+" negative shift count")
			// Converting an oversized count directly to a vector would wrap it.
			y = fmt.Sprintf("(ite (>= %s %d) %d %s)", y, w, w, y)
			if signed && op == token.SHR {
				fn = "bvashr"
			}
		}
		y = vec(y)
		if op == token.AND_NOT {
			y = "(bvnot " + y + ")"
		}
		x = "(" + fn + " " + x + " " + y + ")"
	}
	// A definition keeps unused bit operations out of the feasibility query.
	id := fmt.Sprintf("bits%d", v.seq)
	v.seq++
	term := "(bv2nat " + x + ")"
	// Preserve the absorbing element in integer logic so a zero-mask case
	// need not expand the integer/vector conversion in the solver.
	if op == token.AND {
		term = fmt.Sprintf("(ite (or (= %s 0) (= %s 0)) 0 %s)", a.term, b.term, term)
	}
	fmt.Fprintf(&v.script, "(define-fun %s () Int %s)\n", id, term)
	if !signed {
		return value{term: id}
	}
	return v.bind(value{term: fmt.Sprintf("(ite (> %s %s) (- %s %s) %s)", id, hi, id, new(big.Int).Lsh(big.NewInt(1), uint(w)), id)})
}

// bits.Len and its fixed-width variants return zero for zero.
func (v *engine) bitLength(arg ast.Expr, s state) value {
	x := v.expr(arg, s, nil).integer()
	w := int(v.pkg.TypesSizes.Sizeof(v.pkg.TypesInfo.TypeOf(arg)) * 8)
	term := "0"
	for i := 0; i < w; i++ {
		term = fmt.Sprintf("(ite (>= %s %d) %d %s)", x, uint64(1)<<i, i+1, term)
	}
	return v.bind(value{term: term})
}

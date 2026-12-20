package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
)

func floatWidth(t types.Type) int {
	if t != nil {
		if b, ok := t.Underlying().(*types.Basic); ok {
			switch b.Kind() {
			case types.Float32:
				return 32
			case types.Float64:
				return 64
			}
		}
	}
	return 0
}
func (x value) width() int {
	if x.data != nil {
		return x.data.fp
	}
	return 0
}
func fp(width int, term string) value { return value{term: term, data: &aggregate{fp: width}} }
func fromBits(width int, bits string) value {
	format := "8 24"
	if width == 64 {
		format = "11 53"
	}
	return fp(width, "((_ to_fp "+format+") "+bits+")")
}
func floatConstant(width int, c constant.Value) value {
	if width == 32 {
		n, _ := constant.Float32Val(c)
		return fromBits(32, fmt.Sprintf("#x%08x", math.Float32bits(n)))
	}
	n, _ := constant.Float64Val(c)
	return fromBits(64, fmt.Sprintf("#x%016x", math.Float64bits(n)))
}
func (v *engine) floating(width int, name string, zero bool) value {
	if zero {
		return floatConstant(width, constant.MakeInt64(0))
	}
	bits := types.Uint64
	if width == 32 {
		bits = types.Uint32
	}
	x := v.scalar(types.Typ[bits], fmt.Sprintf("bits%d(%s)", width, name))
	return fromBits(width, fmt.Sprintf("((_ int2bv %d) %s)", width, x.term))
}
func floatOperand(x value, e ast.Expr, width int) value {
	if x.width() == width {
		return x
	}
	lit, ok := ast.Unparen(e).(*ast.BasicLit)
	if !ok || lit.Kind != token.INT && lit.Kind != token.FLOAT {
		reject("expected matching floating-point operands")
	}
	return floatConstant(width, constant.MakeFromLiteral(lit.Value, lit.Kind, 0))
}
func (v *engine) floatOp(n *ast.BinaryExpr, x, y value, code bool) value {
	width := max(x.width(), y.width())
	if !code {
		if _, ok := ast.Unparen(n.X).(*ast.BasicLit); ok && y.width() != 0 {
			width = y.width()
		}
		if _, ok := ast.Unparen(n.Y).(*ast.BasicLit); ok && x.width() != 0 {
			width = x.width()
		}
	}
	a, b := floatOperand(x, n.X, width), floatOperand(y, n.Y, width)
	args := " " + a.term + " " + b.term + ")"
	switch n.Op {
	case token.ADD, token.SUB, token.MUL, token.QUO:
		// Go permits contraction of a product with another operation. Do not
		// assume a particular architecture's fused rounding behavior.
		if code {
			if v.floatArithmetic {
				reject("multiple floating operations may be fused")
			}
			v.floatArithmetic = true
		}
		op := map[token.Token]string{token.ADD: "add", token.SUB: "sub", token.MUL: "mul", token.QUO: "div"}[n.Op]
		return fp(width, "(fp."+op+" RNE"+args)
	case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
		op := map[token.Token]string{token.EQL: "eq", token.NEQ: "eq", token.LSS: "lt", token.GTR: "gt", token.LEQ: "leq", token.GEQ: "geq"}[n.Op]
		term := "(fp." + op + args
		if n.Op == token.NEQ {
			term = "(not " + term + ")"
		}
		return v.bind(value{term: term, boolean: true})
	}
	reject("unsupported floating operator")
	return value{}
}

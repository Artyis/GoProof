package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
)

var operators = map[token.Token]string{
	token.ADD: "+", token.SUB: "-", token.MUL: "*", token.EQL: "=", token.NEQ: "distinct",
	token.LSS: "<", token.LEQ: "<=", token.GTR: ">", token.GEQ: ">=", token.LAND: "and", token.LOR: "or",
}

// A nil env denotes Go code. Contracts use mathematical integers and input snapshots.
func (v *engine) expr(e ast.Expr, s state, env map[string]value) value {
	code := env == nil
	if code {
		tv := v.pkg.TypesInfo.Types[e]
		if tv.Value != nil && tv.Value.Kind() == constant.Int {
			return value{term: numeral(tv.Value.ExactString())}
		}
		if w := floatWidth(tv.Type); w != 0 && tv.Value != nil {
			return floatConstant(w, tv.Value)
		}
	}
	switch n := e.(type) {
	case *ast.ParenExpr:
		return v.expr(n.X, s, env)
	case *ast.Ident:
		if code {
			obj := v.pkg.TypesInfo.ObjectOf(n)
			if x, ok := s.vars[obj]; ok {
				if v.observe != nil {
					v.observe(obj, false, s.path)
				}
				return x
			}
			if _, ok := obj.(*types.Nil); ok {
				return nilValue
			}
			if c, ok := obj.(*types.Const); ok {
				switch c.Val().Kind() {
				case constant.String:
					str := constant.StringVal(c.Val())
					return v.stringValue("", &str)
				case constant.Bool:
					return value{term: c.Val().ExactString(), boolean: true}
				case constant.Int:
					return value{term: numeral(c.Val().ExactString()), boolean: false}
				}
			}
		} else {
			if x, ok := env[n.Name]; ok {
				return x
			}
			if obj, ok := v.pkg.Types.Scope().Lookup(n.Name).(*types.Var); ok {
				if x, ok := s.vars[obj]; ok {
					return x
				}
			}
			if n.Name == "nil" {
				return nilValue
			}
			if n.Name == "true" || n.Name == "false" {
				return value{term: n.Name, boolean: true}
			}
		}
		reject("unknown or unsupported variable %s", n)
	case *ast.BasicLit:
		if n.Kind == token.STRING {
			str, err := strconv.Unquote(n.Value)
			if err != nil {
				reject("invalid string")
			}
			return v.stringValue("", &str)
		}
		if !code && n.Kind == token.FLOAT {
			return floatConstant(64, constant.MakeFromLiteral(n.Value, n.Kind, 0))
		}
		if n.Kind != token.INT && n.Kind != token.CHAR {
			reject("integer literal expected")
		}
		x := constant.MakeFromLiteral(n.Value, n.Kind, 0)
		if x.Kind() != constant.Int {
			reject("invalid integer")
		}
		return value{term: x.ExactString(), boolean: false}
	case *ast.TypeAssertExpr:
		if code {
			y, _ := v.assertType(n, s, false)
			return y
		}
	case *ast.CallExpr:
		return v.call(n, s, env)
	case *ast.StarExpr:
		return v.deref(v.expr(n.X, s, env), s)
	case *ast.SelectorExpr:
		if code {
			if c, ok := v.pkg.TypesInfo.ObjectOf(n.Sel).(*types.Const); ok {
				switch c.Val().Kind() {
				case constant.Bool:
					return value{term: c.Val().ExactString(), boolean: true}
				case constant.Int:
					return value{term: numeral(c.Val().ExactString())}
				case constant.String:
					str := constant.StringVal(c.Val())
					return v.stringValue("", &str)
				}
			}
		}
		x := v.expr(n.X, s, env)
		if v.http != nil && x.data == v.http.request && n.Sel.Name == "ContentLength" {
			v.http.approx = true
		}
		if x.object().nilFlag != "" {
			x = v.deref(x, s)
		}
		return field(x, n.Sel.Name)
	case *ast.SliceExpr:
		return v.slice(n, s, env)
	case *ast.IndexExpr:
		return v.read(v.expr(n.X, s, env), v.expr(n.Index, s, env), s)
	case *ast.CompositeLit:
		if code {
			if v.http != nil {
				if x, ok := v.jsonLiteral(n, s); ok {
					return x
				}
			}
			return v.literal(n, s)
		}
	case *ast.UnaryExpr:
		if n.Op == token.AND && code {
			return v.address(n.X, s)
		}
		x := v.expr(n.X, s, env)
		switch n.Op {
		case token.XOR:
			if code {
				return v.bitwise(e, n.Op, x, value{}, s)
			}
		case token.NOT:
			return v.bind(value{term: "(not " + x.predicate() + ")", boolean: true})
		case token.SUB, token.ADD:
			if x.width() != 0 {
				if n.Op == token.ADD {
					return x
				}
				return fp(x.width(), "(fp.neg "+x.term+")")
			}
			if x.boolean || x.data != nil {
				reject("integer expected")
			}
			if n.Op == token.ADD {
				return x
			}
			return v.arithmetic(e, s, code, "(- "+x.term+")")
		}
	case *ast.BinaryExpr:
		a := v.expr(n.X, s, env)
		right := s
		if n.Op == token.LAND {
			right.path = v.guard(s.path, a.predicate())
		}
		if n.Op == token.LOR {
			right.path = v.guard(s.path, "(not "+a.predicate()+")")
		}
		b := v.expr(n.Y, right, env)
		if a.width() != 0 || b.width() != 0 {
			return v.floatOp(n, a, b, code)
		}
		if a.data != nil && a.data.text || b.data != nil && b.data.text {
			return v.textOp(a, b, n.Op, s, code)
		}
		if a.data != nil || b.data != nil {
			if n.Op != token.EQL && n.Op != token.NEQ {
				reject("invalid aggregate operator")
			}
			if a == nilValue {
				a, b = b, a
			}
			if a.data != nil && b.data != nil && b != nilValue {
				term := v.pointerEqual(a.data, b.data)
				if n.Op == token.NEQ {
					term = "(not " + term + ")"
				}
				return value{term: term, boolean: true}
			}
			if b != nilValue || a.object().nilFlag == "" {
				reject("only comparisons with nil supported")
			}
			if n.Op == token.NEQ {
				return value{term: "(not " + a.data.nilFlag + ")", boolean: true}
			}
			return value{term: a.data.nilFlag, boolean: true}
		}
		if a.boolean != b.boolean {
			reject("incompatible operands")
		}
		if code && bitOps[n.Op] != "" {
			return v.bitwise(e, n.Op, a, b, s)
		}
		op := operators[n.Op]
		term := "(" + op + " " + a.term + " " + b.term + ")"
		switch n.Op {
		case token.LAND, token.LOR:
			a.predicate()
			return v.bind(value{term: term, boolean: true})
		case token.EQL, token.NEQ:
			return v.bind(value{term: term, boolean: true})
		}
		if a.boolean {
			reject("integer operands expected")
		}
		switch n.Op {
		case token.LSS, token.LEQ, token.GTR, token.GEQ:
			if x, err := strconv.ParseUint(a.term, 10, 64); err == nil {
				if y, err := strconv.ParseUint(b.term, 10, 64); err == nil {
					return value{term: strconv.FormatBool(constant.Compare(constant.MakeUint64(x), n.Op, constant.MakeUint64(y))), boolean: true}
				}
			}
			return v.bind(value{term: term, boolean: true})
		case token.ADD, token.SUB, token.MUL:
			return v.arithmetic(e, s, code, term)
		case token.QUO, token.REM:
			if !code {
				reject("division in contracts unsupported")
			}
			return v.divide(e, s, n.Op, a, b)
		}
	}
	reject("unsupported expression %T", e)
	return value{}
}
func (v *engine) location(e ast.Expr) string { return v.pkg.Fset.Position(e.Pos()).String() }
func (v *engine) arithmetic(e ast.Expr, s state, code bool, term string) value {
	x := v.bind(value{term: term, boolean: false})
	if code {
		tv := v.pkg.TypesInfo.Types[e]
		if tv.Value == nil {
			v.fail(s.path, "(not "+v.bounds(tv.Type, x.term)+")", v.location(e)+" overflow "+tv.Type.String())
		}
	}
	return x
}

func (v *engine) divide(e ast.Expr, s state, op token.Token, a, b value) value {
	a.integer()
	b.integer()
	v.fail(s.path, "(= "+b.term+" 0)", v.location(e)+" division by zero")
	// SMT div rounds differently for negatives. Go truncates toward zero.
	q := v.bind(value{term: fmt.Sprintf("(div (abs %s) (abs %s))", a.term, b.term), boolean: false}).term
	signed := fmt.Sprintf("(ite (= (< %s 0) (< %s 0)) %s (- %s))", a.term, b.term, q, q)
	if op == token.REM {
		signed = fmt.Sprintf("(- %s (* %s %s))", a.term, b.term, signed)
	}
	return v.arithmetic(e, s, true, signed)
}

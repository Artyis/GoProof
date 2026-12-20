package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"strconv"
)

func (v *engine) callName(call *ast.CallExpr) string {
	var id *ast.Ident
	switch x := call.Fun.(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	default:
		return ""
	}
	f, ok := v.pkg.TypesInfo.ObjectOf(id).(*types.Func)
	if !ok || f.Pkg() == nil || f.Signature().Recv() != nil {
		return ""
	}
	return f.Pkg().Path() + "." + f.Name()
}

func (v *engine) parseNumber(call *ast.CallExpr, s state) (value, value, bool) {
	fn := v.callName(call)
	switch fn {
	case "strconv.Atoi":
		if v.pkg.TypesSizes.Sizeof(types.Typ[types.Int]) != 8 {
			reject("Atoi requires 64-bit int model")
		}
	case "strconv.ParseInt", "strconv.ParseUint":
		if len(call.Args) != 3 {
			reject("expected decimal parser arguments")
		}
		for i, want := range []int64{10, 64} {
			k := v.pkg.TypesInfo.Types[call.Args[i+1]].Value
			if k == nil || k.Kind() != constant.Int || k.ExactString() != strconv.FormatInt(want, 10) {
				reject("expected base 10 and bitSize 64")
			}
		}
	default:
		return value{}, value{}, false
	}
	x := v.expr(call.Args[0], s, nil)
	a := x.object()
	if !a.text || a.array == "" {
		reject("expected readable decimal string")
	}
	unsigned := fn == "strconv.ParseUint"
	if a.literal != nil {
		var num string
		var err error
		if unsigned {
			n, e := strconv.ParseUint(*a.literal, 10, 64)
			num, err = strconv.FormatUint(n, 10), e
		} else {
			n, e := strconv.ParseInt(*a.literal, 10, 64)
			num, err = strconv.FormatInt(n, 10), e
		}
		return value{term: numeral(num)}, errorValue(strconv.FormatBool(err == nil)), true
	}
	// No uint64 accumulation can overflow before the 20th digit. Longer
	// strings require modelling the order of syntax and range failures.
	v.fail(s.path, "(> "+a.length+" 20)", "decimal input beyond 20 bytes")
	v.checks[len(v.checks)-1].uncertain = true
	num, valid, negative := "0", "true", "false"
	for i := 0; i < 20; i++ {
		active := fmt.Sprintf("(< %d %s)", i, a.length)
		st := s
		st.path = v.guard(s.path, active)
		c := v.read(x, value{term: strconv.Itoa(i)}, st).term
		digit := fmt.Sprintf("(and (<= 48 %s) (<= %s 57))", c, c)
		if i == 0 {
			valid = "(> " + a.length + " 0)"
			if !unsigned {
				negative = "(= " + c + " 45)"
				sign := "(or " + negative + " (= " + c + " 43))"
				digit = "(or " + digit + " (and " + sign + " (> " + a.length + " 1)))"
				active = "(and " + active + " (not " + sign + "))"
			}
		}
		valid = v.bind(value{boolean: true, term: fmt.Sprintf("(and %s (or (<= %s %d) %s))", valid, a.length, i, digit)}).term
		num = v.bind(value{term: fmt.Sprintf("(ite %s (+ (* %s 10) (- %s 48)) %s)", active, num, c, num)}).term
	}
	limit := "18446744073709551615"
	if !unsigned {
		limit = "(ite " + negative + " 9223372036854775808 9223372036854775807)"
	}
	fits := "(<= " + num + " " + limit + ")"
	mag := v.bind(value{term: fmt.Sprintf("(ite %s (ite %s %s %s) 0)", valid, fits, num, limit)}).term
	return v.bind(value{term: fmt.Sprintf("(ite %s (- %s) %s)", negative, mag, mag)}), errorValue("(and " + valid + " " + fits + ")"), true
}

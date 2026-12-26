package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// Go strings are byte sequences. Invalid UTF-8 is permitted. Preserve only
// the length for large literals and concatenations, refusing unknown reads.
func (v *engine) stringValue(name string, literal *string) value {
	if literal == nil {
		n := v.scalar(types.Typ[types.Int], "len("+name+")")
		fmt.Fprintf(&v.script, "(assert (>= %s 0))\n", n.term)
		a := v.array(types.Typ[types.Byte], n.term, name, false)
		a.text = true
		return value{data: a}
	}
	size := strconv.Itoa(len(*literal))
	a := &aggregate{literal: literal, text: true, length: size, capacity: size, elem: types.Typ[types.Byte]}
	if len(*literal) <= 1024 {
		var b strings.Builder
		b.WriteString(strings.Repeat("(store ", len(*literal)))
		b.WriteString("((as const (Array Int Int)) 0)")
		for i, c := range []byte(*literal) {
			fmt.Fprintf(&b, " %d %d)", i, c)
		}
		a.array = b.String()
	}
	return value{data: a}
}
func (v *engine) textOp(a, b value, op token.Token, s state, code bool) value {
	x, y := a.object(), b.object()
	if !x.text || !y.text {
		reject("string operands required")
	}
	if op == token.ADD {
		n := v.bind(value{term: "(+ " + x.length + " " + y.length + ")"})
		if code {
			v.fail(s.path, "(not "+v.bounds(types.Typ[types.Int], n.term)+")", "string length overflow")
		}
		out := &aggregate{text: true, length: n.term, capacity: n.term, elem: types.Typ[types.Byte]}
		// Append a literal only to a fully modeled string. Never invent
		// storage or lose the original witness for a symbolic input.
		if x.array != "" && x.offset == "" && x.label == "" && y.literal != nil && len(*y.literal) <= 128 {
			out.array = x.array
			for i, c := range []byte(*y.literal) {
				out.array = fmt.Sprintf("(store %s (+ %s %d) %d)", out.array, x.length, i, c)
			}
		}
		return value{data: out}
	}
	if (op == token.EQL || op == token.NEQ) && (x.length == "0" || y.length == "0") {
		return v.bind(value{boolean: true, term: "(" + operators[op] + " " + x.length + " " + y.length + ")"})
	}
	if op == token.EQL || op == token.NEQ {
		if y.literal == nil {
			a, b = b, a
		}
		p := v.textMatch(a, b, s, "equal")
		if op == token.NEQ {
			p.term = "(not " + p.term + ")"
		}
		return p
	}
	reject("unsupported string operation")
	return value{}
}

func (v *engine) standardCall(sel *ast.SelectorExpr, n *ast.CallExpr, s state) (value, bool) {
	fn, ok := v.pkg.TypesInfo.ObjectOf(sel.Sel).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return value{}, false
	}
	switch fn.Pkg().Path() + "." + fn.Name() {
	case "sort.IntsAreSorted":
		if fn.Signature().Recv() != nil || len(n.Args) != 1 {
			reject("expected int slice")
		}
		x := v.expr(n.Args[0], s, nil)
		length := x.object().length
		v.checks = append(v.checks, check{fmt.Sprintf("(and %s (> %s 16))", s.path, length), "sortedness exceeds model budget", true})
		term := "(and true"
		for i := 1; i < 16; i++ {
			active := fmt.Sprintf("(< %d %s)", i, length)
			before := s
			before.path = v.guard(s.path, active)
			a := v.read(x, value{term: strconv.Itoa(i - 1)}, before)
			b := v.read(x, value{term: strconv.Itoa(i)}, before)
			term += fmt.Sprintf(" (=> %s (<= %s %s))", active, a.integer(), b.integer())
		}
		return v.bind(value{term: term + ")", boolean: true}), true
	case "math.Abs":
		if len(n.Args) != 1 {
			reject("expected scalar Abs argument")
		}
		x := v.expr(n.Args[0], s, nil)
		if x.width() != 64 {
			reject("expected float64")
		}
		return fp(64, "(fp.abs "+x.term+")"), true
	case "strings.Compare", "strings.Trim", "strings.IndexByte":
		// Evaluate only compile-time constants. In particular, never skip
		// evaluating a call or assume unknown bytes equal a literal.
		if len(n.Args) != 2 {
			reject("expected two string operation arguments")
		}
		a, b := v.pkg.TypesInfo.Types[n.Args[0]].Value, v.pkg.TypesInfo.Types[n.Args[1]].Value
		if a == nil || b == nil || a.Kind() != constant.String {
			reject("expected constant string operation")
		}
		text := constant.StringVal(a)
		if fn.Name() == "IndexByte" {
			k, ok := constant.Uint64Val(constant.ToInt(b))
			if !ok || k > 255 {
				reject("expected constant byte")
			}
			return value{term: numeral(strconv.Itoa(strings.IndexByte(text, byte(k))))}, true
		}
		if b.Kind() != constant.String {
			reject("expected constant string")
		}
		other := constant.StringVal(b)
		if fn.Name() == "Compare" {
			return value{term: numeral(strconv.Itoa(strings.Compare(text, other)))}, true
		}
		trimmed := strings.Trim(text, other)
		return v.stringValue("", &trimmed), true
	case "math/bits.Len", "math/bits.Len8", "math/bits.Len16", "math/bits.Len32", "math/bits.Len64":
		return v.bitLength(n.Args[0], s), true
	case "strings.HasPrefix", "strings.HasSuffix":
		if len(n.Args) != 2 {
			reject("expected two string arguments")
		}
		return v.textMatch(v.expr(n.Args[0], s, nil), v.expr(n.Args[1], s, nil), s, v.callName(n)), true
	case "errors.New":
		v.expr(n.Args[0], s, nil)
		return errorValue("false"), true
	case "errors.Is":
		if v.http != nil {
			if x, ok := v.nilTarget(n, s); ok {
				return x, true
			}
		}
		if len(n.Args) != 2 || v.pkg.TypesInfo.TypeOf(n.Args[1]) != types.Typ[types.UntypedNil] {
			reject("errors.Is only supports a nil target")
		}
		x := v.expr(n.Args[0], s, nil)
		if !x.object().boxed && x != nilValue {
			reject("expected error interface")
		}
		return value{term: x.data.nilFlag, boolean: true}, true
	case "unicode/utf8.RuneStart":
		if len(n.Args) != 1 {
			reject("expected byte")
		}
		x := v.expr(n.Args[0], s, nil).integer()
		return v.bind(value{term: "(or (< " + x + " 128) (>= " + x + " 192))", boolean: true}), true
	case "strconv.Itoa":
		return v.itoa(v.expr(n.Args[0], s, nil).integer()), true
	case "strings.Clone":
		if len(n.Args) != 1 {
			reject("expected string")
		}
		return v.expr(n.Args[0], s, nil), true
	}
	return value{}, false
}

// Compare a literal against bytes at the beginning or end of a string.
// A short input never performs an out-of-range read.
func (v *engine) textMatch(x, y value, s state, mode string) value {
	a, b := x.object(), y.object()
	if !a.text || !b.text || b.literal == nil || len(*b.literal) > 128 {
		reject("string comparison requires a literal up to 128 bytes")
	}
	op := ">="
	if mode == "equal" {
		op = "="
	}
	pred := "(" + op + " " + a.length + " " + b.length + ")"
	s.path = v.guard(s.path, pred)
	for i, c := range []byte(*b.literal) {
		idx := strconv.Itoa(i)
		if mode == "strings.HasSuffix" {
			idx = fmt.Sprintf("(- %s %d)", a.length, len(*b.literal)-i)
		}
		ch := v.read(x, value{term: idx}, s)
		pred = fmt.Sprintf("(and %s (= %s %d))", pred, ch.term, c)
	}
	return v.bind(value{term: pred, boolean: true})
}

// Build canonical decimal bytes right to left. Magnitudes are SMT integers,
// so abs(MinInt) fits. Unused leading digits have negative indices and
// the optional minus sign replaces the leading zero at position zero.
func (v *engine) itoa(x string) value {
	lo, _ := integerBounds(v.pkg, types.Typ[types.Int])
	digits := len(lo.String()) - 1
	magnitude := v.bind(value{term: "(abs " + x + ")"}).term
	length := "1"
	for i := 1; i < digits; i++ {
		length = fmt.Sprintf("(ite (>= %s 1%s) %d %s)", magnitude, strings.Repeat("0", i), i+1, length)
	}
	length = v.bind(value{term: fmt.Sprintf("(+ %s (ite (< %s 0) 1 0))", length, x)}).term
	a := v.array(types.Typ[types.Byte], length, "", true)
	a.text = true
	for i := 0; i < digits; i++ {
		a.array = fmt.Sprintf("(store %s (- %s %d) (+ 48 (mod (div %s 1%s) 10)))", a.array, length, i+1, magnitude, strings.Repeat("0", i))
	}
	a.array = fmt.Sprintf("(store %s (ite (< %s 0) 0 (- 1)) 45)", a.array, x)
	return value{data: a}
}

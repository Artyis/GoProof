package audit

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// Replay bounded concrete witnesses. Unconstrained bytes are zero-filled.
// Only the matching runtime failure confirms the generated input.
func (f function) safetyTest(row *Finding) {
	sig := f.fn.Signature
	if sig.Recv() != nil || sig.Variadic() {
		return
	}
	args := []string{}
	bindings := map[string]string{}
	for param := range sig.Params().Variables() {
		name := param.Name()
		if row.Inputs["nil("+name+")"] == "true" {
			args = append(args, "nil")
			continue
		}
		if size, ok := row.Inputs["len("+name+")"]; ok {
			n, err := strconv.Atoi(size)
			if err != nil || n < 0 || n > 4096 {
				return
			}
			switch t := param.Type().(type) {
			case *types.Basic:
				if t.Kind() != types.String {
					return
				}
				data := make([]byte, n)
				for i := range data {
					if v, ok := row.Inputs[fmt.Sprintf("%s[%d]", name, i)]; ok {
						num, err := strconv.ParseUint(v, 10, 8)
						if err != nil {
							return
						}
						data[i] = byte(num)
					}
				}
				args = append(args, strconv.Quote(string(data)))
			case *types.Slice:
				elem, ok := t.Elem().(*types.Basic)
				if !ok || elem.Info()&(types.IsBoolean|types.IsInteger) == 0 {
					return
				}
				capacity, err := strconv.Atoi(row.Inputs["cap("+name+")"])
				if err != nil || capacity < n || capacity > 4096 {
					return
				}
				var init strings.Builder
				fmt.Fprintf(&init, "func()[]%s{v:=make([]%s,%d);", elem.Name(), elem.Name(), capacity)
				for i := 0; i < capacity; i++ {
					if v, ok := row.Inputs[fmt.Sprintf("%s[%d]", name, i)]; ok {
						fmt.Fprintf(&init, "v[%d]=%s;", i, v)
					}
				}
				fmt.Fprintf(&init, "return v[:%d]}()", n)
				args = append(args, init.String())
			default:
				return
			}
			continue
		}
		b, ok := param.Type().(*types.Basic)
		if !ok {
			return
		}
		x, ok := row.Inputs[param.Name()]
		if !ok {
			return
		}
		if b.Info()&types.IsBoolean != 0 {
			if x != "true" && x != "false" {
				return
			}
		} else if b.Info()&types.IsInteger != 0 {
			if _, err := strconv.ParseInt(x, 10, 64); err != nil {
				if _, err := strconv.ParseUint(x, 10, 64); err != nil {
					return
				}
			}
		} else {
			return
		}
		args = append(args, x)
		bindings[param.Name()] = x
	}
	call := f.decl.Name.Name + "(" + strings.Join(args, ",") + ")"
	if row.Reason == "unrecovered panic" {
		row.imports = `"fmt"`
		row.body = fmt.Sprintf(`
 defer func(){if err:=recover();err!=nil{
 t.Errorf("GOPROOF_WITNESS panic %%s",fmt.Sprint(err))
 }}()
 %s`, call)
		return
	}
	for reason, marker := range map[string]string{"failed type assertion": "interface conversion:", "assignment to entry in nil map": "assignment to entry in nil map", "division by zero": "divide by zero", "nil pointer dereference": "nil pointer dereference", "index out of bounds": "index out of range", "slice bounds out of range": "slice bounds out of range"} {
		if !strings.Contains(row.Reason, reason) {
			continue
		}
		row.imports = "\"fmt\"\n \"strings\""
		row.body = fmt.Sprintf(`
 defer func(){if err:=recover();err!=nil{
 if !strings.Contains(fmt.Sprint(err),%q){panic(err)}
 t.Errorf("GOPROOF_WITNESS %%v",err)
 }}()
 %s`, marker, call)
		return
	}
	if !strings.Contains(row.Reason, "overflow") || len(f.decl.Body.List) != 1 {
		return
	}
	ret, ok := f.decl.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return
	}
	expr, ok := ast.Unparen(ret.Results[0]).(*ast.BinaryExpr)
	if !ok {
		return
	}
	method := map[token.Token]string{token.ADD: "Add", token.SUB: "Sub", token.MUL: "Mul"}[expr.Op]
	if method == "" {
		return
	}
	operand := func(e ast.Expr) string {
		switch x := ast.Unparen(e).(type) {
		case *ast.Ident:
			return bindings[x.Name]
		case *ast.BasicLit:
			if x.Kind == token.INT {
				return x.Value
			}
		}
		return ""
	}
	a, b := operand(expr.X), operand(expr.Y)
	if a == "" || b == "" {
		return
	}
	row.imports = "\"fmt\"\n \"math/big\""
	row.body = fmt.Sprintf(`
 x,_:=new(big.Int).SetString(%q,0)
 y,_:=new(big.Int).SetString(%q,0)
 want:=new(big.Int).%s(x,y)
 got:=%s
 if fmt.Sprint(got)!=want.String(){t.Errorf("GOPROOF_WITNESS %s returned %%v, exact %%v",got,want)}
 `, a, b, method, call, call)
}

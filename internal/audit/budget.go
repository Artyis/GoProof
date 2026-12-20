package audit

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/ssa"
)

// Track the values stored into a by-value request before a direct call.
func request(v ssa.Value) map[string]ssa.Value {
	load, ok := v.(*ssa.UnOp)
	if !ok || load.Op != token.MUL {
		return nil
	}
	local, ok := load.X.(*ssa.Alloc)
	if !ok {
		return nil
	}
	if _, ok := v.Type().Underlying().(*types.Struct); !ok {
		return nil
	}
	out := map[string]ssa.Value{}
	for _, use := range *local.Referrers() {
		if a, ok := use.(*ssa.FieldAddr); ok {
			for _, s := range stores(a) {
				if _, duplicate := out[field(a)]; duplicate {
					return nil
				}
				out[field(a)] = s.Val
			}
		}
	}
	return out
}

func source(n ast.Node) string {
	var b bytes.Buffer
	if format.Node(&b, token.NewFileSet(), n) != nil {
		return ""
	}
	return b.String()
}

func at(root ast.Node, pos token.Pos) ast.Node {
	var hit ast.Node
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil || pos < n.Pos() || pos >= n.End() {
			return false
		}
		if expr, ok := n.(*ast.BinaryExpr); ok && expr.OpPos == pos {
			hit = n
		}
		return true
	})
	return hit
}

// Edit a freshly parsed copy. Never mutate the type-checked package.
func substitute(src string, fields map[string]string) string {
	file, err := parser.ParseFile(token.NewFileSet(), "", "package p; func f(){\n"+src+"\n}", 0)
	if err != nil {
		return ""
	}
	body := file.Decls[0].(*ast.FuncDecl).Body
	astutil.Apply(body, func(c *astutil.Cursor) bool {
		if s, ok := c.Node().(*ast.SelectorExpr); ok {
			if val, ok := fields[s.Sel.Name]; ok {
				expr, err := parser.ParseExpr(val)
				if err != nil {
					return false
				}
				c.Replace(expr)
				return false
			}
		}
		return true
	}, nil)
	code := source(body)
	if len(code) < 2 {
		return ""
	}
	return code[1 : len(code)-1]
}

// Match an actual request consumer with a byte-length guard. Bind each field
// to the corresponding caller value, retaining constants from the call site.
func guard(target *ssa.Function, arg int, values map[string]ssa.Value, payload, system, limit string) (string, token.Pos) {
	if target.Syntax() == nil || arg >= len(target.Params) {
		return "", 0
	}
	for _, b := range target.Blocks {
		for _, ins := range b.Instrs {
			branch, ok := ins.(*ssa.If)
			if !ok {
				continue
			}
			cmp, ok := branch.Cond.(*ssa.BinOp)
			if !ok || cmp.Op != token.GTR {
				continue
			}
			bound := loadedField(cmp.Y)
			if bound == nil || field(bound) != limit {
				continue
			}
			if !reaches(cmp.X, target.Params[arg]) {
				continue
			}
			expr, ok := at(target.Syntax(), cmp.Pos()).(*ast.BinaryExpr)
			if !ok {
				continue
			}
			names := map[string]string{limit: "gpLimit"}
			for k, val := range values {
				if k == payload {
					names[k] = system
					continue
				}
				if n, ok := integer(val); ok {
					names[k] = strconv.FormatInt(n, 10)
				} else if types.Identical(val.Type(), types.Typ[types.String]) {
					names[k] = "gpPrompt"
				}
			}
			used := false
			for _, dep := range dependencies(cmp.X) {
				if a := loadedField(dep); a != nil && field(a) == payload {
					used = true
				}
			}
			if !used {
				continue
			}
			check := substitute("gpCost := "+source(expr.X)+"\ngpRejected := gpCost > "+source(expr.Y), names)
			if check != "" {
				return check, cmp.Pos()
			}
		}
	}
	return "", 0
}

func (f function) budget(call *ssa.Call, target *ssa.Function) *Finding {
	if f.fn.Syntax() == nil || target.Syntax() == nil {
		return nil
	}
	for idx, arg := range call.Call.Args {
		values := request(arg)
		for payload, val := range values {
			if !types.Identical(val.Type(), types.Typ[types.String]) {
				continue
			}
			marshal := containsCall(val, "encoding/json.Marshal")
			if marshal == nil || marshal.Parent() != f.fn || containsCall(marshal, "append") == nil {
				continue
			}
			for _, b := range f.fn.Blocks {
				for _, ins := range b.Instrs {
					cond, ok := ins.(*ssa.BinOp)
					if !ok || cond.Op != token.LEQ || containsCall(cond.X, "len") == nil {
						continue
					}
					clamp := containsCall(cond.Y, "min")
					if clamp == nil || clamp.Pos() > marshal.Pos() {
						continue
					}
					if row := f.fragment(idx, target, values, payload, marshal, cond, clamp); row != nil {
						return row
					}
				}
			}
		}
	}
	return nil
}

// Slice the actual statement sequence that builds the serialized payload.
// A singleton record and strings stand in for external storage and callers.
func (f function) fragment(idx int, target *ssa.Function, values map[string]ssa.Value, payload string, marshal *ssa.Call, cond *ssa.BinOp, clamp *ssa.Call) *Finding {
	var block *ast.BlockStmt
	var loop *ast.RangeStmt
	ast.Inspect(f.decl.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.BlockStmt:
			if n.Pos() < clamp.Pos() && n.End() > marshal.Pos() {
				block = n
			}
		case *ast.RangeStmt:
			if n.Pos() < cond.Pos() && cond.Pos() < n.End() {
				loop = n
			}
		}
		return true
	})
	if block == nil || loop == nil || len(block.List) > 10 {
		return nil
	}
	seq, ok := loop.X.(*ast.Ident)
	if !ok {
		return nil
	}
	item, ok := loop.Value.(*ast.Ident)
	if !ok {
		return nil
	}
	var member, system string
	var limits []string
	var inputFields []string
	base := 0
	var cap int64
	for _, arg := range clamp.Call.Args {
		if n, ok := integer(arg); ok && n > 0 && n <= 65536 {
			cap = n
		}
	}
	if cap == 0 {
		return nil
	}
	for _, v := range dependencies(clamp) {
		if a := loadedField(v); a != nil {
			if types.Identical(v.Type(), types.Typ[types.Int]) {
				limits = append(limits, field(a))
			}
			if types.Identical(v.Type(), types.Typ[types.String]) {
				inputFields = append(inputFields, field(a))
				if ptr, ok := a.X.Type().Underlying().(*types.Pointer); ok {
					if t, ok := ptr.Elem().Underlying().(*types.Struct); ok && base == 0 {
						base = f.seeds[t.Field(a.Field)]
					}
				}
			}
		}
	}
	var lines []string
	for _, stmt := range block.List {
		if stmt.Pos() > marshal.Pos() {
			break
		}
		lines = append(lines, source(stmt))
		ast.Inspect(stmt, func(node ast.Node) bool {
			switch x := node.(type) {
			case *ast.SelectorExpr:
				if source(x.X) == item.Name {
					member = x.Sel.Name
				}
			case *ast.AssignStmt:
				if x.Tok == token.ADD_ASSIGN && x.Pos() > marshal.Pos() && len(x.Lhs) == 1 {
					if id, ok := x.Lhs[0].(*ast.Ident); ok {
						system = id.Name
					}
				}
			}
			return true
		})
	}
	if system == "" || member == "" {
		return nil
	}
	for _, limit := range limits {
		check, guardPos := guard(target, idx, values, payload, system, limit)
		if check == "" {
			continue
		}
		names := map[string]string{limit: "gpLimit"}
		for _, name := range inputFields {
			if name != member {
				names[name] = "gpPrompt"
			}
		}

		fragment := substitute(strings.Join(lines, "\n"), names)
		if fragment == "" {
			continue
		}
		row := f.finding("serialized-budget", "slice", "serialized payload may exceed a downstream size guard", cond.Pos())
		row.Evidence = []string{f.p.Fset.Position(clamp.Pos()).String() + " min → len → append", f.p.Fset.Position(marshal.Pos()).String() + " json.Marshal → " + payload, target.String() + " " + f.p.Fset.Position(guardPos).String()}
		row.imports = "\"strings\"\n \"encoding/json\""
		row.body = fmt.Sprintf(`
 gpPrompt:="sample"
 gpLimit:=%d
 gpBase:=%d
 gpRun:=func(gpBody string)(int,bool){
 %s:=strings.Repeat("b",gpBase)
 %s:=[]struct{%s string}{{gpBody}}
 %s
 %s
 return gpCost,gpRejected
 }
 if _,bad:=gpRun("");bad{t.Skip("baseline exceeds budget")}
 for _,symbol:=range []string{"x","<","\""}{
 for n:=len(gpPrompt)+1;n<=gpLimit;n++{
 cost,bad:=gpRun(gpPrompt+" "+strings.Repeat(symbol,n-len(gpPrompt)-1))
 if bad{t.Errorf("GOPROOF_WITNESS bytes=%%d symbol=%%q base=%%d prompt=%%d cost=%%d limit=%%d",n,symbol,gpBase,len(gpPrompt),cost,gpLimit);return}
 }
 }
 `, cap, base, system, seq.Name, member, fragment, check)
		return &row
	}
	return nil
}

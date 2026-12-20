package audit

import (
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Search only executable prefixes. An unknown predicate, call or side effect
// stops exploration. Failure to find a witness never establishes safety.
type nilInput struct {
	callbacks map[ssa.Value]*ssa.Function
	nonNil    map[ssa.Value]bool // address only, pointee contents unknown
	arg       *ssa.Parameter
	typ       types.Type // typed nil inside an interface, if any
}

func (f function) nilWitness() (*Finding, ssa.Instruction) {
	sig := f.fn.Signature
	if sig.Variadic() || sig.TypeParams().Len() != 0 || sig.RecvTypeParams().Len() != 0 || f.fn.Name() == "init" || f.fn.Name() == "_" {
		return nil, nil
	}
	inputs := []nilInput{{}}
	for _, b := range f.fn.Blocks {
		for _, op := range b.Instrs {
			a, ok := op.(*ssa.TypeAssert)
			if !ok {
				continue
			}
			param, ok := a.X.(*ssa.Parameter)
			if !ok {
				continue
			}
			if _, ok := a.AssertedType.Underlying().(*types.Pointer); !ok {
				continue
			}
			iface, ok := param.Type().Underlying().(*types.Interface)
			if ok && types.Implements(a.AssertedType, iface) && len(inputs) < 16 {
				inputs = append(inputs, nilInput{arg: param, typ: a.AssertedType})
			}
		}
	}
	for _, input := range inputs {
		op := input.fault(f.fn, nil)
		if op == nil {
			continue
		}
		pos := op.Pos()
		if !pos.IsValid() {
			pos = f.decl.Pos()
		}
		row := f.finding("nil-dereference", "zero-input", "", pos)
		row.NilSource = input.source(f.fn, op)
		// This excludes the specific faulting operation only. A complete
		// safety precondition would also have to cover all subsequent paths.
		if p, ok := operand(op).(*ssa.Parameter); ok {
			row.SiteGuard = termName(term{value: p}) + " != nil"
		}
		row.Reason = "nil pointer dereference on concrete input (" + row.NilSource + ")"
		row.Status = "FAILED"
		row.Evidence = []string{op.String()}
		row.Inputs = map[string]string{}
		if input.test(f, &row) {
			return &row, op
		}
	}
	return nil, nil
}

func operand(op ssa.Instruction) ssa.Value {
	var base ssa.Value
	switch x := op.(type) {
	case *ssa.Call:
		c := x.Common()
		if _, builtin := c.Value.(*ssa.Builtin); !builtin && c.StaticCallee() == nil {
			return c.Value
		}
	case *ssa.FieldAddr:
		base = x.X
	case *ssa.UnOp:
		base = x.X
	case *ssa.Store:
		base = x.Addr
	}
	return base
}

// Report the operand that faulted. A nil receiver in the test vector
// need not be the cause if an explicit argument is dereferenced first.
func (input nilInput) source(fn *ssa.Function, op ssa.Instruction) string {
	if c, ok := op.(*ssa.Call); ok {
		if c.Common().IsInvoke() {
			return "nil-interface"
		}
		return "nil-function"
	}
	base := operand(op)
	switch x := base.(type) {
	case *ssa.Parameter:
		if fn.Signature.Recv() != nil && fn.Params[0] == x {
			return "receiver"
		}
		return "argument"
	case *ssa.Extract:
		if a, ok := x.Tuple.(*ssa.TypeAssert); ok && a.X == input.arg && types.Identical(a.AssertedType, input.typ) {
			return "typed-nil"
		}
	case *ssa.TypeAssert:
		return "typed-nil"
	case *ssa.Field:
		return "field"
	case *ssa.UnOp:
		if _, ok := x.X.(*ssa.FieldAddr); ok {
			return "field"
		}
	}
	return "local"
}

// Values tracked here are exactly zero, true, or known non-nil addresses.
// The only mutable objects executed are fresh, zero-initialized stack slots
// whose contents remain zero. No speculative execution past unknown writes.
func (input nilInput) fault(fn *ssa.Function, call func(*ssa.Call, func(ssa.Value) bool)) ssa.Instruction {
	zero := map[ssa.Value]bool{}
	local := map[ssa.Value]bool{}
	for _, p := range fn.Params {
		zero[p] = p != input.arg && !input.nonNil[p]
	}
	isZero := func(v ssa.Value) bool {
		if c, ok := v.(*ssa.Const); ok {
			return c.IsNil()
		}
		return zero[v]
	}
	number := func(v ssa.Value) constant.Value {
		if c, ok := v.(*ssa.Const); ok && c.Value != nil && c.Value.Kind() == constant.Int {
			return c.Value
		}
		if t, ok := v.Type().Underlying().(*types.Basic); ok && t.Info()&types.IsInteger != 0 && isZero(v) {
			return constant.MakeInt64(0)
		}
		return nil
	}
	known := func(v ssa.Value) bool { return isZero(v) || input.nonNil[v] || local[v] || v == input.arg }
	bools := map[ssa.Value]bool{}
	asserted := map[ssa.Value]bool{}
	b := fn.Blocks[0]
	seen := map[*ssa.BasicBlock]bool{}
	for !seen[b] {
		seen[b] = true
		var next *ssa.BasicBlock
		for _, op := range b.Instrs {
			switch x := op.(type) {
			case *ssa.MakeInterface:
				if call == nil || !isZero(x.X) {
					return nil
				}
			case *ssa.Call:
				c := x.Common()
				if b, ok := c.Value.(*ssa.Builtin); ok && (b.Name() == "len" || b.Name() == "cap") && isZero(c.Args[0]) {
					switch c.Args[0].Type().Underlying().(type) {
					case *types.Slice, *types.Map, *types.Chan:
						zero[x] = true
						continue
					}
				}
				if v := operand(x); v != nil && isZero(v) {
					return x
				}
				if call != nil {
					call(x, isZero)
				}
				return nil
			case *ssa.Alloc:
				local[x] = true
			case *ssa.FieldAddr:
				if isZero(x.X) {
					return x
				}
				if !local[x.X] {
					return nil
				}
				local[x] = true
			case *ssa.Field:
				if !isZero(x.X) {
					return nil
				}
				zero[x] = true
			case *ssa.Store:
				if isZero(x.Addr) {
					return x
				}
				if !local[x.Addr] || !isZero(x.Val) {
					return nil
				}
			case *ssa.UnOp:
				if x.Op == token.NOT {
					val, ok := bools[x.X]
					if !ok {
						return nil
					}
					bools[x] = !val
					continue
				}
				if x.Op != token.MUL {
					return nil
				}
				if isZero(x.X) {
					return x
				}
				if !local[x.X] {
					return nil
				}
				zero[x] = true
			case *ssa.TypeAssert:
				if !isZero(x.X) && x.X != input.arg {
					return nil
				}
				if x.X == input.arg && types.IsInterface(x.AssertedType) {
					return nil
				}
				ok := x.X == input.arg && types.Identical(input.typ, x.AssertedType)
				if x.CommaOk {
					asserted[x] = ok
				} else if ok {
					zero[x] = true
				} else {
					return nil
				}
			case *ssa.Extract:
				match, ok := asserted[x.Tuple]
				if !ok {
					return nil
				}
				if x.Index == 1 {
					bools[x] = match
				} else {
					zero[x] = true
				}
			case *ssa.BinOp:
				switch x.Op {
				case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
					if a, b := number(x.X), number(x.Y); a != nil && b != nil {
						bools[x] = constant.Compare(a, x.Op, b)
						continue
					}
				}
				if x.Op != token.EQL && x.Op != token.NEQ {
					return nil
				}
				lhs, rhs := x.X, x.Y
				if nilValue(lhs) {
					lhs, rhs = rhs, lhs
				}
				if !nilValue(rhs) || !known(lhs) {
					return nil
				}
				bools[x] = isZero(lhs) == (x.Op == token.EQL)
			case *ssa.If:
				cond, ok := bools[x.Cond]
				if !ok {
					if c, ok := x.Cond.(*ssa.Const); ok && c.Value != nil && c.Value.Kind() == constant.Bool {
						cond = constant.BoolVal(c.Value)
					} else if !isZero(x.Cond) {
						return nil
					}
				}
				next = b.Succs[1]
				if cond {
					next = b.Succs[0]
				}
			case *ssa.Jump:
				next = b.Succs[0]
			default:
				return nil
			}
		}
		if next == nil {
			return nil
		}
		b = next
	}
	return nil
}

// Reflect produces zero values even for signatures naming dependency-private
// types. A typed nil must keep its dynamic type when passed as an interface.
func (input nilInput) test(f function, row *Finding) bool {
	method := f.fn.Name()
	if recv := f.fn.Signature.Recv(); recv != nil {
		method = "(" + types.TypeString(recv.Type(), func(*types.Package) string { return "" }) + ")." + method
	}
	row.imports = `"fmt"; "reflect"; "strings"`
	var setup strings.Builder
	for i, p := range f.fn.Params {
		key := p.Name()
		if key == "" || key == "_" {
			key = "arg" + strconv.Itoa(i)
		}
		if i == 0 && f.fn.Signature.Recv() != nil {
			key = "receiver"
		}
		row.Inputs[key] = "zero"
		if p != input.arg {
			continue
		}
		ptr, ok := input.typ.(*types.Pointer)
		if !ok {
			return false
		}
		switch elem := ptr.Elem().(type) {
		case *types.Basic:
			if elem.Kind() == types.UnsafePointer {
				return false
			}
		case *types.Named:
			if elem.TypeArgs().Len() != 0 || elem.Obj().Pkg() != f.p.Types && !elem.Obj().Exported() {
				return false
			}
		default:
			return false
		}
		names := map[string]string{}
		typ := types.TypeString(input.typ, func(pkg *types.Package) string {
			if pkg == f.p.Types {
				return ""
			}
			if pkg.Path() == "testing" || pkg.Path() == "strings" || pkg.Path() == "reflect" || pkg.Path() == "fmt" {
				return pkg.Name()
			}
			if names[pkg.Path()] == "" {
				alias := fmt.Sprintf("dep%d", len(names))
				names[pkg.Path()] = alias
				row.imports += "; " + alias + " " + strconv.Quote(pkg.Path())
			}
			return names[pkg.Path()]
		})
		row.Inputs[key] = types.TypeString(input.typ, nil) + "(nil)"
		fmt.Fprintf(&setup, "var typedNil %s\nargs[%d]=reflect.ValueOf(typedNil)\n", typ, i)
	}
	row.body = fmt.Sprintf(`
 target:=reflect.ValueOf(%s)
 args:=make([]reflect.Value,target.Type().NumIn())
 for i:=range args{args[i]=reflect.Zero(target.Type().In(i))}
 %s
 defer func(){
 if e:=recover();e!=nil{
 if !strings.Contains(fmt.Sprint(e),"nil pointer dereference"){panic(e)}
 t.Errorf("GOPROOF_WITNESS %%v",e)
 }
 }()
 target.Call(args)`, method, setup.String())
	return true
}

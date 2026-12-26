package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strconv"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// Try small consecutive slices suggested by a scalar overflow. Seeds are
// guesses only. Require an actual SSA path to the exact function and tuple.
func (o options) reachableOverflow(p *packages.Package, f *ast.FuncDecl, name string) (result, bool) {
	if o.plan == nil || o.plan.graph == nil || p.TypesSizes == nil || p.TypesSizes.Sizeof(types.Typ[types.Int]) != 8 || strconv.IntSize != 64 {
		return result{}, false
	}
	root := o.plan.graph.byFunc[p.TypesInfo.Defs[f.Name].(*types.Func)]
	if root == nil || f.Recv != nil || f.Type.TypeParams != nil {
		return result{}, false
	}
	params := root.fn.Signature().Params()
	if params.Len() < 1 || params.Len() > 3 || !types.Identical(params.At(0).Type(), types.NewSlice(types.Typ[types.Int])) {
		return result{}, false
	}
	for i := 0; i < params.Len(); i++ {
		x := params.At(i)
		if x.Name() == "" || x.Name() == "_" || i > 0 && !types.Identical(x.Type(), types.Typ[types.Int]) {
			return result{}, false
		}
	}
	targets := slices.Clone(root.children)
	for _, c := range root.children {
		if c.pkg == p {
			targets = append(targets, c.children...)
		}
	}
	seen := map[*node]bool{}
	for _, c := range targets {
		if c.pkg != p || seen[c] || !autoEligible(p, c.decl) || !productLoop(c.decl) {
			continue
		}
		cs, err := contracts(c.decl.Doc)
		if err != nil || len(cs) > 0 {
			continue
		}
		args := c.fn.Signature().Params()
		if args.Len() > 2 || params.Len() < args.Len() {
			continue
		}
		seen[c] = true
		if len(seen) > 4 {
			break
		}
		hit := o.autoVerify(p, c.decl, c.Name)
		if len(hit.Inputs) != args.Len() || hit.Status != "FAILED" || hit.Auto == nil || hit.Auto.Scope != "overflow-review" {
			continue
		}
		want := make([]int, args.Len())
		for i := 0; i < args.Len(); i++ {
			x := args.At(i)
			n, e := strconv.Atoi(hit.Inputs[x.Name()])
			if e != nil || !types.Identical(x.Type(), types.Typ[types.Int]) || n <= 0 || int64(n) > 1<<32 {
				break
			}
			want[i] = n
		}
		if slices.Contains(want, 0) {
			continue
		}
		n, k := want[0]+1, want[0]+1
		if len(want) == 2 {
			n, k = want[0], want[1]
		}
		if k > 64 || n < k {
			continue
		}
		key := params.At(0).Name()
		inputs := map[string]string{"len(" + key + ")": strconv.Itoa(k), "cap(" + key + ")": strconv.Itoa(k), "nil(" + key + ")": "false"}
		data := make([]int, k)
		for i := range data {
			data[i] = n - k + i
			inputs[fmt.Sprintf("%s[%d]", key, i)] = strconv.Itoa(data[i])
		}
		values := []any{data}
		if params.Len() == 2 {
			values = append(values, 0)
		}
		if params.Len() == 3 {
			values = append(values, n, k)
		}
		for i := 1; i < len(values); i++ {
			inputs[params.At(i).Name()] = fmt.Sprint(values[i])
		}
		if reaches(root, c, values, want) {
			hit.Inputs = inputs
			hit.Auto.Via = hit.Function
			hit.Function = name
			return hit, true
		}
	}
	return result{}, false
}

// No project code is executed. Unsupported instructions, panics, returns,
// indirect calls and exhausted budgets all discard the candidate.
func reaches(root, target *node, args []any, want []int) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}() // bad type, missing value or invalid index
	prog, _ := ssautil.Packages([]*packages.Package{root.pkg}, ssa.BuildSerially)
	prog.Build()
	fn := prog.FuncValue(root.fn)
	for depth := 0; depth < 3; depth++ {
		if fn == nil || fn.Pkg == nil || fn.Pkg.Pkg != root.pkg.Types || len(fn.FreeVars) != 0 || len(fn.Params) != len(args) {
			return false
		}
		if fn.Object() == target.fn {
			if len(args) != len(want) {
				return false
			}
			for i, x := range want {
				if args[i] != x {
					return false
				}
			}
			return true
		}
		if depth == 2 {
			return false
		}
		env := map[ssa.Value]any{}
		for i, x := range fn.Params {
			env[x] = args[i]
		}
		next, values := prefix(fn, env)
		fn, args = next, values
	}
	return false
}

func prefix(fn *ssa.Function, env map[ssa.Value]any) (*ssa.Function, []any) {
	get := func(x ssa.Value) any {
		if c, ok := x.(*ssa.Const); ok {
			if c.Value == nil {
				panic("nil")
			}
			if c.Value.Kind() == constant.Bool {
				return constant.BoolVal(c.Value)
			}
			n, ok := constant.Int64Val(c.Value)
			if !ok || !types.Identical(c.Type(), types.Typ[types.Int]) {
				panic("unsupported constant")
			}
			return int(n)
		}
		v, ok := env[x]
		if !ok {
			panic("unknown value")
		}
		return v
	}
	integer := func(x ssa.Value) int { return get(x).(int) }
	block := fn.Blocks[0]
	var prev *ssa.BasicBlock
	budget := 4096
	for budget > 0 {
		// Phi nodes read the previous iteration simultaneously.
		phis := map[ssa.Value]any{}
		for _, ins := range block.Instrs {
			x, ok := ins.(*ssa.Phi)
			if !ok {
				break
			}
			phis[x] = get(x.Edges[slices.Index(block.Preds, prev)])
		}
		for x, y := range phis {
			env[x] = y
		}
		var next *ssa.BasicBlock
		for _, ins := range block.Instrs {
			budget--
			if budget < 0 {
				return nil, nil
			}
			switch x := ins.(type) {
			case *ssa.Phi:
			case *ssa.Jump:
				next = block.Succs[0]
			case *ssa.If:
				next = block.Succs[0]
				if !get(x.Cond).(bool) {
					next = block.Succs[1]
				}
			case *ssa.BinOp:
				a, b := integer(x.X), integer(x.Y)
				switch x.Op {
				case token.ADD:
					env[x] = a + b
				case token.SUB:
					env[x] = a - b
				case token.LSS:
					env[x] = a < b
				case token.LEQ:
					env[x] = a <= b
				case token.GEQ:
					env[x] = a >= b
				case token.GTR:
					env[x] = a > b
				case token.EQL:
					env[x] = a == b
				case token.NEQ:
					env[x] = a != b
				default:
					return nil, nil
				}
			case *ssa.MakeSlice:
				n, c := integer(x.Len), integer(x.Cap)
				if !types.Identical(x.Type(), types.NewSlice(types.Typ[types.Int])) || c > 64 {
					return nil, nil
				}
				env[x] = make([]int, n, c)
			case *ssa.Slice:
				a := get(x.X).([]int)
				lo, hi := 0, len(a)
				if x.Max != nil {
					return nil, nil
				}
				if x.Low != nil {
					lo = integer(x.Low)
				}
				if x.High != nil {
					hi = integer(x.High)
				}
				env[x] = a[lo:hi]
			case *ssa.IndexAddr:
				env[x] = &get(x.X).([]int)[integer(x.Index)]
			case *ssa.UnOp:
				if x.Op != token.MUL {
					return nil, nil
				}
				env[x] = *get(x.X).(*int)
			case *ssa.Store:
				*get(x.Addr).(*int) = integer(x.Val)
			case *ssa.MakeMap:
				if !types.Identical(x.Type(), types.NewMap(types.Typ[types.Int], types.NewStruct(nil, nil))) || x.Reserve != nil && (integer(x.Reserve) < 0 || integer(x.Reserve) > 64) {
					return nil, nil
				}
				env[x] = map[int]struct{}{}
			case *ssa.MapUpdate:
				get(x.Map).(map[int]struct{})[integer(x.Key)] = struct{}{}
			case *ssa.Call:
				call := x.Common()
				if b, ok := call.Value.(*ssa.Builtin); ok && b.Name() == "len" {
					switch a := get(call.Args[0]).(type) {
					case []int:
						env[x] = len(a)
					case map[int]struct{}:
						env[x] = len(a)
					default:
						return nil, nil
					}
					continue
				}
				callee := call.StaticCallee()
				if callee == nil || callee.Object() == nil || callee.Signature.Recv() != nil || callee.Signature.TypeParams().Len() != 0 {
					return nil, nil
				}
				args := make([]any, len(call.Args))
				for i, a := range call.Args {
					args[i] = get(a)
				}
				if callee.Object().Pkg().Path() == "sort" && callee.Name() == "IntsAreSorted" {
					env[x] = slices.IsSorted(args[0].([]int))
					continue
				}
				return callee, args
			default:
				return nil, nil
			}
		}
		if next == nil {
			return nil, nil
		}
		prev, block = block, next
	}
	return nil, nil
}

package audit

import (
	"go/constant"
	"go/token"
	"go/types"
	"math/big"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Only apply conditional contracts at the call site. A name match alone
// cannot establish the provenance of an interface or a variadic argument.
func modelAt(e edge, env bindings, op ssa.Instruction, ranges func() *intervals) (externalModel, bool) {
	if model, ok := external(e.target); ok {
		return model, true
	}
	name := externalName(e.target)
	model := externalModel{name: name}
	a := e.args
	switch name {
	case "(*go/types.Tuple).At", "(*go/types.TypeList).At", "(*go/types.TypeParamList).At":
		_, sync := op.(*ssa.Call)
		return model, sync && len(a) == 2 && tupleBounds(a[0], a[1], op, strings.TrimSuffix(name, "At")+"Len")
	case "(*math/big.Int).SetString":
		// A bounded text and a valid base, with no possible aliases to an
		// existing receiver's internal storage.
		if len(a) != 3 {
			return model, false
		}
		recv, fresh := a[0].(*ssa.Alloc)
		base, literal := integer(a[2])
		if !fresh || !soleUse(recv, op) || !literal || base < 2 || base > 62 {
			return model, false
		}
		bounds := ranges()
		hi := bounds.upper(bounds.measure(a[1], "len"), zeroTerm)
		return model, hi != nil && hi.Cmp(big.NewInt(4096)) <= 0
	case "fmt.Sprintf", "fmt.Errorf":
		return model, len(a) == 2 && safeFormat(a[0], a[1], env, op)
	case "go/ast.Unparen", "go/types.Unalias", "go/types.IsInterface":
		return model, len(a) == 1 && safeOrigin(name, a[0], env, op, 32)
	}
	return externalModel{}, false
}

// Restrict the traversal to the current activation for mutable objects.
// An interface payload's dynamic type, unlike its fields, survives forwarding.
func safeOrigin(name string, v ssa.Value, env bindings, use ssa.Instruction, budget int) bool {
	if budget <= 0 || v == nil {
		return false
	}
	src := env.source(v)
	if nilValue(src) {
		return name != "go/types.IsInterface"
	}
	switch x := src.(type) {
	case *ssa.Phi:
		if len(x.Edges) == 0 || len(x.Edges) > budget {
			return false
		}
		for _, edge := range x.Edges {
			if !safeOrigin(name, edge, env, x, (budget-1)/len(x.Edges)) {
				return false
			}
		}
		return true
	case *ssa.Call:
		// On normal return Unparen never produces another ParenExpr.
		return name == "go/ast.Unparen" && externalName(x.Common().StaticCallee()) == name
	case *ssa.MakeInterface:
		p, ok := types.Unalias(x.X.Type()).(*types.Pointer)
		if !ok {
			return false
		}
		t, ok := types.Unalias(p.Elem()).(*types.Named)
		if !ok || t.Obj().Pkg() == nil {
			return false
		}
		pkg, kind := t.Obj().Pkg().Path(), t.Obj().Name()
		switch name {
		case "go/ast.Unparen":
			if pkg != "go/ast" {
				return false
			}
			if kind != "ParenExpr" {
				return true
			}
			if src != v || !soleUse(x, use) {
				return false
			}
			// A fresh ParenExpr may contain another typed nil. Check every
			// initialization of X and reject aliases, escaping and cycles.
			alloc, ok := x.X.(*ssa.Alloc)
			if !ok || alloc.Block() != x.Block() {
				return false
			}
			for _, ref := range *alloc.Referrers() {
				if ref == x {
					continue
				}
				addr, ok := ref.(*ssa.FieldAddr)
				if !ok {
					return false
				}
				for _, write := range *addr.Referrers() {
					store, ok := write.(*ssa.Store)
					if !ok || store.Addr != addr || store.Block() != x.Block() {
						return false
					}
					if field(addr) == "X" && !safeOrigin(name, store.Val, env, store, budget-1) {
						return false
					}
				}
			}
			return true
		case "go/types.Unalias":
			return pkg == "go/types" && kind != "Alias"
		case "go/types.IsInterface":
			if pkg == "go/types" {
				switch kind {
				case "Array", "Basic", "Chan", "Interface", "Map", "Pointer", "Signature", "Slice", "Struct", "Tuple":
					return true
				}
			}
		}
	}
	return false
}

func soleUse(v ssa.Value, op ssa.Instruction) bool {
	refs := v.Referrers()
	return refs != nil && len(*refs) == 1 && (*refs)[0] == op
}

// Accept a constant format and compiler-style, non-escaping []any with
// primitive operands. Named types may invoke Formatter, String or Error.
func safeFormat(format, args ssa.Value, env bindings, op ssa.Instruction) bool {
	f, ok := format.(*ssa.Const)
	if !ok || f == nil || f.Value == nil || f.Value.Kind() != constant.String {
		return false
	}
	s := constant.StringVal(f.Value)
	count := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		i++
		if i >= len(s) {
			return false
		}
		if s[i] == '%' {
			continue
		}
		if !strings.ContainsRune("vtsqdoxXbcefFgGU", rune(s[i])) {
			return false
		}
		count++
	}
	if nilValue(args) {
		return count == 0
	}
	slice, ok := args.(*ssa.Slice)
	if !ok || slice.Low != nil || slice.High != nil || slice.Max != nil || !soleUse(slice, op) {
		return false
	}
	alloc, ok := slice.X.(*ssa.Alloc)
	if !ok || alloc.Block() != op.Block() {
		return false
	}
	array, ok := alloc.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array)
	if !ok || array.Len() != int64(count) {
		return false
	}
	seen := map[int64]bool{}
	for _, ref := range *alloc.Referrers() {
		if ref == slice {
			continue
		}
		addr, ok := ref.(*ssa.IndexAddr)
		if !ok || len(*addr.Referrers()) != 1 {
			return false
		}
		index, ok := integer(addr.Index)
		if !ok || index < 0 || index >= array.Len() || seen[index] {
			return false
		}
		store, ok := (*addr.Referrers())[0].(*ssa.Store)
		if !ok || store.Addr != addr || store.Block() != op.Block() {
			return false
		}
		box, ok := env.source(store.Val).(*ssa.MakeInterface)
		if !ok {
			return false
		}
		operand := types.Unalias(box.X.Type())
		if bytes, ok := operand.(*types.Array); ok && bytes.Len() <= 4096 && types.Identical(bytes.Elem(), types.Typ[types.Uint8]) {
			seen[index] = true
			continue
		}
		basic, ok := operand.(*types.Basic)
		if !ok || basic.Info()&(types.IsBoolean|types.IsNumeric|types.IsString) == 0 {
			return false
		}
		seen[index] = true
	}
	return len(seen) == count
}

// A comparison of the same SSA integer guards the unique incoming edge.
// Walk only straight-line predecessor chains to avoid loop redefinitions.
func nonnegative(index ssa.Value, b *ssa.BasicBlock) bool {
	if n, ok := integer(index); ok {
		return n >= 0
	}
	for depth := 0; depth < 16 && len(b.Preds) == 1; depth++ {
		prev := b.Preds[0]
		if branch, ok := prev.Instrs[len(prev.Instrs)-1].(*ssa.If); ok {
			if cmp, ok := branch.Cond.(*ssa.BinOp); ok && cmp.X == index {
				if n, ok := integer(cmp.Y); ok && n == 0 && ((cmp.Op == token.GEQ && prev.Succs[0] == b) || (cmp.Op == token.LSS && prev.Succs[1] == b)) {
					return true
				}
			}
		}
		b = prev
	}
	return false
}

// A successful 0 <= i < t.Len() implies t != nil even for the nil-safe
// length accessors. Keep the receiver version stable until the synchronous
// At call. A store through any alias or an intervening call invalidates it.
func tupleBounds(receiver, index ssa.Value, op ssa.Instruction, lengthName string) bool {
	b := op.Block()
	if receiver == nil || len(b.Preds) != 1 || !nonnegative(index, b) {
		return false
	}
	prev := b.Preds[0]
	branch, ok := prev.Instrs[len(prev.Instrs)-1].(*ssa.If)
	if !ok {
		return false
	}
	cmp, ok := branch.Cond.(*ssa.BinOp)
	if !ok {
		return false
	}
	lhs, rhs := cmp.X, cmp.Y
	switch {
	case cmp.Op == token.LSS && prev.Succs[0] == b, cmp.Op == token.GEQ && prev.Succs[1] == b:
	case cmp.Op == token.GTR && prev.Succs[0] == b, cmp.Op == token.LEQ && prev.Succs[1] == b:
		lhs, rhs = rhs, lhs
	default:
		return false
	}
	if lhs != index {
		i, ok := integer(index)
		j, constant := integer(lhs)
		if !ok || !constant || i != j {
			return false
		}
	}
	length, ok := rhs.(*ssa.Call)
	if !ok || length.Block() != prev || externalName(length.Common().StaticCallee()) != lengthName || len(length.Common().Args) != 1 || length.Common().Args[0] != receiver {
		return false
	}
	active := false
	for _, block := range []*ssa.BasicBlock{prev, b} {
		for _, instr := range block.Instrs {
			if instr == length {
				active = true
				continue
			}
			if !active {
				continue
			}
			if instr == op {
				return true
			}
			switch instr.(type) {
			case *ssa.BinOp, *ssa.If, *ssa.DebugRef:
			default:
				return false
			}
		}
	}
	return false
}

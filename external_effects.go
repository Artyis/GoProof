package main

import (
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

type auditEvent struct {
	Call    string         `json:"call"`
	Strings map[int]string `json:"strings"`
}

// Abstract external write: nil and error are both possible. A completion
// event is an attempt, independently of the result returned by the journal.
// Restrict the model to one direct write, one event and an acyclic region.
func auditTransition(write *ssa.Call, calls []ssa.CallInstruction, event auditEvent) *ssa.Call {
	var audit *ssa.Call
	for _, c := range calls {
		if effectName(c) != event.Call {
			continue
		}
		args := c.Common().Args
		if c.Common().Signature().Recv() != nil {
			args = args[1:]
		}
		matches := true
		for i, want := range event.Strings {
			if i < 0 || i >= len(args) {
				return nil
			}
			k, ok := args[i].(*ssa.Const)
			if !ok || k.Value == nil || k.Value.Kind() != constant.String {
				return nil
			}
			if constant.StringVal(k.Value) != want {
				matches = false
			}
		}
		if !matches {
			continue
		}
		candidate, ok := c.(*ssa.Call)
		if !ok || audit != nil || !precedes(write, c) || cyclicEffect(c.Block()) {
			return nil
		}
		audit = candidate
	}
	if audit == nil {
		return nil
	}
	// Find the nil test of this precise result. All paths from the write
	// must reach this test, then all successful paths must reach the audit.
	for _, b := range write.Parent().Blocks {
		if len(b.Instrs) == 0 {
			continue
		}
		branch, ok := b.Instrs[len(b.Instrs)-1].(*ssa.If)
		if !ok || !precedes(write, branch) {
			continue
		}
		cmp, ok := branch.Cond.(*ssa.BinOp)
		if !ok || cmp.Op != token.EQL && cmp.Op != token.NEQ {
			continue
		}
		v, k := cmp.X, cmp.Y
		if !lastError(write, v) {
			v, k = k, v
		}
		zero, ok := k.(*ssa.Const)
		if !ok || !zero.IsNil() || !lastError(write, v) {
			continue
		}
		edge := 0
		if cmp.Op == token.NEQ {
			edge = 1
		}
		success := b.Succs[edge]
		if len(success.Preds) == 1 && success.Dominates(audit.Block()) &&
			mustReach(write.Block(), b) && mustReach(success, audit.Block()) {
			return audit
		}
	}
	return nil
}

func lastError(call *ssa.Call, v ssa.Value) bool {
	if !isError(v.Type()) {
		return false
	}
	if call == v {
		return true
	}
	t, ok := call.Type().(*types.Tuple)
	x, extract := v.(*ssa.Extract)
	return ok && extract && x.Tuple == call && x.Index == t.Len()-1
}

// All normal control-flow continuations; reject cycles and premature exits.
func mustReach(start, end *ssa.BasicBlock) bool {
	seen := map[*ssa.BasicBlock]bool{}
	var walk func(*ssa.BasicBlock) bool
	walk = func(b *ssa.BasicBlock) bool {
		if b == end {
			return true
		}
		if ok, visited := seen[b]; visited {
			return ok
		}
		seen[b] = false
		if len(b.Succs) == 0 {
			return false
		}
		for _, next := range b.Succs {
			if !walk(next) {
				return false
			}
		}
		seen[b] = true
		return true
	}
	return walk(start)
}

// File lifecycle under the os contract: creation, registered cleanup,
// write, sync, close, then link the original name. No durability claim.
func filePublication(link *ssa.Call, steps []ssa.CallInstruction) bool {
	if len(steps) != 5 {
		return false
	}
	create, ok := steps[0].(*ssa.Call)
	_, cleanup := steps[1].(*ssa.Defer)
	if !ok || !cleanup || len(steps[2].Common().Args) == 0 {
		return false
	}
	fd, ok := steps[2].Common().Args[0].(*ssa.Extract)
	if !ok || fd.Tuple != create || fd.Index != 0 {
		return false
	}
	for i, op := range []string{"Write", "Sync", "Close"} {
		c, ok := steps[i+2].(*ssa.Call)
		if !ok || effectName(c) != "(*os.File)."+op || c.Call.Args[0] != fd {
			return false
		}
	}
	remove := steps[1]
	a, d, l := create.Call.Args, remove.Common().Args, link.Call.Args
	switch effectName(link) {
	case "(*os.Root).Link":
		return effectName(create) == "(*os.Root).OpenFile" && effectName(remove) == "(*os.Root).Remove" &&
			a[1] == d[1] && a[1] == l[1]
	case "os.Link":
		name := func(v ssa.Value) bool {
			c, ok := v.(*ssa.Call)
			return ok && effectName(c) == "(*os.File).Name" && c.Call.Args[0] == fd
		}
		return effectName(create) == "os.CreateTemp" && effectName(remove) == "os.Remove" && name(d[0]) && name(l[0])
	}
	return false
}

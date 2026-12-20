package audit

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"strconv"

	"golang.org/x/tools/go/ssa"
)

// Facts apply to one SSA value or to the current contents of a location.
// A write may change a subsequent load, never an already loaded SSA value.
type location struct {
	root ssa.Value
	path string
}
type memory struct {
	clean    bool
	contents map[location]ssa.Value
	loaded   bindings
	live     map[ssa.Value]bool
	slots    map[location]bool
	reads    map[ssa.Value]location
}

func emptyMemory() memory {
	return memory{true, map[location]ssa.Value{}, bindings{}, map[ssa.Value]bool{}, map[location]bool{}, map[ssa.Value]location{}}
}
func (m memory) clone() memory {
	return memory{m.clean, maps.Clone(m.contents), maps.Clone(m.loaded), maps.Clone(m.live), maps.Clone(m.slots), maps.Clone(m.reads)}
}
func intersect[K, V comparable](a, b map[K]V) {
	for k, v := range a {
		if w, ok := b[k]; !ok || v != w {
			delete(a, k)
		}
	}
}
func (m memory) address(v ssa.Value) location {
	if f, ok := v.(*ssa.FieldAddr); ok {
		base := m.address(f.X)
		base.path += "." + strconv.Itoa(f.Field)
		return base
	}
	if p, ok := m.reads[v]; ok {
		p.path += "*"
		return p
	}
	return location{root: v}
}
func (m *memory) forget() {
	m.clean = false
	clear(m.contents)
	clear(m.slots)
	clear(m.reads)
}
func (m memory) known(v ssa.Value) bool {
	switch v.(type) {
	case *ssa.Alloc, *ssa.FieldAddr, *ssa.IndexAddr, *ssa.Global, *ssa.MakeMap, *ssa.MakeClosure, *ssa.Function, *ssa.MakeInterface:
		return true
	}
	return m.live[v]
}
func (m memory) assume(v ssa.Value) {
	m.live[v] = true
	if loc, ok := m.reads[v]; ok {
		m.slots[loc] = true
	}
}
func (m *memory) step(op ssa.Instruction, memo summaries) {
	// Re-executing a definition in a loop replaces last iteration's fact.
	if v, ok := op.(ssa.Value); ok {
		delete(m.loaded, v)
		delete(m.live, v)
		delete(m.reads, v)
	}
	switch x := op.(type) {
	case *ssa.Alloc:
		// A loop may allocate a different object at the same instruction.
		for k := range m.contents {
			if k.root == x {
				delete(m.contents, k)
			}
		}
		for k := range m.slots {
			if k.root == x {
				delete(m.slots, k)
			}
		}
	case *ssa.Store:
		m.write(x)
	case *ssa.UnOp:
		if x.Op == token.MUL {
			p := m.address(x.X)
			m.reads[x] = p
			if stored := m.contents[p]; stored != nil {
				m.loaded[x] = stored
			}
			if m.slots[p] {
				m.live[x] = true
			}
		} else if x.Op == token.ARROW {
			m.forget()
		}
	case *ssa.ChangeType:
		if m.known(x.X) {
			m.live[x] = true
		}
	case *ssa.Call:
		if b, ok := x.Common().Value.(*ssa.Builtin); ok {
			switch b.Name() {
			case "clear", "copy", "append":
				m.forget()
			}
			break
		}
		target := x.Common().StaticCallee()
		model, _ := external(target)
		if !model.readOnly {
			m.forget()
		}
		if target != nil {
			if model.nonNilResult || model.name == "maps.Clone" && m.known(x.Common().Args[0]) {
				m.live[x] = true
			}
			if child := memo.proofs[target]; child != nil && child.failure(target) == "" && (child.returnsPointer || child.identity != nil && m.known(x.Common().Args[paramIndex(child.identity)])) {
				m.live[x] = true
			}
		}
	case *ssa.Go, *ssa.Send, *ssa.Select, *ssa.MapUpdate, *ssa.RunDefers:
		m.forget()
	}
}

func (m memory) edge(b *ssa.BasicBlock, i int, back bool) memory {
	out := m.clone()
	if branch, ok := b.Instrs[len(b.Instrs)-1].(*ssa.If); ok {
		if cmp, ok := branch.Cond.(*ssa.BinOp); ok {
			if (cmp.Op == token.EQL && i == 0) || (cmp.Op == token.NEQ && i == 1) {
				if m.known(cmp.X) {
					out.assume(cmp.Y)
				}
				if m.known(cmp.Y) {
					out.assume(cmp.X)
				}
			}
			if v := positiveLength(cmp, i == 0); v != nil {
				out.assume(v)
			}
			if (cmp.Op == token.NEQ && i == 0) || (cmp.Op == token.EQL && i == 1) {
				if nilValue(cmp.X) {
					out.assume(cmp.Y)
				} else if nilValue(cmp.Y) {
					out.assume(cmp.X)
				}
			}
		}
	}
	next := b.Succs[i]
	for j, p := range next.Preds {
		if p != b {
			continue
		}
		for _, op := range next.Instrs {
			phi, ok := op.(*ssa.Phi)
			if !ok {
				break
			}
			delete(out.live, phi)
			delete(out.reads, phi)
			if m.known(phi.Edges[j]) {
				out.live[phi] = true
			}
		}
	}
	// Do not carry symbolic addresses around a back edge. Its definitions
	// can denote different heap objects on the following iteration.
	if back {
		out.forget()
		clear(out.loaded)
	}
	return out
}

// Compute a must analysis. At a join retain only facts present on every
// predecessor. Validate instructions only after the fixed point is reached.
func incoming(fn *ssa.Function, memo summaries, initial memory, contextual bool) map[*ssa.BasicBlock]memory {
	entry := fn.Blocks[0]
	// Block indices follow construction order, not execution order.
	// A short-circuit expression often jumps to an earlier numbered block.
	type edgeID struct{ from, to *ssa.BasicBlock }
	back := map[edgeID]bool{}
	visited := map[*ssa.BasicBlock]bool{}
	var walk func(*ssa.BasicBlock)
	walk = func(b *ssa.BasicBlock) {
		visited[b] = true
		for _, next := range b.Succs {
			if active, ok := visited[next]; !ok {
				walk(next)
			} else if active {
				back[edgeID{b, next}] = true
			}
		}
		visited[b] = false
	}
	walk(entry)
	in := map[*ssa.BasicBlock]memory{entry: initial}
	queue := []*ssa.BasicBlock{entry}
	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]
		m := in[b].clone()
		for _, op := range b.Instrs {
			if _, phi := op.(*ssa.Phi); !phi {
				if contextual {
					contextStep(&m, op, memo)
				} else {
					m.step(op, memo)
				}
			}
		}
		for i, succ := range b.Succs {
			if contextual && !feasible(b, i, m) {
				continue
			}
			edge := m.edge(b, i, back[edgeID{b, succ}])
			if prior, ok := in[succ]; ok {
				unchanged := !prior.clean || edge.clean
				prior.clean = prior.clean && edge.clean
				in[succ] = prior
				size := len(prior.contents) + len(prior.loaded) + len(prior.live) + len(prior.slots) + len(prior.reads)
				intersect(prior.contents, edge.contents)
				intersect(prior.loaded, edge.loaded)
				intersect(prior.live, edge.live)
				intersect(prior.slots, edge.slots)
				intersect(prior.reads, edge.reads)
				if unchanged && size == len(prior.contents)+len(prior.loaded)+len(prior.live)+len(prior.slots)+len(prior.reads) {
					continue
				}
			} else {
				in[succ] = edge
			}
			queue = append(queue, succ)
		}
	}
	return in
}

// An unguarded pointer formal becomes a requirement on callers. It never
// counts as an unconditional proof of the function itself.
func (m memory) require(v ssa.Value, r *summary) bool {
	if m.known(v) {
		return true
	}
	if loc, ok := m.reads[v]; ok && m.requireField(loc, r) {
		m.assume(v)
		return true
	}
	if arg, ok := v.(*ssa.Parameter); ok {
		switch arg.Type().Underlying().(type) {
		case *types.Pointer, *types.Map:
			for i, p := range arg.Parent().Params {
				if p == arg {
					r.requires[i] = true
					m.assume(v)
					return true
				}
			}
		}
	}
	return false
}
func (r *summary) failure(fn *ssa.Function) string {
	if r.reason != "" {
		return r.reason
	}
	for i, p := range fn.Params {
		if r.requires[i] {
			return fmt.Sprintf("requires non-nil %s", p.Name())
		}
	}
	return r.conditionFailure(fn)
}

// A positive length excludes nil. Never infer the converse for empty
// slices and maps, which may have allocated backing storage.
func positiveLength(cmp *ssa.BinOp, truth bool) ssa.Value {
	if cmp == nil {
		return nil
	}
	if n, ok := integer(cmp.Y); !ok || n != 0 {
		return nil
	}
	if !(truth && (cmp.Op == token.NEQ || cmp.Op == token.GTR) || !truth && (cmp.Op == token.EQL || cmp.Op == token.LEQ)) {
		return nil
	}
	c, ok := cmp.X.(*ssa.Call)
	if !ok || c == nil {
		return nil
	}
	if b, ok := c.Common().Value.(*ssa.Builtin); ok && (b.Name() == "len" || b.Name() == "cap") {
		v := c.Common().Args[0]
		switch v.Type().Underlying().(type) {
		case *types.Map, *types.Slice, *types.Chan:
			return v
		}
	}
	return nil
}

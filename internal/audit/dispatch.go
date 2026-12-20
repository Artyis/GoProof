package audit

import (
	"go/types"
	"maps"

	"golang.org/x/tools/go/ssa"
)

// An invoke has an implicit receiver. Normalize it to the same argument
// layout as a direct method call before applying any pointer requirements.
type edge struct {
	target         *ssa.Function
	args, bindings []ssa.Value
}

// Only intrinsic addresses remain valid across activations and loop Phi
// nodes. A load with the same SSA name may belong to a different iteration.
func captured(v ssa.Value) ssa.Value {
	if (memory{}).known(v) {
		return v
	}
	return nil
}

type bindings map[ssa.Value]ssa.Value

func (env bindings) source(v ssa.Value) ssa.Value {
	for {
		if bound := env[v]; bound != nil {
			return bound
		}
		if change, ok := v.(*ssa.ChangeInterface); ok {
			v = change.X
			continue
		}
		return v
	}
}

func implementation(c *ssa.CallCommon, t types.Type) *ssa.Function {
	if _, ok := t.Underlying().(*types.Interface); ok {
		return nil
	}
	if obj, _, _ := types.LookupFieldOrMethod(t, false, c.Method.Pkg(), c.Method.Name()); obj == nil {
		return nil
	}
	return c.Value.Parent().Prog.LookupMethod(t, c.Method.Pkg(), c.Method.Name())
}

// Follow each Phi input once, including back edges. Unknown or nil
// alternatives keep the call open even if other targets are known.
func dispatch(c *ssa.CallCommon, env bindings) ([]edge, bool) {
	var edges []edge
	closed := true
	seen := map[ssa.Value]bool{}
	var visit func(ssa.Value)
	visit = func(v ssa.Value) {
		v = env.source(v)
		if seen[v] {
			return
		}
		seen[v] = true
		switch x := v.(type) {
		case *ssa.Phi:
			for _, arg := range x.Edges {
				visit(arg)
			}
		case *ssa.MakeInterface:
			if c.IsInvoke() {
				if target := implementation(c, x.X.Type()); target != nil {
					receiver := x.X
					if x != c.Value {
						receiver = captured(receiver)
					}
					edges = append(edges, edge{target, append([]ssa.Value{receiver}, c.Args...), nil})
					return
				}
			}
			closed = false
		case *ssa.Function:
			if !c.IsInvoke() {
				edges = append(edges, edge{x, c.Args, nil})
			} else {
				closed = false
			}
		case *ssa.MakeClosure:
			if !c.IsInvoke() {
				values := x.Bindings
				if x != c.Value {
					values = make([]ssa.Value, len(x.Bindings))
					for i, value := range x.Bindings {
						values[i] = captured(value)
					}
				}
				edges = append(edges, edge{x.Fn.(*ssa.Function), c.Args, values})
			} else {
				closed = false
			}
		default:
			closed = false
		}
	}
	visit(c.Value)
	return edges, closed && len(edges) > 0
}

// A value loaded from a slot keeps its original target across subsequent
// writes. The next load consults the updated slot instead.
func (m memory) environment(env bindings) bindings {
	if len(m.loaded) == 0 {
		return env
	}
	if len(env) == 0 {
		return m.loaded
	}
	out := maps.Clone(env)
	maps.Copy(out, m.loaded)
	return out
}

func (memo summaries) atCall(e edge, env bindings, caller memory, directClosure bool) *summary {
	fn := e.target
	generic := memo.check(fn)
	if generic.reason == "" || generic.reason == "no concrete SSA body" || generic.reason == "recursive call" || generic.reason == "contract requires symbolic verification" || memo.active[fn] || len(memo.active) >= 8 {
		return generic
	}
	local := bindings{}
	bind := func(p, v ssa.Value) {
		switch src := env.source(v); src.(type) {
		case *ssa.MakeInterface, *ssa.Function, *ssa.MakeClosure:
			local[p] = src
		}
	}
	for i, arg := range e.args {
		if i < len(fn.Params) {
			bind(fn.Params[i], arg)
		}
	}
	initial := emptyMemory()
	for i, v := range e.bindings {
		if v == nil {
			continue
		}
		free := fn.FreeVars[i]
		bind(free, v)
		if caller.known(v) {
			initial.assume(free)
		}
		// Captured cells are mutable. Only consult the immediate caller at
		// the point of synchronous invocation, never at closure creation.
		if directClosure {
			from, to := caller.address(v), location{root: free}
			if caller.slots[from] {
				initial.slots[to] = true
			}
			if stored := caller.contents[from]; stored != nil {
				initial.contents[to] = stored
			}
		}
	}
	if len(local) == 0 && len(e.bindings) == 0 {
		return generic
	}
	if memo.active == nil {
		memo.active = map[*ssa.Function]bool{}
	}
	memo.active[fn] = true
	defer delete(memo.active, fn)
	// Neither this proof nor its assumptions go into the global cache.
	return memo.validateAt(fn, &summary{requires: map[int]bool{}}, local, initial)
}

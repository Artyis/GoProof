package audit

import (
	"go/token"
	"go/types"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// These results are scoped to modeled edges. They never override a finding
// or an unconditional UNKNOWN, including when a function has no callers.
type ContextReport struct {
	Coverage   []Coverage     `json:"condition_coverage,omitempty"`
	Roots      []string       `json:"roots"`
	Contexts   int            `json:"contexts"`
	Modeled    map[string]int `json:"modeled_external,omitempty"`
	Resolved   int            `json:"resolved_dynamic_sites"`
	Unmodeled  map[string]int `json:"unmodeled,omitempty"`
	Opaque     int            `json:"opaque_sites"`
	Widened    int            `json:"widened_functions"`
	Counts     map[string]int `json:"nil_counts"`
	Sites      []Site         `json:"nil_sites"`
	Discharged []string       `json:"discharged,omitempty"`
	Remaining  int            `json:"remaining_unresolved"`
}

type Site struct {
	InputExcluded bool     `json:"input_excluded,omitempty"`
	Function      string   `json:"function"`
	Status        string   `json:"status"`
	Path          []string `json:"path,omitempty"`
	Contexts      int      `json:"contexts"`
}

func feasible(b *ssa.BasicBlock, i int, m memory) bool {
	branch, ok := b.Instrs[len(b.Instrs)-1].(*ssa.If)
	if !ok {
		return true
	}
	cmp, ok := branch.Cond.(*ssa.BinOp)
	if !ok || (cmp.Op != token.EQL && cmp.Op != token.NEQ) {
		return true
	}
	if nilValue(cmp.X) && m.known(cmp.Y) || nilValue(cmp.Y) && m.known(cmp.X) {
		return (i == 0) == (cmp.Op == token.NEQ)
	}
	return true
}

type frame struct {
	env bindings
	fn  *ssa.Function
	// One byte per formal. Unknown includes both nil and non-nil.
	mask   string
	parent *frame
}

func (f *frame) path() []string {
	var names []string
	for ; f != nil; f = f.parent {
		names = append(names, f.fn.String())
	}
	slices.Reverse(names)
	return names
}

func contexts(roots []*ssa.Function, targets map[*ssa.Function]ssa.Instruction, memo summaries, unknown []Unresolved) *ContextReport {
	r := &ContextReport{Remaining: len(unknown), Counts: map[string]int{}}
	seen := map[*ssa.Function]map[string]bool{}
	ids := map[ssa.Value]int{}
	var queue []*frame
	enqueue := func(fn *ssa.Function, parent *frame, args, captures []ssa.Value, m memory, ranges func() *intervals) {
		if fn == nil || len(fn.Blocks) == 0 {
			return
		}
		keys := seen[fn]
		if keys == nil {
			keys = map[string]bool{}
			seen[fn] = keys
		}
		mask := make([]byte, len(fn.Params)+len(fn.FreeVars))
		if p := memo.proofs[fn]; p != nil && p.reason == "" {
			for _, req := range p.fields {
				var bit byte
				if loc, ok := req.bind(m, args); ok && ranges != nil && m.slots[loc] {
					bit = 1
				}
				mask = append(mask, bit)
			}
			for _, c := range p.conditions {
				var bit byte
				if ranges != nil {
					if actual, ok := c.bind(ranges(), args); ok && actual.met(ranges()) {
						bit = 1
					}
				}
				mask = append(mask, bit)
			}
		}
		for i, v := range captures {
			if v == nil {
				continue
			}
			if _, ok := v.Type().Underlying().(*types.Pointer); ok && m.known(v) {
				mask[len(fn.Params)+i] = 1
			}
		}
		for i, p := range fn.Params {
			switch p.Type().Underlying().(type) {
			case *types.Pointer, *types.Map, *types.Signature, *types.Interface:
				if i < len(args) && m.known(args[i]) {
					mask[i] = 1
				}
			}
		}
		// A callback or boxed value is part of the context key. Keep it
		// separate from the receiver's non-nil bits, including typed nil.
		env := bindings{}
		key := mask
		if parent != nil {
			bind := func(i int, formal, actual ssa.Value) {
				source := m.environment(parent.env).source(actual)
				switch source.(type) {
				case *ssa.Function, *ssa.MakeClosure, *ssa.MakeInterface:
					if ids[source] == 0 {
						ids[source] = len(ids) + 1
					}
					env[formal] = source
					key = strconv.AppendInt(append(key, ':'), int64(i), 10)
					key = strconv.AppendInt(append(key, '='), int64(ids[source]), 10)
				}
			}
			for i, arg := range args {
				if i < len(fn.Params) {
					bind(i, fn.Params[i], arg)
				}
			}
			for i, arg := range captures {
				bind(len(fn.Params)+i, fn.FreeVars[i], arg)
			}
		}
		if keys[string(key)] {
			return
		}
		// One top context covers every additional combination, including recursion.
		if len(keys) >= 32 {
			clear(mask)
			key = mask
			env = nil
			if keys[string(key)] {
				return
			}
			r.Widened++
		}
		keys[string(key)] = true
		queue = append(queue, &frame{fn: fn, mask: string(mask), parent: parent, env: env})
	}
	sites := map[*ssa.Function]*Site{}
	for fn := range targets {
		sites[fn] = &Site{Function: fn.String(), Status: "NO_PATH"}
	}
	for _, root := range roots {
		r.Roots = append(r.Roots, root.String())
		enqueue(root, nil, nil, nil, memory{}, nil)
	}
	opaque := map[ssa.Instruction]bool{}
	modeled := map[ssa.Instruction]string{}
	resolved := map[ssa.Instruction]bool{}
	validated := map[*ssa.Function]int{}
	coverage := map[*ssa.Function]*Coverage{}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		fn := f.fn
		r.Contexts++
		if proof := memo.proofs[fn]; proof != nil && proof.failure(fn) != "" {
			if len(f.env) > 0 && (strings.HasPrefix(proof.reason, "external call ") || proof.reason == "dynamic call" || strings.HasPrefix(proof.reason, "unproved call ")) {
				proof = memo.validate(fn, &summary{requires: map[int]bool{}}, f.env)
			}
			if proof.reason == "" {
				missing := f.missing(proof)
				if proof == memo.proofs[fn] {
					row := coverage[fn]
					if row == nil {
						row = &Coverage{Function: fn.String()}
						coverage[fn] = row
					}
					row.Contexts++
					if len(missing) == 0 {
						row.Satisfied++
					} else if row.Path == nil {
						row.Path = f.path()
						row.Missing = missing
					}
				}
				if len(missing) == 0 {
					validated[fn]++
				}
			}
		}
		initial := emptyMemory()
		if p := memo.proofs[fn]; p != nil && p.reason == "" {
			for i, c := range p.fields {
				if f.has(i) {
					initial.slots[location{fn.Params[c.arg], c.path}] = true
				}
			}
		}
		for i, p := range fn.Params {
			if f.mask[i] != 0 {
				initial.assume(p)
			}
		}
		for i, v := range fn.FreeVars {
			if f.mask[len(fn.Params)+i] != 0 {
				initial.assume(v)
			}
		}
		in := incoming(fn, memo, initial, true)
		site := sites[fn]
		guarded := true
		for _, b := range fn.Blocks {
			start, ok := in[b]
			if !ok {
				continue
			}
			m := start.clone()
			var bounds *intervals
			ranges := func() *intervals {
				if bounds == nil {
					bounds = f.facts(b, memo)
				}
				return bounds
			}
			for _, op := range b.Instrs {
				if site != nil && targets[fn] == op {
					guarded = m.known(operand(op))
				}
				if call, ok := op.(ssa.CallInstruction); ok {
					c := call.Common()
					if _, builtin := c.Value.(*ssa.Builtin); !builtin {
						env := m.environment(f.env)
						edges, complete := dispatch(c, env)
						if !complete {
							opaque[op] = true
						} else if c.StaticCallee() == nil {
							resolved[op] = true
						}
						for _, e := range edges {
							if model, ok := modelAt(e, env, op, ranges); ok && (!model.needsFirst || len(e.args) > 0 && m.known(e.args[0])) {
								if prior := modeled[op]; prior != "" && prior != model.name {
									modeled[op] = "multiple models"
								} else {
									modeled[op] = model.name
								}
							} else if len(e.target.Blocks) == 0 {
								opaque[op] = true
							} else {
								actual := m
								if _, sync := op.(*ssa.Call); !sync {
									actual.slots = nil
								}
								enqueue(e.target, f, e.args, e.bindings, actual, ranges)
							}
						}
					}
				}
				// Escaping function values can be called back with arbitrary inputs.
				// A direct callee operand is already covered with its actual arguments.
				if closure, ok := op.(*ssa.MakeClosure); ok {
					// Read captures at creation. Mutable captured cells only establish
					// the address of the cell, never the value stored in it.
					for _, use := range *closure.Referrers() {
						if call, ok := use.(ssa.CallInstruction); ok && call.Common().Value == closure && !slices.Contains(call.Common().Args, ssa.Value(closure)) {
							continue
						}
						enqueue(closure.Fn.(*ssa.Function), f, nil, closure.Bindings, m, nil)
						break
					}
				}
				for _, ref := range op.Operands(nil) {
					if ref == nil {
						continue
					}
					if call, ok := op.(ssa.CallInstruction); ok && ref == &call.Common().Value {
						continue
					}
					if v, ok := (*ref).(*ssa.Function); ok {
						if closure, ok := op.(*ssa.MakeClosure); ok && ref == &closure.Fn {
							continue
						}
						enqueue(v, f, nil, nil, memory{}, nil)
					}
				}
				if _, phi := op.(*ssa.Phi); !phi {
					contextStep(&m, op, memo)
				}
			}
		}
		if site != nil {
			// Every zero-input witness has nil for every pointer formal.
			// An unrelated non-nil argument can exclude that vector while
			// leaving the fault feasible for other inputs.
			site.InputExcluded = (site.Contexts == 0 || site.InputExcluded) && strings.Contains(f.mask[:len(fn.Params)], "\x01")
			site.Contexts++
			if site.Status == "NO_PATH" || (!guarded && site.Status == "GUARDED") {
				site.Status = "GUARDED"
				if !guarded {
					site.Status = "UNKNOWN"
				}
				site.Path = f.path()
			}
		}
	}
	r.Opaque = len(opaque)
	r.Modeled = map[string]int{}
	for op, name := range modeled {
		if !opaque[op] {
			r.Modeled[name]++
		}
	}
	for op := range resolved {
		if !opaque[op] {
			r.Resolved++
		}
	}
	r.Unmodeled = map[string]int{}
	for op := range opaque {
		c := op.(ssa.CallInstruction).Common()
		label := "function value"
		if fn := c.StaticCallee(); fn != nil {
			label = fn.String()
		} else if c.IsInvoke() {
			label = c.Method.FullName()
		}
		r.Unmodeled[label]++
	}
	for _, root := range roots {
		traceZero(root, nilInput{}, nil, targets, sites)
	}
	for _, s := range sites {
		r.Counts[s.Status]++
		r.Sites = append(r.Sites, *s)
	}
	sort.Slice(r.Sites, func(i, j int) bool { return r.Sites[i].Function < r.Sites[j].Function })
	// A proof must cover every incoming context, including a widened
	// context, and match the original structural blocker.
	for fn, count := range validated {
		if count != len(seen[fn]) {
			continue
		}
		for _, u := range unknown {
			if u.Function == fn.String() && u.Reason == memo.proofs[fn].failure(fn) {
				r.Discharged = append(r.Discharged, u.Function)
				break
			}
		}
	}
	for _, row := range coverage {
		r.Coverage = append(r.Coverage, *row)
	}
	sort.Slice(r.Coverage, func(i, j int) bool { return r.Coverage[i].Function < r.Coverage[j].Function })
	sort.Strings(r.Discharged)
	r.Remaining -= len(r.Discharged)
	return r
}

// Witness only a deterministic prefix from entry with zero-valued formals.
// Stop at the first call unless it can be entered with exact modeled inputs.
// No inference from mere existence of a call edge or from a replay in isolation.
func traceZero(fn *ssa.Function, input nilInput, path []string, targets map[*ssa.Function]ssa.Instruction, sites map[*ssa.Function]*Site) {
	if fn == nil || len(fn.Blocks) == 0 || len(path) >= 64 {
		return
	}
	path = append(path, fn.String())
	fault := input.fault(fn, func(call *ssa.Call, zero func(ssa.Value) bool) {
		c := call.Common()
		child := c.StaticCallee()
		if cb := input.callbacks[c.Value]; cb != nil {
			child = cb
		}
		args := c.Args
		if c.IsInvoke() {
			// Only an exact typed-nil pointer has a modeled receiver here.
			var typ types.Type
			if c.Value == input.arg {
				typ = input.typ
			} else if box, ok := c.Value.(*ssa.MakeInterface); ok && zero(box.X) {
				typ = box.X.Type()
			}
			if typ == nil {
				return
			}
			if _, ok := typ.Underlying().(*types.Pointer); !ok {
				return
			}
			child = implementation(c, typ)
			args = append([]ssa.Value{ssa.NewConst(nil, typ)}, args...)
		}
		if child == nil || len(args) != len(child.Params) {
			return
		}
		next := nilInput{nonNil: map[ssa.Value]bool{}, callbacks: map[ssa.Value]*ssa.Function{}}
		for i, arg := range args {
			if zero(arg) {
				continue
			}
			cb, _ := arg.(*ssa.Function)
			if cb == nil {
				cb = input.callbacks[arg]
			}
			if cb != nil {
				next.callbacks[child.Params[i]] = cb
				next.nonNil[child.Params[i]] = true
				continue
			}
			if _, allocated := arg.(*ssa.Alloc); allocated || input.nonNil[arg] {
				next.nonNil[child.Params[i]] = true
				continue
			}
			if arg == input.arg && next.arg == nil {
				next.arg, next.typ = child.Params[i], input.typ
				continue
			}
			box, ok := arg.(*ssa.MakeInterface)
			if !ok || !zero(box.X) || next.arg != nil {
				return
			}
			if _, ok := box.X.Type().Underlying().(*types.Pointer); !ok {
				return
			}
			next.arg, next.typ = child.Params[i], box.X.Type()
		}
		traceZero(child, next, path, targets, sites)
	})
	if fault != nil && fault == targets[fn] {
		s := sites[fn]
		s.Status = "REACHABLE"
		s.Path = path
	}
}

// On normal continuation a completed dereference establishes a fact
// about this SSA value, even if a later call mutates its original slot.
func contextStep(m *memory, op ssa.Instruction, memo summaries) {
	m.step(op, memo)
	// Each required receiver in the accessor list is dereferenced on
	// every normal return. This says nothing about a subsequent reload.
	if call, ok := op.(*ssa.Call); ok {
		if model, ok := external(call.Common().StaticCallee()); ok && model.derefsFirst && len(call.Common().Args) > 0 {
			m.live[call.Common().Args[0]] = true
		}
	}
	if u, ok := op.(*ssa.UnOp); ok && u.Op != token.MUL {
		return
	}
	if base := operand(op); base != nil {
		m.live[base] = true
	}
}

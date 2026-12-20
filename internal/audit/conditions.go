package audit

import (
	"fmt"
	"go/token"
	"go/types"
	"math/big"
	"slices"
	"sort"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Conditions are sufficient constraints for safety, not business contracts.
// Store SSA formals, never source spellings, to avoid capture during substitution.
type condition struct {
	x, y  term
	delta *big.Int // x - y <= delta over mathematical integers
}

func paramIndex(p *ssa.Parameter) int { return slices.Index(p.Parent().Params, p) }

func termName(t term) string {
	if t == zeroTerm {
		return "0"
	}
	p := t.value.(*ssa.Parameter)
	name := p.Name()
	if name == "" || name == "_" {
		name = fmt.Sprintf("arg[%d]", paramIndex(p))
	}
	if t.measure != "" {
		return t.measure + "(" + name + ")"
	}
	return name
}
func (c condition) String() string {
	x, y := termName(c.x), termName(c.y)
	switch {
	case c.x == zeroTerm:
		return y + " >= " + new(big.Int).Neg(c.delta).String()
	case c.y == zeroTerm:
		return x + " <= " + c.delta.String()
	case c.delta.Sign() == 0:
		return x + " <= " + y
	case c.delta.Cmp(big.NewInt(-1)) == 0:
		return x + " < " + y
	default:
		return x + " - " + y + " <= " + c.delta.String()
	}
}

func (r *summary) requirements(fn *ssa.Function) []string {
	var out []string
	for _, c := range r.fields {
		out = append(out, c.label)
	}
	for i, p := range fn.Params {
		if r.keys[i] {
			out = append(out, "comparable("+termName(term{value: p})+")")
		}
		if r.requires[i] {
			out = append(out, termName(term{value: p})+" != nil")
		}
	}
	for _, c := range r.conditions {
		out = append(out, c.String())
	}
	sort.Strings(out)
	return out
}

func (c condition) met(a *intervals) bool {
	d := a.upper(c.x, c.y)
	return d != nil && d.Cmp(c.delta) <= 0
}

func (c condition) bind(a *intervals, args []ssa.Value) (condition, bool) {
	bind := func(t term) (term, bool) {
		if t == zeroTerm {
			return t, true
		}
		p := t.value.(*ssa.Parameter)
		idx := paramIndex(p)
		if idx < 0 || idx >= len(args) || args[idx] == nil {
			return term{}, false
		}
		if t.measure != "" {
			return a.measure(args[idx], t.measure), true
		}
		return a.value(args[idx]), true
	}
	var ok bool
	if c.x, ok = bind(c.x); !ok {
		return condition{}, false
	}
	c.y, ok = bind(c.y)
	return c, ok
}

// Only export differences of immutable formals, their slice/string
// lengths or capacities and constants. Never move a heap read to entry.
func (r *summary) need(a *intervals, c condition) bool {
	if c.met(a) {
		return true
	}
	original := c
	for _, side := range []*term{&c.x, &c.y} {
		if *side == zeroTerm {
			continue
		}
		if side.measure != "" {
			typ := side.value.Type().Underlying()
			if ptr, ok := typ.(*types.Pointer); ok {
				typ = ptr.Elem().Underlying()
			}
			if arr, ok := typ.(*types.Array); ok {
				fixed := big.NewInt(arr.Len())
				if side == &c.x {
					fixed.Neg(fixed)
				}
				c.delta = new(big.Int).Add(c.delta, fixed)
				*side = zeroTerm
				continue
			}
		}
		if _, ok := side.value.(*ssa.Parameter); ok {
			if side.measure != "" {
				switch t := side.value.Type().Underlying().(type) {
				case *types.Slice:
				case *types.Basic:
					if t.Info()&types.IsString == 0 || side.measure != "len" {
						return false
					}
				default:
					return false
				}
			}
			continue
		}
		// Fold only literal constants, never a path-dependent bound.
		n, ok := side.value.(*ssa.Const)
		if !ok || n == nil || n.Value == nil || side.measure != "" {
			return false
		}
		value, ok := new(big.Int).SetString(n.Value.ExactString(), 10)
		if !ok {
			return false
		}
		if side == &c.x {
			value.Neg(value)
		}
		c.delta = new(big.Int).Add(c.delta, value)
		*side = zeroTerm
	}
	if c.x == c.y {
		return false
	}
	for i, prev := range r.conditions {
		if prev.x == c.x && prev.y == c.y {
			if c.delta.Cmp(prev.delta) < 0 {
				r.conditions[i] = c
			}
			a.add(original.x, original.y, original.delta)
			return true
		}
	}
	if len(r.conditions) >= 32 {
		return false
	}
	r.conditions = append(r.conditions, c)
	a.add(original.x, original.y, original.delta)
	return true
}

func (r *summary) order(a *intervals, x, y term, d int64) bool {
	return r.need(a, condition{x, y, big.NewInt(d)})
}

func (r *summary) index(a *intervals, base, index ssa.Value) bool {
	if a.index(base, index) {
		return true
	}
	i := a.value(index)
	return r.order(a, zeroTerm, i, 0) && r.order(a, i, a.measure(base, "len"), -1) && a.index(base, index)
}

func (r *summary) slice(a *intervals, s *ssa.Slice) bool {
	if a.slice(s) {
		return true
	}
	low, high, limit := a.value(s.Low), a.measure(s.X, "len"), a.measure(s.X, "len")
	if _, str := s.X.Type().Underlying().(*types.Basic); !str {
		limit = a.measure(s.X, "cap")
	}
	if s.High != nil {
		high = a.value(s.High)
	}
	if s.Max != nil {
		maxTerm := a.value(s.Max)
		if !r.order(a, maxTerm, limit, 0) {
			return false
		}
		limit = maxTerm
	}
	return r.order(a, zeroTerm, low, 0) && r.order(a, low, high, 0) && r.order(a, high, limit, 0) && a.slice(s)
}

func (r *summary) arithmetic(a *intervals, op *ssa.BinOp) bool {
	if a.arithmetic(op) {
		return true
	}
	lo, hi := limits(a.sizes, op.Type())
	if lo == nil {
		return false
	}
	x, y := a.value(op.X), a.value(op.Y)
	switch op.Op {
	case token.SUB:
		if !r.need(a, condition{x, y, hi}) || !r.need(a, condition{y, x, lo.Neg(lo)}) {
			return false
		}
	case token.ADD:
		n, ok := integer(op.Y)
		if !ok {
			n, ok = integer(op.X)
			x = y
		}
		if !ok {
			return false
		}
		if !r.need(a, condition{x, zeroTerm, hi.Sub(hi, big.NewInt(n))}) || !r.need(a, condition{zeroTerm, x, lo.Sub(big.NewInt(n), lo)}) {
			return false
		}
	default:
		return false
	}
	return a.arithmetic(op)
}

// A contradictory set would give a vacuous proof. Detect negative cycles
// with all nodes initially reachable, including type and len <= cap bounds.
func (r *summary) feasible(memo summaries) bool {
	if len(r.conditions) == 0 {
		return true
	}
	a := emptyIntervals(memo)
	for _, c := range r.conditions {
		for _, t := range []term{c.x, c.y} {
			if t.measure != "" {
				a.measure(t.value, t.measure)
			} else {
				a.value(t.value)
			}
		}
		a.add(c.x, c.y, c.delta)
	}
	dist := map[term]*big.Int{}
	for from, edges := range a.edges {
		dist[from] = new(big.Int)
		for _, e := range edges {
			dist[e.to] = new(big.Int)
		}
	}
	for range len(dist) {
		changed := false
		for from, edges := range a.edges {
			for _, e := range edges {
				d := new(big.Int).Add(dist[from], e.delta)
				if d.Cmp(dist[e.to]) < 0 {
					dist[e.to] = d
					changed = true
				}
			}
		}
		if !changed {
			return true
		}
	}
	return false
}

type Inference struct {
	Function string   `json:"function"`
	Requires []string `json:"requires"`
	Uses     []string `json:"uses,omitempty"`
}

func (r *Report) collect(fn *ssa.Function, proof *summary) {
	if proof == nil || proof.reason != "" {
		return
	}
	requirements := proof.requirements(fn)
	if len(requirements) == 0 {
		return
	}
	uses := slices.Clone(proof.uses)
	sort.Strings(uses)
	r.Inferred = append(r.Inferred, Inference{fn.String(), requirements, slices.Compact(uses)})
}

func (r *summary) conditionFailure(fn *ssa.Function) string {
	if len(r.fields) > 0 || len(r.conditions) > 0 || len(r.keys) > 0 {
		return "requires " + strings.Join(r.requirements(fn), " && ")
	}
	return ""
}

// Coverage counts distinct input abstractions, not executions. Missing and
// Path describe the first uncovered context in breadth-first order.
type Coverage struct {
	Function  string   `json:"function"`
	Contexts  int      `json:"contexts"`
	Satisfied int      `json:"satisfied"`
	Missing   []string `json:"missing,omitempty"`
	Path      []string `json:"path,omitempty"`
}

func (f *frame) has(i int) bool {
	pos := len(f.fn.Params) + len(f.fn.FreeVars) + i
	return pos < len(f.mask) && f.mask[pos] != 0
}

func (f *frame) facts(block *ssa.BasicBlock, memo summaries) *intervals {
	// Contexts may include arithmetic that was never proved safe. Do not
	// substitute mathematical addition/conversion for machine wraparound.
	a := blockIntervals(block, memo, true)
	p := memo.proofs[f.fn]
	if p == nil || p.reason != "" {
		return a
	}
	for i, c := range p.conditions {
		if !f.has(len(p.fields) + i) {
			continue
		}
		for _, t := range []term{c.x, c.y} {
			if t.measure != "" {
				a.measure(t.value, t.measure)
			} else {
				a.value(t.value)
			}
		}
		a.add(c.x, c.y, c.delta)
	}
	return a
}

func (f *frame) missing(p *summary) []string {
	var out []string
	for i, c := range p.fields {
		if !f.has(i) {
			out = append(out, c.label)
		}
	}
	for i, param := range f.fn.Params {
		if p.keys[i] && !knownKey(f.env.source(param)) {
			out = append(out, "comparable("+termName(term{value: param})+")")
		}
		if p.requires[i] && f.mask[i] == 0 {
			out = append(out, termName(term{value: param})+" != nil")
		}
	}
	for i, c := range p.conditions {
		if !f.has(len(p.fields) + i) {
			out = append(out, c.String())
		}
	}
	sort.Strings(out)
	return out
}

// A statically comparable interface can still hold a slice, map, or
// function. Require comparability of the actual payload before hashing it.
func knownKey(v ssa.Value) bool {
	if v == nil {
		return false
	}
	if nilValue(v) || safeKey(v.Type()) {
		return true
	}
	if boxed, ok := v.(*ssa.MakeInterface); ok {
		return safeKey(boxed.X.Type())
	}
	return false
}
func (r *summary) key(key ssa.Value) bool {
	v := bindings(nil).source(key)
	if knownKey(v) {
		return true
	}
	p, ok := v.(*ssa.Parameter)
	if !ok || !types.IsInterface(p.Type()) {
		return false
	}
	if r.keys == nil {
		r.keys = map[int]bool{}
	}
	r.keys[paramIndex(p)] = true
	return true
}

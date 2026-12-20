package audit

import (
	"go/token"
	"go/types"
	"math/big"

	"golang.org/x/tools/go/ssa"
)

// A node is an integer SSA value, len/cap of an immutable slice header,
// or the distinguished zero. Never conflate loads through the same address.
type term struct {
	value   ssa.Value
	measure string
}

var zeroTerm term

type limit struct {
	to    term
	delta *big.Int
}
type intervals struct {
	contextual bool
	proofs     map[*ssa.Function]*summary
	literals   map[types.Object]int64
	sizes      types.Sizes
	edges      map[term][]limit
	seen       map[term]bool
	nonzero    map[term]bool
}

func limits(sizes types.Sizes, t types.Type) (lo, hi *big.Int) {
	basic, ok := t.Underlying().(*types.Basic)
	if !ok || basic.Info()&types.IsInteger == 0 || sizes == nil {
		return nil, nil
	}
	bits := uint(8 * sizes.Sizeof(basic))
	if bits == 0 || bits > 64 {
		return nil, nil
	}
	lo = new(big.Int)
	if basic.Info()&types.IsUnsigned == 0 {
		bits--
		lo.Neg(new(big.Int).Lsh(big.NewInt(1), bits))
	}
	hi = new(big.Int).Lsh(big.NewInt(1), bits)
	hi.Sub(hi, big.NewInt(1))
	return
}

// Record x - y <= d. Arbitrary precision is needed even for int64,
// e.g. negating MinInt64 or multiplying two upper bounds.
func (a *intervals) add(x, y term, d *big.Int) {
	if a == nil || a.edges == nil || d == nil {
		return
	}
	a.edges[y] = append(a.edges[y], limit{x, d})
}
func (a *intervals) equal(x, y term, d *big.Int) {
	a.add(x, y, d)
	a.add(y, x, new(big.Int).Neg(d))
}
func (a *intervals) span(x term, lo, hi *big.Int) {
	if lo != nil {
		a.add(zeroTerm, x, new(big.Int).Neg(lo))
	}
	if hi != nil {
		a.add(x, zeroTerm, hi)
	}
}

// Each path supplies an upper bound. Truncation loses precision only.
func (a *intervals) upper(x, y term) *big.Int {
	dist := map[term]*big.Int{y: new(big.Int)}
	queue := []term{y}
	for steps := 0; len(queue) > 0 && steps < 128; steps++ {
		from := queue[0]
		queue = queue[1:]
		for _, e := range a.edges[from] {
			next := new(big.Int).Add(dist[from], e.delta)
			if old := dist[e.to]; old == nil || next.Cmp(old) < 0 {
				dist[e.to] = next
				queue = append(queue, e.to)
			}
		}
	}
	return dist[x]
}
func (a *intervals) le(x, y term) bool {
	d := a.upper(x, y)
	return d != nil && d.Sign() <= 0
}

func (a *intervals) measure(v ssa.Value, kind string) term {
	x := term{v, kind}
	if a == nil || a.seen == nil || v == nil {
		return x
	}
	if a.seen[x] {
		return x
	}
	a.seen[x] = true
	_, maxInt := limits(a.sizes, types.Typ[types.Int])
	a.span(x, new(big.Int), maxInt)
	t := v.Type().Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}
	if arr, ok := t.(*types.Array); ok {
		a.equal(x, zeroTerm, big.NewInt(arr.Len()))
		return x
	}
	if _, slice := t.(*types.Slice); slice && kind == "len" {
		a.add(x, a.measure(v, "cap"), new(big.Int))
	}
	switch s := v.(type) {
	case *ssa.Call:
		a.applyResult(s, x)
		a.stringResult(s, x)
	case *ssa.Const:
		if s.IsNil() {
			a.equal(x, zeroTerm, new(big.Int))
		} else if b, ok := t.(*types.Basic); ok && b.Info()&types.IsString != 0 {
			a.equal(x, zeroTerm, big.NewInt(int64(len(text(s)))))
		}
	case *ssa.UnOp:
		if g, ok := s.X.(*ssa.Global); ok && s.Op == token.MUL && kind == "len" {
			if n, ok := a.literals[g.Object()]; ok {
				a.add(x, zeroTerm, big.NewInt(n))
			}
		}
	case *ssa.MakeSlice:
		size := s.Len
		if kind == "cap" {
			size = s.Cap
		}
		a.equal(x, a.value(size), new(big.Int))
	case *ssa.Slice:
		end := s.High
		if kind == "cap" {
			end = s.Max
		}
		bound := a.measure(s.X, kind)
		if end != nil {
			bound = a.value(end)
		}
		if s.Low == nil {
			a.equal(x, bound, new(big.Int))
		} else if n, ok := integer(s.Low); ok {
			a.equal(x, bound, new(big.Int).Neg(big.NewInt(n)))
		} else {
			a.add(x, bound, new(big.Int))
		}
	}
	return x
}

func (a *intervals) value(v ssa.Value) term {
	if v == nil {
		return zeroTerm
	}
	if c, ok := v.(*ssa.Call); ok {
		if b, ok := c.Common().Value.(*ssa.Builtin); ok && (b.Name() == "len" || b.Name() == "cap") {
			base := c.Common().Args[0]
			switch base.Type().Underlying().(type) {
			case *types.Slice, *types.Basic:
				return a.measure(base, b.Name())
			}
		}
	}
	x := term{value: v}
	if a.seen[x] {
		return x
	}
	a.seen[x] = true
	lo, hi := limits(a.sizes, v.Type())
	if lo == nil {
		return x
	}
	a.span(x, lo, hi)
	if c, ok := v.(*ssa.Const); ok && c.Value != nil {
		if n, ok := new(big.Int).SetString(c.Value.ExactString(), 10); ok {
			a.equal(x, zeroTerm, n)
		}
	}
	// Relations for computed values are used only downstream. A summary
	// is accepted only if every arithmetic instruction itself is checked.
	switch op := v.(type) {
	case *ssa.Call:
		a.applyResult(op, x)
		a.extrema(op, x)
		a.searchResult(op, x)
	case *ssa.BinOp:
		a.computed(op, x)
		if a.contextual {
			break
		}
		if n, ok := integer(op.Y); ok && (op.Op == token.ADD || op.Op == token.SUB) {
			d := big.NewInt(n)
			if op.Op == token.SUB {
				d.Neg(d)
			}
			a.equal(x, a.value(op.X), d)
		}
	case *ssa.Convert:
		if a.contextual {
			break
		}
		if b, ok := op.X.Type().Underlying().(*types.Basic); ok && b.Info()&types.IsInteger != 0 {
			a.equal(x, a.value(op.X), new(big.Int))
		}
	case *ssa.Phi:
		// The join of constant alternatives is their convex hull.
		if len(op.Edges) > 0 {
			first := true
			var minVal, maxVal int64
			for _, edge := range op.Edges {
				n, ok := integer(edge)
				if !ok {
					a.induction(op, x, hi)
					return x
				}
				if first || n < minVal {
					minVal = n
				}
				if first || n > maxVal {
					maxVal = n
				}
				first = false
			}
			a.span(x, big.NewInt(minVal), big.NewInt(maxVal))
		}
	}
	return x
}

// Recognize the compiler's range counter and ordinary unit steps.
// No incoming path may bypass the initializer or the guarded back edge.
func (a *intervals) induction(p *ssa.Phi, x term, hi *big.Int) {
	if p == nil || len(p.Edges) != 2 {
		return
	}
	head := p.Block()
	branch, ok := head.Instrs[len(head.Instrs)-1].(*ssa.If)
	if !ok {
		return
	}
	cmp, ok := branch.Cond.(*ssa.BinOp)
	if !ok {
		return
	}
	body := head.Succs[0]
	if len(body.Preds) != 1 {
		return
	}
	for i, v := range p.Edges {
		step, ok := v.(*ssa.BinOp)
		if !ok || step.X != p || !body.Dominates(head.Preds[i]) || head.Dominates(head.Preds[1-i]) {
			continue
		}
		one, ok := integer(step.Y)
		if !ok || one != 1 {
			continue
		}
		init := p.Edges[1-i]
		n, literal := integer(init)
		switch {
		case step.Op == token.ADD && cmp.Op == token.LSS && literal:
			if cmp.X == step && step.Block() == head && n == -1 {
				a.span(x, big.NewInt(-1), new(big.Int).Sub(hi, big.NewInt(1)))
			} else if cmp.X == p && body.Dominates(step.Block()) {
				a.span(x, big.NewInt(n), nil)
			}
		case step.Op == token.SUB && cmp.X == p && cmp.Op == token.GTR && body.Dominates(step.Block()):
			a.add(x, a.value(init), new(big.Int))
		}
	}
}

func emptyIntervals(memo summaries) *intervals {
	return &intervals{proofs: memo.proofs, sizes: memo.sizes, literals: memo.literals, edges: map[term][]limit{}, seen: map[term]bool{}, nonzero: map[term]bool{}}
}
func newIntervals(b *ssa.BasicBlock, memo summaries) *intervals {
	return blockIntervals(b, memo, false)
}
func blockIntervals(b *ssa.BasicBlock, memo summaries, contextual bool) *intervals {
	a := emptyIntervals(memo)
	a.contextual = contextual
	for parent := b.Idom(); parent != nil; parent = parent.Idom() {
		branch, ok := parent.Instrs[len(parent.Instrs)-1].(*ssa.If)
		if !ok {
			continue
		}
		for i, next := range parent.Succs {
			if len(next.Preds) == 1 && next.Dominates(b) {
				a.stringGuard(branch.Cond, i == 0)
			}
		}
		cmp, ok := branch.Cond.(*ssa.BinOp)
		if !ok {
			continue
		}
		basic, ok := cmp.X.Type().Underlying().(*types.Basic)
		if !ok || basic.Info()&types.IsInteger == 0 {
			continue
		}
		for i, next := range parent.Succs {
			if len(next.Preds) != 1 || !next.Dominates(b) {
				continue
			}
			x, y := a.value(cmp.X), a.value(cmp.Y)
			op := cmp.Op
			if i == 1 {
				switch op {
				case token.LSS:
					op = token.GEQ
				case token.LEQ:
					op = token.GTR
				case token.GTR:
					op = token.LEQ
				case token.GEQ:
					op = token.LSS
				case token.EQL:
					op = token.NEQ
				case token.NEQ:
					op = token.EQL
				}
			}
			switch op {
			case token.GTR:
				a.add(y, x, big.NewInt(-1))
			case token.GEQ:
				a.add(y, x, new(big.Int))
			case token.LSS:
				a.add(x, y, big.NewInt(-1))
			case token.LEQ:
				a.add(x, y, new(big.Int))
			case token.EQL:
				a.equal(x, y, new(big.Int))
			case token.NEQ:
				if n, ok := integer(cmp.Y); ok && n == 0 {
					a.nonzero[x] = true
				}
				if n, ok := integer(cmp.X); ok && n == 0 {
					a.nonzero[y] = true
				}
				if a.le(x, y) {
					a.add(x, y, big.NewInt(-1))
				} else if a.le(y, x) {
					a.add(y, x, big.NewInt(-1))
				}
			}
		}
	}
	return a
}

func (a *intervals) arithmetic(op *ssa.BinOp) bool {
	if a == nil || op == nil {
		return false
	}
	if t, ok := op.Type().Underlying().(*types.Basic); ok && t.Info()&types.IsString != 0 && op.Op == token.ADD {
		return a.concat(op)
	}
	low, high := limits(a.sizes, op.Type())
	if low == nil {
		return false
	}
	x, y := a.value(op.X), a.value(op.Y)
	if op.Op == token.SUB {
		hi, neg := a.upper(x, y), a.upper(y, x)
		return hi != nil && neg != nil && hi.Cmp(high) <= 0 && neg.Cmp(new(big.Int).Neg(low)) <= 0
	}
	xl, xh := a.upper(zeroTerm, x), a.upper(x, zeroTerm)
	yl, yh := a.upper(zeroTerm, y), a.upper(y, zeroTerm)
	if xl == nil || xh == nil || yl == nil || yh == nil {
		return false
	}
	xl.Neg(xl)
	yl.Neg(yl)
	if op.Op == token.ADD {
		return new(big.Int).Add(xl, yl).Cmp(low) >= 0 && new(big.Int).Add(xh, yh).Cmp(high) <= 0
	}
	if op.Op == token.QUO || op.Op == token.REM {
		if yl.Sign() <= 0 && yh.Sign() >= 0 && !a.nonzero[y] {
			return false
		}
		// A signed minimum divided by -1 cannot be represented.
		minusOne := big.NewInt(-1)
		return op.Op == token.REM || xl.Cmp(low) > 0 || yl.Cmp(minusOne) > 0 || yh.Cmp(minusOne) < 0
	}
	if op.Op != token.MUL {
		return false
	}
	for _, u := range []*big.Int{xl, xh} {
		for _, v := range []*big.Int{yl, yh} {
			product := new(big.Int).Mul(u, v)
			if product.Cmp(low) < 0 || product.Cmp(high) > 0 {
				return false
			}
		}
	}
	return true
}

func (a *intervals) index(base, index ssa.Value) bool {
	i := a.value(index)
	length := a.measure(base, "len")
	d := a.upper(i, length)
	return d != nil && d.Sign() < 0 && a.le(zeroTerm, i)
}
func (a *intervals) slice(s *ssa.Slice) bool {
	if s == nil || a == nil {
		return false
	}
	low := a.value(s.Low)
	high := a.measure(s.X, "len")
	maxBound := high
	if _, str := s.X.Type().Underlying().(*types.Basic); !str {
		maxBound = a.measure(s.X, "cap")
	}
	if s.High != nil {
		high = a.value(s.High)
	}
	if s.Max != nil {
		bound := a.value(s.Max)
		if !a.le(bound, maxBound) {
			return false
		}
		maxBound = bound
	}
	return a.le(zeroTerm, low) && a.le(low, high) && a.le(high, maxBound)
}

// A bounded allocation avoids platform-dependent runtime allocation
// limits. Larger requests remain open, even when len <= cap is proven.
func (a *intervals) small(t types.Type, n *big.Int) bool {
	if n == nil || n.Sign() < 0 || a.sizes == nil {
		return false
	}
	slice, ok := t.Underlying().(*types.Slice)
	if !ok {
		return false
	}
	size := a.sizes.Sizeof(slice.Elem())
	return size >= 0 && n.Cmp(big.NewInt((1<<20)/max(1, size))) <= 0
}
func (a *intervals) makeSlice(s *ssa.MakeSlice) bool {
	if s == nil || a == nil {
		return false
	}
	length, capacity := a.value(s.Len), a.value(s.Cap)
	return a.le(zeroTerm, length) && a.le(length, capacity) && a.small(s.Type(), a.upper(capacity, zeroTerm))
}
func (a *intervals) appendSafe(c *ssa.Call) bool {
	args := c.Common().Args
	if len(args) != 2 {
		return false
	}
	used, extra := a.measure(args[0], "len"), a.measure(args[1], "len")
	capacity := a.measure(args[0], "cap")
	n := a.upper(extra, zeroTerm)
	if n == nil {
		return false
	}
	if gap := a.upper(used, capacity); gap != nil && new(big.Int).Add(gap, n).Sign() <= 0 {
		return true
	}
	if i := appendCounter(c); i != nil {
		a.add(used, a.value(i), new(big.Int))
	}
	count := a.upper(used, zeroTerm)
	return count != nil && a.small(c.Type(), new(big.Int).Add(count, n))
}

// A nil accumulator receiving exactly one element per range back edge
// has length i at the start of iteration i. No constraint is inferred for
// arbitrary append chains, skipped increments or an unknown initial slice.
func appendCounter(call *ssa.Call) ssa.Value {
	args := call.Common().Args
	out, ok := args[0].(*ssa.Phi)
	if !ok || len(out.Edges) != 2 {
		return nil
	}
	single, ok := args[1].(*ssa.Slice)
	if !ok || single.Low != nil || single.High != nil || single.Max != nil {
		return nil
	}
	ptr, ok := single.X.Type().Underlying().(*types.Pointer)
	if !ok {
		return nil
	}
	arr, ok := ptr.Elem().Underlying().(*types.Array)
	if !ok || arr.Len() != 1 {
		return nil
	}
	head := out.Block()
	branch, ok := head.Instrs[len(head.Instrs)-1].(*ssa.If)
	if !ok {
		return nil
	}
	cmp, ok := branch.Cond.(*ssa.BinOp)
	if !ok || cmp.Op != token.LSS {
		return nil
	}
	step, ok := cmp.X.(*ssa.BinOp)
	if !ok || step.Op != token.ADD || step.Block() != head || !types.Identical(step.Type(), types.Typ[types.Int]) {
		return nil
	}
	n, ok := integer(step.Y)
	if !ok || n != 1 {
		return nil
	}
	prev, ok := step.X.(*ssa.Phi)
	if !ok || prev.Block() != head {
		return nil
	}
	body := head.Succs[0]
	if len(body.Preds) != 1 || !body.Dominates(call.Block()) {
		return nil
	}
	for i, v := range out.Edges {
		if v != call || !nilValue(out.Edges[1-i]) || prev.Edges[i] != step || !body.Dominates(head.Preds[i]) || head.Dominates(head.Preds[1-i]) {
			continue
		}
		if init, ok := integer(prev.Edges[1-i]); ok && init == -1 {
			return step
		}
	}
	return nil
}

// Check negation or an integer conversion before using the result's
// mathematical value in a subsequent comparison.
func (a *intervals) fits(v ssa.Value, target types.Type, negate bool) bool {
	if a == nil || v == nil {
		return false
	}
	low, high := limits(a.sizes, target)
	if low == nil {
		return false
	}
	if src, _ := limits(a.sizes, v.Type()); src == nil {
		return false
	}
	x := a.value(v)
	neg, top := a.upper(zeroTerm, x), a.upper(x, zeroTerm)
	if neg == nil || top == nil {
		return false
	}
	if negate {
		neg, top = top, neg
	}
	return neg.Neg(neg).Cmp(low) >= 0 && top.Cmp(high) <= 0
}

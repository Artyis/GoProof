package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"strconv"
)

func (v *engine) makeSlice(c *ast.CallExpr, sl *types.Slice, s state) value {
	if !scalarType(sl.Elem()) {
		reject("unsupported slice element")
	}
	n := v.expr(c.Args[1], s, nil).integer()
	capacity := n
	if len(c.Args) == 3 {
		capacity = v.expr(c.Args[2], s, nil).integer()
	}
	_, maxInt := integerBounds(v.pkg, types.Typ[types.Int])
	v.fail(s.path, fmt.Sprintf("(not (<= 0 %s %s %s))", n, capacity, maxInt), "invalid slice size")
	// Allocation failures depend on the target runtime. Do not prove that
	// arbitrarily large allocations succeed or prescribe a runtime panic.
	width := v.pkg.TypesSizes.Sizeof(sl.Elem())
	if width < 1 {
		reject("unsupported slice element size")
	}
	v.checks = append(v.checks, check{fmt.Sprintf("(and %s (> %s %d))", s.path, capacity, (1<<20)/width), "slice allocation exceeds model budget", true})
	cell := types.NewVar(c.Pos(), nil, "", sl)
	a := v.array(sl.Elem(), capacity, "", true)
	a.freshSlice = true
	s.vars[cell] = value{data: a}
	return value{data: &aggregate{cell: cell, nilFlag: "false", elem: sl.Elem(), length: n, capacity: capacity}}
}

// copy reads the pre-write array even for overlapping views. A reachable
// longer transfer blocks a proof before any truncated write can be observed.
func (v *engine) copySlice(c *ast.CallExpr, s *state) value {
	dst, src := v.expr(c.Args[0], *s, nil), v.expr(c.Args[1], *s, nil)
	d, b := dst.object(), src.object()
	if b.text || b.length == "" || d.length == "" {
		reject("copy requires scalar slices")
	}
	count := v.bind(value{term: fmt.Sprintf("(ite (< %s %s) %s %s)", d.length, b.length, d.length, b.length)})
	if d.cell == nil || b.cell == nil {
		return count
	}
	const budget = 16
	v.checks = append(v.checks, check{fmt.Sprintf("(and %s (> %s %d))", s.path, count.term, budget), "copy exceeds model budget", true})
	a := *s.vars[d.cell].object()
	sort := "Int"
	if isBool(a.elem) {
		sort = "Bool"
	}
	for j := 0; j < budget; j++ {
		i := value{term: strconv.Itoa(j)}
		active := "(< " + i.term + " " + count.term + ")"
		before := *s
		before.path = v.guard(s.path, active)
		elem := v.read(src, i, before)
		updated := store(&a, v.absolute(dst, i), elem)
		name := fmt.Sprintf("a%d", v.seq)
		v.seq++
		fmt.Fprintf(&v.script, "(declare-const %s (Array Int %s))\n(assert (= %s (ite %s %s %s)))\n", name, sort, name, active, updated.data.array, a.array)
		a.array = name
	}
	v.writeCell(d.cell, value{data: &a}, s)
	return count
}

// Freeze indices and slice headers before assignment, then commit in source
// order. Re-read backing storage so repeated destinations obey last-write wins.
func (v *engine) parallelAssign(n *ast.AssignStmt, s *state) {
	type target struct{ base, index value }
	targets := make([]target, len(n.Lhs))
	for i, e := range n.Lhs {
		switch l := ast.Unparen(e).(type) {
		case *ast.Ident:
		case *ast.IndexExpr:
			if _, ok := v.pkg.TypesInfo.TypeOf(l.X).Underlying().(*types.Slice); !ok {
				reject("parallel index requires slice")
			}
			targets[i] = target{v.expr(l.X, *s, nil), v.expr(l.Index, *s, nil)}
		default:
			reject("unsupported parallel destination")
		}
	}
	values := make([]value, len(n.Rhs))
	for i, r := range n.Rhs {
		values[i] = v.expr(r, *s, nil)
		if typ := v.pkg.TypesInfo.TypeOf(n.Lhs[i]); typ != nil && types.IsInterface(v.concrete(typ)) {
			values[i] = v.box(values[i], v.pkg.TypesInfo.TypeOf(r))
		}
	}
	for i, l := range n.Lhs {
		t := targets[i]
		if t.base.data == nil {
			v.write(l, values[i], s)
			continue
		}
		updated := store(v.indexed(t.base, t.index, *s), v.absolute(t.base, t.index), values[i])
		if t.base.data.cell != nil {
			v.writeCell(t.base.data.cell, updated, s)
		}
	}
}

// With a single pointer input to a flat struct, its scalar fields and slice
// headers cannot overlap backing arrays of integer or boolean slices.
func (v *engine) independentHeader(cell types.Object) bool {
	if len(v.heap.inputs) != 1 || v.heap.inputs[0].cell != cell || v.heap.uncertain {
		return false
	}
	st, ok := cell.Type().Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for f := range st.Fields() {
		if _, ok := f.Type().Underlying().(*types.Slice); !ok && !scalarType(f.Type()) {
			return false
		}
	}
	return true
}

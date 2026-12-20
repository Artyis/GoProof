package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
)

// A map reference points to immutable snapshots of the value and membership
// arrays. Distinguish a missing key from a present key holding the zero value.
func (v *engine) dictionary(t *types.Map, name string, s *state, kind string) value {
	if !scalarType(t.Key()) || isBool(t.Key()) || !scalarType(t.Elem()) {
		reject("maps require integer keys and integer or boolean values")
	}
	ref := &aggregate{dictionary: true, elem: t.Elem(), nilFlag: "true"}
	if kind == "nil" {
		return value{data: ref}
	}
	if s == nil {
		reject("nested map reference")
	}
	ref.cell = types.NewVar(token.NoPos, nil, "", t)
	a := v.array(t.Elem(), "", name, kind == "empty")
	ref.nilFlag = "false"
	a.present = "((as const (Array Int Bool)) false)"
	if kind == "input" {
		v.references++
		ref.nilFlag = v.scalar(types.Typ[types.Bool], "nil("+name+")").term
		a.present = fmt.Sprintf("keys%d", v.seq)
		v.seq++
		fmt.Fprintf(&v.script, "(declare-const %s (Array Int Bool))\n", a.present)
	}
	s.vars[ref.cell] = value{data: a}
	return value{data: ref}
}
func (v *engine) lookup(x, i value, s state) (value, value) {
	ref := x.object()
	if !ref.dictionary {
		reject("map expected")
	}
	zero := v.zero(ref.elem)
	if ref.cell == nil {
		return zero, value{term: "false", boolean: true}
	}
	a := s.vars[ref.cell].object()
	key := i.integer()
	ok := v.bind(value{boolean: true, term: "(and (not " + ref.nilFlag + ") (select " + a.present + " " + key + "))"})
	y := v.selectAt(a, a.array, key)
	if a.label != "" && !v.abstract && a.original == a.array {
		idx := v.bind(value{term: key}).term
		v.reads = append(v.reads, observation{"has(" + a.label + ")", idx, v.guard(s.path, "true"), ok.term}, observation{a.label, idx, v.guard(s.path, ok.term), y.term})
	}
	return v.bind(value{boolean: y.boolean, term: "(ite " + ok.term + " " + y.term + " " + zero.term + ")"}), ok
}
func (v *engine) putMap(x, i, y value, s *state, remove bool) {
	ref := x.object()
	if !ref.dictionary {
		reject("map expected")
	}
	if !remove {
		v.fail(s.path, ref.nilFlag, "assignment to entry in nil map")
	}
	if ref.cell == nil {
		return
	}
	a := s.vars[ref.cell].object()
	b := *a
	if !remove {
		b = *store(a, i, y).data
	}
	b.present = fmt.Sprintf("(store %s %s %t)", a.present, i.integer(), !remove)
	v.writeCell(ref.cell, value{data: &b}, s)
}
func (v *engine) mapLiteral(t *types.Map, n *ast.CompositeLit, s state) value {
	x := v.dictionary(t, "", &s, "empty")
	seen := map[string]bool{}
	for _, e := range n.Elts {
		kv := e.(*ast.KeyValueExpr)
		key := v.pkg.TypesInfo.Types[kv.Key].Value
		if key == nil || seen[key.ExactString()] {
			reject("map literal requires distinct constant keys")
		}
		seen[key.ExactString()] = true
		v.putMap(x, v.expr(kv.Key, s, nil), v.expr(kv.Value, s, nil), &s, false)
	}
	return x
}
func (v *engine) builtinName(c *ast.CallExpr) string {
	id, ok := ast.Unparen(c.Fun).(*ast.Ident)
	if !ok {
		return ""
	}
	if b, ok := v.pkg.TypesInfo.ObjectOf(id).(*types.Builtin); ok {
		return b.Name()
	}
	return ""
}

package main

import (
	"fmt"
	"go/types"
	"slices"
)

// Address zero denotes nil. Equality of integer addresses gives a transitive
// alias relation without enumerating partitions of all pointer parameters.
type link struct {
	other     types.Object
	condition string
}
type heap struct {
	inputs    []*aggregate
	links     map[types.Object][]link
	uncertain bool
}

func plain(t types.Type) bool {
	if scalarType(t) {
		return true
	}
	if s, ok := t.Underlying().(*types.Struct); ok && s.NumFields() > 0 {
		for f := range s.Fields() {
			if !plain(f.Type()) {
				return false
			}
		}
		return true
	}
	return false
}
func (v *engine) trackPointer(a *aggregate, name string, s *state) {
	h := &v.heap
	if h.links == nil {
		h.links = map[types.Object][]link{}
	}
	a.label = name
	a.address = v.bind(value{}).term
	fmt.Fprintf(&v.script, "(assert (and (>= %s 0) (= %s (= %s 0))))\n", a.address, a.nilFlag, a.address)
	for _, other := range h.inputs {
		// Go permits (*int)(p) when p is *Count and type Count int.
		// Different names do not imply disjoint storage.
		sameScalar := scalarType(a.elem) && scalarType(other.elem) && types.Identical(a.elem.Underlying(), other.elem.Underlying())
		if !sameScalar && (!types.Identical(a.elem, other.elem) || !plain(a.elem)) {
			// A pointer into a field can overlap the enclosing object. Do not
			// assume disjoint storage for differently shaped roots.
			if !scalarType(a.elem) || !scalarType(other.elem) {
				h.uncertain = true
			}
			continue
		}
		alias := v.bind(value{boolean: true, term: fmt.Sprintf("(and (not %s) (= %s %s))", a.nilFlag, a.address, other.address)})
		v.witnesses["alias("+other.label+","+name+")"] = alias
		h.links[a.cell] = append(h.links[a.cell], link{other.cell, alias.term})
		h.links[other.cell] = append(h.links[other.cell], link{a.cell, alias.term})
		v.sameStorage(a.elem, s.vars[a.cell], s.vars[other.cell], alias.term)
	}
	h.inputs = append(h.inputs, a)
}
func (v *engine) sameStorage(t types.Type, x, y value, cond string) {
	if st, ok := t.Underlying().(*types.Struct); ok {
		for f := range st.Fields() {
			v.sameStorage(f.Type(), field(x, f.Name()), field(y, f.Name()), cond)
		}
		return
	}
	fmt.Fprintf(&v.script, "(assert (=> %s (= %s %s)))\n", cond, x.term, y.term)
}
func (v *engine) mergeStorage(t types.Type, x, y value, cond string) value {
	if st, ok := t.Underlying().(*types.Struct); ok {
		result := y
		for f := range st.Fields() {
			result = setField(result, f.Name(), v.mergeStorage(f.Type(), field(x, f.Name()), field(y, f.Name()), cond))
		}
		return result
	}
	if x.data != nil || y.data != nil || x.boolean != y.boolean {
		reject("incompatible aliased cells")
	}
	return v.bind(value{term: "(ite " + cond + " " + x.term + " " + y.term + ")", boolean: x.boolean})
}
func (v *engine) pointerEqual(a, b *aggregate) string {
	if a.length != "" || b.length != "" || a.dictionary || b.dictionary || a.boxed || b.boxed || a.nilFlag == "" || b.nilFlag == "" {
		reject("unsupported pointer comparison")
	}
	if a.cell == nil {
		return b.nilFlag
	}
	if b.cell == nil {
		return a.nilFlag
	}
	if a.cell == b.cell && slices.Equal(a.projection, b.projection) {
		return "true"
	}
	if a.projected || b.projected {
		reject("projected pointer alias")
	}
	if len(a.projection) != 0 || len(b.projection) != 0 {
		reject("possible overlapping field addresses")
	}
	if !types.Identical(a.cell.Type(), b.cell.Type()) || !plain(a.cell.Type()) {
		reject("unresolved pointer equality")
	}
	if a.address != "" && b.address != "" {
		return "(= " + a.address + " " + b.address + ")"
	}
	// A fresh local with nonzero size cannot alias a live input.
	return "false"
}

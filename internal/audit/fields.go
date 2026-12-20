package audit

import (
	"go/types"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// Field paths belong to a parameter at entry. The '*' separates a
// pointer load from an inline (embedded or ordinary) struct field.
type fieldCondition struct {
	arg   int
	path  string
	label string
}

func (m memory) requireField(loc location, r *summary) bool {
	if m.slots[loc] {
		return true
	}
	param, ok := loc.root.(*ssa.Parameter)
	if !ok || !m.clean || !strings.HasPrefix(loc.path, ".") || strings.HasSuffix(loc.path, "*") {
		return false
	}
	ptr, ok := param.Type().Underlying().(*types.Pointer)
	if !ok {
		return false
	}
	typ := ptr.Elem()
	label := termName(term{value: param})
	for _, step := range strings.Split(loc.path[1:], ".") {
		index, err := strconv.Atoi(strings.TrimSuffix(step, "*"))
		s, ok := typ.Underlying().(*types.Struct)
		if err != nil || !ok || index < 0 || index >= s.NumFields() {
			return false
		}
		f := s.Field(index)
		label += "." + f.Name()
		typ = f.Type()
		if strings.HasSuffix(step, "*") {
			inner, ok := typ.Underlying().(*types.Pointer)
			if !ok {
				return false
			}
			typ = inner.Elem()
		}
	}
	switch typ.Underlying().(type) {
	case *types.Pointer, *types.Map:
	default:
		return false
	}
	req := fieldCondition{paramIndex(param), loc.path, label + " != nil"}
	if !slices.Contains(r.fields, req) {
		r.fields = append(r.fields, req)
	}
	return true
}

func (c fieldCondition) bind(m memory, args []ssa.Value) (location, bool) {
	if c.arg < 0 || c.arg >= len(args) || args[c.arg] == nil {
		return location{}, false
	}
	loc := m.address(args[c.arg])
	loc.path += c.path
	return loc, true
}

// Only disjoint inline fields of the exact same object survive a store.
// A path crossing a pointer can alias another branch of the object.
func siblings(x, y location) bool {
	if x.root != y.root || x.path == "" || y.path == "" || strings.Contains(x.path, "*") || strings.Contains(y.path, "*") {
		return false
	}
	return x.path != y.path && !strings.HasPrefix(x.path, y.path+".") && !strings.HasPrefix(y.path, x.path+".")
}

func (m *memory) write(s *ssa.Store) {
	known := m.known(s.Val)
	target := m.address(s.Addr)
	for loc := range m.slots {
		if !siblings(target, loc) {
			delete(m.slots, loc)
		}
	}
	for loc := range m.contents {
		if !siblings(target, loc) {
			delete(m.contents, loc)
		}
	}
	clear(m.reads)
	m.clean = false
	// A store may have changed a link in its own access path. Refer
	// to the already computed address when recording the new contents.
	loc := m.address(s.Addr)
	if known {
		m.slots[loc] = true
	}
	switch s.Val.(type) {
	case *ssa.Function, *ssa.MakeClosure, *ssa.MakeInterface:
		m.contents[loc] = s.Val
	}
}

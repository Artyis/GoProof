package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
)

// Structs and arrays are immutable snapshots. A reference identifies a cell in
// state.vars, so copies of a pointer or slice observe writes on the same path.
type aggregate struct {
	freshSlice                 bool
	readBytes, readError       bool
	jsonPayload                bool
	projected                  bool
	opaqueInterface            bool
	literal                    *string
	address                    string
	projection                 []string
	fp                         int
	boxed                      bool
	dynamic                    types.Type
	payload                    *value
	dictionary                 bool
	present                    string
	text                       bool
	fields                     map[string]value
	elem                       types.Type
	length, array, nilFlag     string
	capacity, offset, original string
	cell                       types.Object
	label                      string
}

func (x value) integer() string {
	if x.data != nil || x.boolean || x.term == "" {
		reject("integer expected")
	}
	return x.term
}
func (x value) object() *aggregate {
	if x.data == nil {
		reject("aggregate expected")
	}
	return x.data
}
func (v *engine) scalar(t types.Type, name string) value {
	x := v.bind(value{boolean: isBool(t)})
	if !x.boolean {
		fmt.Fprintf(&v.script, "(assert %s)\n", v.bounds(t, x.term))
	}
	if name != "" {
		v.witnesses[name] = x
	}
	return x
}
func (v *engine) fresh(t types.Type, name string, s *state) value {
	return v.makeValue(t, name, s, false)
}
func (v *engine) zero(t types.Type) value { return v.makeValue(t, "", nil, true) }
func (v *engine) makeValue(t types.Type, name string, s *state, zero bool) value {
	t = v.concrete(t)
	if width := floatWidth(t); width != 0 {
		return v.floating(width, name, zero)
	}
	if b, ok := t.Underlying().(*types.Basic); ok && b.Info()&types.IsString != 0 {
		if zero {
			empty := ""
			return v.stringValue("", &empty)
		}
		return v.stringValue(name, nil)
	}
	a := &aggregate{}
	switch b := t.Underlying().(type) {
	case *types.Interface:
		if !zero && isError(t) {
			return errorValue(v.scalar(types.Typ[types.Bool], "nil("+name+")").term)
		}
		if !zero {
			reject("open interface parameter")
		}
		return v.box(nilValue, nil)
	case *types.Map:
		if zero {
			return v.dictionary(b, name, s, "nil")
		}
		return v.dictionary(b, name, s, "input")
	case *types.Struct:
		a.fields = map[string]value{}
		for f := range b.Fields() {
			if f.Embedded() || f.Name() == "_" {
				reject("embedded or blank field unsupported")
			}
			fieldName := ""
			if name != "" {
				fieldName = name + "." + f.Name()
			}
			a.fields[f.Name()] = v.makeValue(f.Type(), fieldName, s, zero)
		}
	case *types.Array:
		a = v.array(b.Elem(), strconv.FormatInt(b.Len(), 10), name, zero)
	case *types.Slice, *types.Pointer:
		if s == nil && !zero {
			reject("nested reference unsupported")
		}
		a.nilFlag = "true"
		if !zero {
			v.references++
			if v.references > 12 {
				reject("input reference budget exceeded")
			}
			a.nilFlag = v.scalar(types.Typ[types.Bool], "nil("+name+")").term
		}
		if p, ok := b.(*types.Pointer); ok {
			a.elem = p.Elem()
			if !zero {
				a.cell = types.NewVar(token.NoPos, nil, "", p.Elem())
				s.vars[a.cell] = v.makeValue(p.Elem(), "*"+name, s, false)
				v.trackPointer(a, name, s)
			}
		} else {
			a.length, a.capacity = "0", "0"
			a.elem = b.(*types.Slice).Elem()
			if !zero {
				a.length = v.scalar(types.Typ[types.Int], "len("+name+")").term
				a.capacity = v.scalar(types.Typ[types.Int], "cap("+name+")").term
				fmt.Fprintf(&v.script, "(assert (and (>= %s 0) (<= %s %s) (=> %s (= %s 0))))\n", a.length, a.length, a.capacity, a.nilFlag, a.capacity)
				a.cell = types.NewVar(token.NoPos, nil, "", t)
				storage := v.array(a.elem, a.length, name, false)
				// Unbounded integer addresses allow both disjoint and overlapping views.
				if types.Identical(a.elem, types.Typ[types.Int]) {
					if v.sliceBases == nil {
						v.sliceBases = map[types.Object]string{a.cell: ""}
						v.intMemory = storage.array
					} else {
						v.sliceBases[a.cell] = v.bind(value{}).term
						storage.array, storage.original = v.intMemory, v.intMemory
					}
				}
				s.vars[a.cell] = value{data: storage}
			}
		}
	default:
		if !zero {
			return v.scalar(t, name)
		}
		if isBool(t) {
			return value{term: "false", boolean: true}
		}
		v.bounds(t, "0")
		return value{term: "0"}
	}
	return value{data: a}
}

func (v *engine) array(t types.Type, length, name string, zero bool) *aggregate {
	sort, init := "Int", "0"
	if isBool(t) {
		sort, init = "Bool", "false"
	} else {
		v.bounds(t, "0")
	}
	a := &aggregate{length: length, capacity: length, elem: t, label: name}
	if zero {
		a.array = "((as const (Array Int " + sort + ")) " + init + ")"
	} else {
		a.array = fmt.Sprintf("a%d", v.seq)
		a.original = a.array
		v.seq++
		fmt.Fprintf(&v.script, "(declare-const %s (Array Int %s))\n", a.array, sort)
	}
	return a
}
func (v *engine) deref(x value, s state) value {
	a := x.object()
	if a.boxed || a.dictionary || a.length != "" || a.nilFlag == "" {
		reject("pointer expected")
	}
	v.fail(s.path, a.nilFlag, "nil pointer dereference")
	if a.cell == nil && a.elem != nil {
		return v.zero(a.elem)
	}
	obj, ok := s.vars[a.cell]
	if !ok {
		reject("unresolved pointer")
	}
	for _, name := range a.projection {
		obj = field(obj, name)
	}
	return obj
}
func (v *engine) indexed(x, i value, s state) *aggregate {
	a := x.object()
	if a.length == "" {
		reject("array or slice expected")
	}
	v.fail(s.path, "(not (and (<= 0 "+i.integer()+") (< "+i.term+" "+a.length+")))", "index out of bounds")
	if a.cell != nil {
		a = s.vars[a.cell].object()
	}
	if a.array == "" {
		if a.nilFlag == "true" && a.elem != nil {
			return v.array(a.elem, "0", "", true)
		}
		reject("missing array storage")
	}
	return a
}

type observation struct {
	name, index, visible, initial string
}

func (v *engine) selectAt(a *aggregate, array, index string) value {
	term := "(select " + array + " " + index + ")"
	// Normalize arbitrary SMT array entries without constraining dead paths.
	if !isBool(a.elem) {
		term = "(ite " + v.bounds(a.elem, term) + " " + term + " 0)"
	}
	return v.bind(value{term: term, boolean: isBool(a.elem)})
}
func (v *engine) absolute(x, i value) value {
	i = v.relative(x, i)
	if base := v.sliceBases[x.data.cell]; base != "" {
		return v.bind(value{term: "(+ " + base + " " + i.integer() + ")"})
	}
	return i
}
func (v *engine) relative(x, i value) value {
	if x.data.offset == "" {
		return i
	}
	return v.bind(value{term: "(+ " + x.data.offset + " " + i.integer() + ")"})
}
func (v *engine) read(x, i value, s state) value {
	if x.data != nil && x.data.dictionary {
		y, _ := v.lookup(x, i, s)
		return y
	}
	a := v.indexed(x, i, s)
	idx := v.absolute(x, i)
	y := v.selectAt(a, a.array, idx.term)
	if a.label != "" && !v.abstract {
		initial := y
		if a.array != a.original {
			initial = v.selectAt(a, a.original, idx.term)
		}
		visible := v.guard(s.path, "(and (<= 0 "+i.term+") (< "+i.term+" "+x.data.length+"))")
		v.reads = append(v.reads, observation{a.label, v.bind(value{term: v.relative(x, i).term}).term, visible, initial.term})
	}
	return y
}
func (v *engine) slice(n *ast.SliceExpr, s state, env map[string]value) value {
	x := v.expr(n.X, s, env)
	a := x.object()
	if a.length == "" || a.capacity == "" {
		reject("expected slice or array")
	}
	b := *a
	if a.text && n.Slice3 {
		reject("three-index string slice")
	}
	if a.array != "" && !a.text {
		id, ok := ast.Unparen(n.X).(*ast.Ident)
		if !ok || env != nil {
			reject("slicing requires a local array variable")
		}
		b.cell = v.pkg.TypesInfo.ObjectOf(id)
		b.nilFlag = "false"
		b.array = ""
	}
	bound := func(e ast.Expr, fallback string) string {
		if e == nil {
			return fallback
		}
		return v.expr(e, s, env).integer()
	}
	low := bound(n.Low, "0")
	high := bound(n.High, a.length)
	max := bound(n.Max, a.capacity)
	v.fail(s.path, "(not (<= 0 "+low+" "+high+" "+max+" "+a.capacity+"))", "slice bounds out of range")
	b.literal = nil
	b.offset = v.relative(x, value{term: low}).term
	if low == "0" {
		b.length = high
	} else {
		b.length = v.bind(value{term: "(- " + high + " " + low + ")"}).term
	}
	b.capacity = v.bind(value{term: "(- " + max + " " + low + ")"}).term
	if b.text {
		b.capacity = b.length
	}
	return value{data: &b}
}
func store(a *aggregate, i, x value) value {
	if x.data != nil || x.boolean != isBool(a.elem) {
		reject("wrong element type")
	}
	b := *a
	b.array = "(store " + a.array + " " + i.integer() + " " + x.term + ")"

	return value{data: &b}
}
func field(x value, name string) value {
	y, ok := x.object().fields[name]
	if !ok {
		reject("unknown field %s", name)
	}
	return y
}
func setField(x value, name string, y value) value {
	field(x, name)
	b := *x.data
	b.fields = maps.Clone(b.fields)
	b.fields[name] = y
	return value{data: &b}
}
func (v *engine) literal(n *ast.CompositeLit, s state) value {
	t := v.pkg.TypesInfo.TypeOf(n)
	var x value
	if m, ok := t.Underlying().(*types.Map); ok {
		return v.mapLiteral(m, n, s)
	}
	var cell types.Object
	if sl, ok := t.Underlying().(*types.Slice); ok {
		cell = types.NewVar(n.Pos(), nil, "", t)
		x = value{data: v.array(sl.Elem(), strconv.Itoa(len(n.Elts)), "", true)}
	} else {
		x = v.zero(t)
	}
	for j, e := range n.Elts {
		switch b := t.Underlying().(type) {
		case *types.Struct:
			name := b.Field(j).Name()
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				name = kv.Key.(*ast.Ident).Name
				e = kv.Value
			}
			if field(x, name).data != nil && field(x, name).data.boxed {
				reject("interface field initializer")
			}
			x = setField(x, name, v.expr(e, s, nil))
		case *types.Array, *types.Slice:
			if _, ok := e.(*ast.KeyValueExpr); ok {
				reject("keyed array literal unsupported")
			}
			x = store(x.data, value{term: strconv.Itoa(j)}, v.expr(e, s, nil))
		default:
			reject("unsupported literal")
		}
	}
	if cell != nil {
		s.vars[cell] = x
		return value{data: &aggregate{length: x.data.length, capacity: x.data.length, cell: cell, nilFlag: "false"}}
	}
	return x
}

func (v *engine) address(e ast.Expr, s state) value {
	var obj types.Object
	switch n := ast.Unparen(e).(type) {
	case *ast.Ident:
		obj = v.pkg.TypesInfo.ObjectOf(n)
		if _, ok := s.vars[obj]; !ok {
			reject("nonlocal address")
		}
	case *ast.StarExpr:
		ptr := v.expr(n.X, s, nil)
		v.deref(ptr, s)
		return ptr
	case *ast.SelectorExpr:
		var base value
		if _, ok := v.pkg.TypesInfo.TypeOf(n.X).Underlying().(*types.Pointer); ok {
			base = v.expr(n.X, s, nil)
		} else {
			base = v.address(n.X, s)
		}
		objValue := v.deref(base, s)
		field(objValue, n.Sel.Name)
		b := *base.data
		b.projection = append(slices.Clone(b.projection), n.Sel.Name)
		b.nilFlag = "false"
		b.elem = v.pkg.TypesInfo.TypeOf(n)
		return value{data: &b}
	case *ast.CompositeLit:
		obj = types.NewVar(n.Pos(), nil, "", v.pkg.TypesInfo.TypeOf(n))
		s.vars[obj] = v.literal(n, s)
	default:
		reject("unsupported address")
	}
	return value{data: &aggregate{cell: obj, nilFlag: "false"}}
}

func (v *engine) update(stmt ast.Stmt, s *state) {
	var lhs ast.Expr
	var rhs value
	op := token.ILLEGAL
	switch n := stmt.(type) {
	case *ast.DeclStmt:
		d := n.Decl.(*ast.GenDecl)
		if d.Tok == token.CONST { // go/types resolved these at compile time.
			return
		}
		if d.Tok != token.VAR {
			reject("only var declarations supported")
		}
		for _, spec := range d.Specs {
			a := spec.(*ast.ValueSpec)
			if len(a.Names) != 1 {
				reject("multiple var declaration")
			}
			o := v.pkg.TypesInfo.Defs[a.Names[0]]
			x := v.zero(o.Type())
			if len(a.Values) > 0 {
				x = v.expr(a.Values[0], *s, nil)
				if types.IsInterface(v.concrete(o.Type())) {
					x = v.box(x, v.pkg.TypesInfo.TypeOf(a.Values[0]))
				}
			}
			if x == nilValue {
				x = v.zero(o.Type())
			}
			s.vars[o] = x
		}
		return
	case *ast.IncDecStmt:
		lhs = n.X
		rhs = value{term: "1"}
		op = token.ADD
		if n.Tok == token.DEC {
			op = token.SUB
		}
	case *ast.AssignStmt:
		if v.http != nil && v.httpAssignment(n, s) {
			return
		}
		if len(n.Lhs) == 2 && len(n.Rhs) == 1 {
			if call, ok := ast.Unparen(n.Rhs[0]).(*ast.CallExpr); ok {
				if x, err, ok := v.parseNumber(call, *s); ok {
					if v.http != nil && ignoredError(n) {
						v.fail(s.path, "(not "+err.data.nilFlag+")", v.location(call)+" discarded numeric parse error")
					}
					v.writePair(n, x, err, s)
					return
				}
			}
			if a, ok := ast.Unparen(n.Rhs[0]).(*ast.TypeAssertExpr); ok {
				y, present := v.assertType(a, *s, true)
				v.writePair(n, y, present, s)
				return
			}
			if idx, ok := ast.Unparen(n.Rhs[0]).(*ast.IndexExpr); ok {
				y, present := v.lookup(v.expr(idx.X, *s, nil), v.expr(idx.Index, *s, nil), *s)
				v.writePair(n, y, present, s)
				return
			}
		}
		if len(n.Lhs) != len(n.Rhs) {
			if c, ok := ast.Unparen(n.Rhs[0]).(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
					if fn, ok := v.pkg.TypesInfo.ObjectOf(sel.Sel).(*types.Func); ok && fn.Pkg() != nil && fn.Pkg() != v.pkg.Types {
						reject("unsupported external call %s", fn.FullName())
					}
				}
			}
			reject("multi-value assignment")
		}
		if len(n.Lhs) > 1 {
			v.parallelAssign(n, s)
			return
		}
		lhs = n.Lhs[0]
		if call, ok := ast.Unparen(n.Rhs[0]).(*ast.CallExpr); ok && v.builtinName(call) == "copy" {
			if _, ok := lhs.(*ast.Ident); !ok || (n.Tok != token.DEFINE && n.Tok != token.ASSIGN) {
				reject("unsupported copy destination")
			}
			rhs = v.copySlice(call, s)
		} else {
			rhs = v.expr(n.Rhs[0], *s, nil)
		}
		if typ := v.pkg.TypesInfo.TypeOf(lhs); typ != nil && types.IsInterface(v.concrete(typ)) {
			rhs = v.box(rhs, v.pkg.TypesInfo.TypeOf(n.Rhs[0]))
		}
		switch n.Tok {
		case token.ASSIGN, token.DEFINE:
		case token.ADD_ASSIGN:
			op = token.ADD
		case token.SUB_ASSIGN:
			op = token.SUB
		case token.QUO_ASSIGN, token.REM_ASSIGN, token.AND_ASSIGN, token.OR_ASSIGN, token.XOR_ASSIGN, token.AND_NOT_ASSIGN, token.SHL_ASSIGN, token.SHR_ASSIGN:
			op = n.Tok - token.ADD_ASSIGN + token.ADD
		case token.MUL_ASSIGN:
			op = token.MUL
		default:
			reject("unsupported assignment")
		}
	default:
		reject("unsupported update")
	}
	if op != token.ILLEGAL {
		old := v.expr(lhs, *s, nil)
		if op == token.QUO || op == token.REM {
			v.write(lhs, v.divide(lhs, *s, op, old, rhs), s)
			return
		}
		if bitOps[op] != "" {
			v.write(lhs, v.bitwise(lhs, op, old, rhs, *s), s)
			return
		}
		if old.data != nil && old.data.text {
			v.write(lhs, v.textOp(old, rhs, op, *s, true), s)
			return
		}
		rhs = v.arithmetic(lhs, *s, true, "("+operators[op]+" "+old.integer()+" "+rhs.integer()+")")
	}
	v.write(lhs, rhs, s)
}
func (v *engine) write(lhs ast.Expr, y value, s *state) {
	if y == nilValue {
		if typ := v.pkg.TypesInfo.TypeOf(lhs); typ != nil {
			y = v.zero(typ)
		}
	}
	switch n := ast.Unparen(lhs).(type) {
	case *ast.Ident:
		if n.Name == "_" {
			return
		}
		obj := v.pkg.TypesInfo.ObjectOf(n)
		if obj != nil && obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope() && v.pure {
			reject("global write in expression call")
		}
		if _, ok := s.vars[obj]; !ok && v.pkg.TypesInfo.Defs[n] == nil {
			reject("nonlocal write %s", n)
		}
		if y == nilValue {
			y = v.zero(obj.Type())
		}
		if types.IsInterface(v.concrete(obj.Type())) && (y.data == nil || !y.data.boxed) {
			reject("implicit interface conversion")
		}
		if v.observe != nil {
			v.observe(obj, true, s.path)
		}
		s.vars[obj] = y
	case *ast.StarExpr:
		x := v.expr(n.X, *s, nil)
		v.deref(x, *s)
		v.writePointer(x.data, y, s)
	case *ast.SelectorExpr:
		x := v.expr(n.X, *s, nil)
		if x.object().nilFlag != "" {
			obj := v.deref(x, *s)
			v.writePointer(x.data, setField(obj, n.Sel.Name, y), s)
		} else {
			v.write(n.X, setField(x, n.Sel.Name, y), s)
		}
	case *ast.IndexExpr:
		x := v.expr(n.X, *s, nil)
		i := v.expr(n.Index, *s, nil)
		if x.object().dictionary {
			v.putMap(x, i, y, s, false)
			return
		}
		updated := store(v.indexed(x, i, *s), v.absolute(x, i), y)
		if x.data.cell != nil {
			v.writeCell(x.data.cell, updated, s)
		} else {
			v.write(n.X, updated, s)
		}
	default:
		reject("unsupported assignment target")
	}
}
func (v *engine) writePointer(a *aggregate, y value, s *state) {
	if a.cell == nil {
		return
	} // deref already emitted the nil obligation
	if len(a.projection) != 0 {
		obj := s.vars[a.cell]
		var parents []value
		for _, name := range a.projection {
			parents = append(parents, obj)
			obj = field(obj, name)
		}
		for i := len(parents) - 1; i >= 0; i-- {
			y = setField(parents[i], a.projection[i], y)
		}
	}
	v.writeCell(a.cell, y, s)
}
func (v *engine) writeCell(cell types.Object, y value, s *state) {
	fresh := y.data != nil && y.data.freshSlice
	_, existed := v.entry.vars[cell]
	// Only storage allocated inside this call is private. A fresh slice
	// passed by the caller is still observable after an expression call.
	if v.pure && !v.disposable[cell] && (!fresh || existed) {
		reject("possible alias or callee side effect")
	}
	ambiguous := v.references > 1 && (len(v.heap.inputs) != v.references || v.heap.uncertain)
	if _, tracked := v.sliceBases[cell]; tracked && len(v.sliceBases) > 1 && (len(v.sliceBases) == v.references || len(v.heap.inputs) == 1 && len(v.sliceBases)+1 == v.references && v.independentHeader(v.heap.inputs[0].cell)) {
		// Witness JSON cannot encode overlapping allocations. Prove universal
		// properties, but never issue a counterexample relying on this layout.
		v.sharedWrite = true
		for other := range v.sliceBases {
			a := *s.vars[other].object()
			a.array = y.object().array
			s.vars[other] = value{data: &a}
		}
		return
	}
	if v.heap.uncertain && v.plan != nil && v.plan.projectReceiver || ambiguous && !fresh && !v.independentHeader(cell) {
		reject("possible alias or callee side effect")
	}
	for _, edge := range v.heap.links[cell] {
		s.vars[edge.other] = v.mergeStorage(cell.Type(), y, s.vars[edge.other], edge.condition)
	}
	s.vars[cell] = y
}

func (v *engine) writePair(n *ast.AssignStmt, x, y value, s *state) {
	for _, lhs := range n.Lhs {
		if _, ok := lhs.(*ast.Ident); !ok {
			reject("pair assignment requires identifiers")
		}
	}
	v.write(n.Lhs[0], x, s)
	v.write(n.Lhs[1], y, s)
}

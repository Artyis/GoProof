package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp/syntax"
	"slices"
)

// A closed effect domain for read-only dependencies. Values are intentionally
// opaque to callers: success, failure and error matching remain nondeterministic.
type readKind uint8

const (
	unsupportedRead readKind = iota
	textArg
	shortText
	dataBytes
	stdError
	openFile
	digestArray
	testBool
	intSize
	null
)

type readerProof struct {
	n                *node
	plan             *proofPlan
	vals             map[types.Object]readKind
	pending, openErr types.Object
	calls            []string
	depth            int
}

func (a *readerProof) obj(e ast.Expr) types.Object {
	if id, ok := e.(*ast.Ident); ok {
		return a.n.pkg.TypesInfo.ObjectOf(id)
	}
	return nil
}
func (a *readerProof) name(c *ast.CallExpr) string {
	v := engine{pkg: a.n.pkg}
	return v.callName(c)
}
func (a *readerProof) callee(c *ast.CallExpr) *node {
	var fn *types.Func
	switch f := c.Fun.(type) {
	case *ast.Ident:
		fn, _ = a.obj(f).(*types.Func)
	case *ast.SelectorExpr:
		if a.n.pkg.TypesInfo.Selections[f] != nil {
			return nil
		}
		fn, _ = a.obj(f.Sel).(*types.Func)
	}
	return a.plan.graph.byFunc[fn]
}

func (a *readerProof) check(n *node, input, output readKind) bool {
	if n == nil || n.Recursive || n.Dynamic != 0 || n.decl.Body == nil || n.pkg.IllTyped || a.depth >= 8 || len(rules(n.decl)) != 0 {
		return false
	}
	sig := n.fn.Signature()
	if sig.Params().Len() != 1 || sig.Variadic() || sig.TypeParams().Len() != 0 || sig.RecvTypeParams().Len() != 0 || a.depth > 0 && sig.Recv() != nil {
		return false
	}
	arg := sig.Params().At(0)
	bytes := types.NewSlice(types.Typ[types.Byte])
	if input == textArg && !types.Identical(arg.Type(), types.Typ[types.String]) || input == dataBytes && !types.Identical(arg.Type(), bytes) {
		return false
	}
	if output == dataBytes {
		if sig.Results().Len() != 2 || !types.Identical(sig.Results().At(0).Type(), bytes) || !isError(sig.Results().At(1).Type()) {
			return false
		}
	} else if sig.Results().Len() != 1 || !types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) {
		return false
	}
	sub := readerProof{n: n, plan: a.plan, vals: map[types.Object]readKind{arg: input}, depth: a.depth + 1}
	list := n.decl.Body.List
	for i, stmt := range list {
		switch x := stmt.(type) {
		case *ast.AssignStmt:
			if !sub.assign(x) {
				return false
			}
		case *ast.IfStmt:
			if x.Init != nil || x.Else != nil || len(x.Body.List) != 1 {
				return false
			}
			ret, ok := x.Body.List[0].(*ast.ReturnStmt)
			if !ok || !sub.returns(ret, output) {
				return false
			}
			if sub.pending != nil {
				if errGuard(n.pkg, x) != sub.openErr {
					return false
				}
				sub.vals[sub.pending] = openFile
				sub.pending, sub.openErr = nil, nil
			} else if id := sub.boundedMatch(x.Cond); id != nil {
				sub.vals[id] = shortText
			} else if sub.expr(x.Cond) != testBool {
				return false
			}
		case *ast.DeferStmt:
			sel, ok := x.Call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Close" || len(x.Call.Args) != 0 || sub.expr(sel.X) != openFile {
				return false
			}
		case *ast.ReturnStmt:
			if i != len(list)-1 || !sub.returns(x, output) {
				return false
			}
			a.calls = append(a.calls, sub.calls...)
			a.calls = append(a.calls, n.Name)
			return true
		default:
			return false
		}
	}
	return false
}
func (a *readerProof) returns(r *ast.ReturnStmt, out readKind) bool {
	if out == shortText {
		return len(r.Results) == 1 && a.expr(r.Results[0]) == shortText
	}
	if len(r.Results) != 2 {
		return false
	}
	x, y := a.expr(r.Results[0]), a.expr(r.Results[1])
	return (x == dataBytes || x == null) && (y == stdError || y == null)
}
func (a *readerProof) assign(x *ast.AssignStmt) bool {
	if x.Tok != token.DEFINE || len(x.Rhs) != 1 || a.pending != nil {
		return false
	}
	var lhs []types.Object
	for _, e := range x.Lhs {
		id, ok := e.(*ast.Ident)
		if !ok || id.Name == "_" {
			return false
		}
		o := a.obj(id)
		if o == nil || a.n.pkg.TypesInfo.Defs[id] == nil && a.vals[o] != stdError {
			return false
		}
		lhs = append(lhs, o)
	}
	if len(lhs) == 1 {
		k := a.expr(x.Rhs[0])
		a.vals[lhs[0]] = k
		return k != unsupportedRead
	}
	c, ok := x.Rhs[0].(*ast.CallExpr)
	if !ok || len(lhs) != 2 || len(c.Args) != 1 || c.Ellipsis.IsValid() {
		return false
	}
	switch a.name(c) {
	case "os.Open":
		if !isReadText(a.expr(c.Args[0])) {
			return false
		}
		a.pending, a.openErr = lhs[0], lhs[1]
	case "io.ReadAll":
		limit, ok := c.Args[0].(*ast.CallExpr)
		if !ok || a.name(limit) != "io.LimitReader" || len(limit.Args) != 2 || a.expr(limit.Args[0]) != openFile {
			return false
		}
		k := a.n.pkg.TypesInfo.Types[limit.Args[1]].Value
		if k == nil || k.Kind() != constant.Int {
			return false
		}
		size, ok := constant.Int64Val(k)
		if !ok || size < 0 || size > 1<<24 {
			return false
		}
		a.vals[lhs[0]] = dataBytes
	default:
		if !isReadText(a.expr(c.Args[0])) || !a.check(a.callee(c), textArg, dataBytes) {
			return false
		}
		a.vals[lhs[0]] = dataBytes
	}
	a.vals[lhs[1]] = stdError
	return true
}
func isReadText(k readKind) bool { return k == textArg || k == shortText }
func (a *readerProof) expr(e ast.Expr) readKind {
	info := a.n.pkg.TypesInfo
	if info.Types[e].IsNil() {
		return null
	}
	if k := info.Types[e].Value; k != nil {
		switch k.Kind() {
		case constant.String:
			if len(constant.StringVal(k)) <= 1<<20 {
				return shortText
			}
			return textArg
		case constant.Int:
			return intSize
		}
	}
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		return a.vals[a.obj(x)]
	case *ast.SelectorExpr:
		if directField(a.n.pkg, x, a.n.fn.Signature().Recv()) && types.Identical(info.TypeOf(x), types.Typ[types.String]) {
			return textArg
		}
	case *ast.BinaryExpr:
		l, r := a.expr(x.X), a.expr(x.Y)
		switch x.Op {
		case token.ADD:
			if l == shortText && r == shortText {
				return textArg
			}
		case token.NEQ, token.EQL:
			if l == stdError && r == null || isReadText(l) && isReadText(r) {
				return testBool
			}
		case token.GTR, token.GEQ, token.LSS, token.LEQ:
			if l == intSize && r == intSize {
				return testBool
			}
		}
	case *ast.SliceExpr:
		if x.Low == nil && x.High == nil && x.Max == nil && a.expr(x.X) == digestArray {
			return dataBytes
		}
	case *ast.CallExpr:
		if x.Ellipsis.IsValid() {
			return unsupportedRead
		}
		if a.name(x) == "path/filepath.Join" {
			for _, arg := range x.Args {
				if !isReadText(a.expr(arg)) {
					return unsupportedRead
				}
			}
			return textArg
		}
		if len(x.Args) != 1 {
			return unsupportedRead
		}
		k := a.expr(x.Args[0])
		if a.obj(x.Fun) == types.Universe.Lookup("len") && k == dataBytes {
			return intSize
		}
		switch a.name(x) {
		case "errors.New":
			if isReadText(k) {
				return stdError
			}
		case "crypto/sha256.Sum256":
			if k == dataBytes {
				return digestArray
			}
		case "encoding/hex.EncodeToString":
			if k == dataBytes {
				return shortText
			}
		default:
			if k == dataBytes && a.check(a.callee(x), dataBytes, shortText) {
				return shortText
			}
		}
	}
	return unsupportedRead
}

// A package-private regexp is usable only if the declaration builds it
// directly and every reference is a direct MatchString invocation.
func (a *readerProof) boundedMatch(e ast.Expr) types.Object {
	neg, ok := e.(*ast.UnaryExpr)
	if !ok || neg.Op != token.NOT {
		return nil
	}
	c, ok := neg.X.(*ast.CallExpr)
	if !ok || len(c.Args) != 1 || a.expr(c.Args[0]) != textArg {
		return nil
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "MatchString" {
		return nil
	}
	obj, ok := a.obj(sel.X).(*types.Var)
	if !ok || obj.Exported() || obj.Pkg() != a.n.pkg.Types || obj.Parent() != obj.Pkg().Scope() {
		return nil
	}
	info := a.n.pkg.TypesInfo
	safe := map[*ast.Ident]bool{}
	found := false
	for _, file := range a.n.pkg.Syntax {
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if m, ok := x.Fun.(*ast.SelectorExpr); ok && m.Sel.Name == "MatchString" && a.obj(m.X) == obj {
					safe[m.X.(*ast.Ident)] = true
				}
			case *ast.ValueSpec:
				if len(x.Names) != 1 || len(x.Values) != 1 || info.Defs[x.Names[0]] != obj {
					return true
				}
				init, ok := x.Values[0].(*ast.CallExpr)
				if !ok || a.name(init) != "regexp.MustCompile" {
					return true
				}
				value := info.Types[init.Args[0]].Value
				if value == nil {
					return true
				}
				re, err := syntax.Parse(constant.StringVal(value), syntax.Perl)
				if err == nil && re.Op == syntax.OpConcat && len(re.Sub) == 3 && re.Sub[0].Op == syntax.OpBeginText && re.Sub[2].Op == syntax.OpEndText {
					middle := re.Sub[1]
					found = middle.Op == syntax.OpRepeat && middle.Max >= 0 && middle.Max <= 1000 && slices.Contains([]syntax.Op{syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL}, middle.Sub[0].Op)
				}
			}
			return true
		})
	}
	for id, use := range info.Uses {
		if use == obj && !safe[id] {
			return nil
		}
	}
	if !found {
		return nil
	}
	return a.obj(c.Args[0])
}

// The receiver must be non-nil on every reaching path. Failure to establish
// this sufficient condition is not itself a counterexample.
func (v *engine) readDependency(x *ast.AssignStmt, s *state) bool {
	if v.pure || x.Tok != token.DEFINE || len(x.Lhs) != 2 || len(x.Rhs) != 1 {
		return false
	}
	c, ok := x.Rhs[0].(*ast.CallExpr)
	if !ok || len(c.Args) != 1 {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	info := v.pkg.TypesInfo
	m := info.Selections[sel]
	if m == nil || m.Kind() != types.MethodVal || len(m.Index()) != 1 {
		return false
	}
	fn, ok := m.Obj().(*types.Func)
	if !ok {
		return false
	}
	if _, ok := fn.Signature().Recv().Type().(*types.Pointer); !ok || !types.Identical(fn.Signature().Recv().Type(), info.TypeOf(sel.X)) {
		return false
	}
	proof := readerProof{plan: v.plan}
	if !proof.check(v.plan.graph.byFunc[fn], textArg, dataBytes) {
		return false
	}
	receiver := v.expr(sel.X, *s, nil).object()
	if receiver.nilFlag == "" || receiver.boxed {
		reject("unsupported dependency receiver")
	}
	if arg, ok := c.Args[0].(*ast.CallExpr); ok {
		get, ok := arg.Fun.(*ast.SelectorExpr)
		if !ok || get.Sel.Name != "PathValue" || len(arg.Args) != 1 || v.expr(get.X, *s, nil).data != v.http.request || info.Types[arg.Args[0]].Value == nil {
			reject("unsupported path argument")
		}
	} else if !v.expr(c.Args[0], *s, nil).object().text {
		reject("expected string argument")
	}
	v.fail(s.path, receiver.nilFlag, "unproved reader receiver condition")
	v.checks[len(v.checks)-1].uncertain = true
	for _, name := range proof.calls {
		v.remember(name)
	}
	v.http.approx = true
	v.http.reader = true
	err := errorValue(v.scalar(types.Typ[types.Bool], "").term)
	err.data.readError = true
	v.writePair(x, value{data: &aggregate{readBytes: true}}, err, s)
	return true
}

func (v *engine) writeReadBytes(x *ast.AssignStmt, s *state) bool {
	if x.Tok != token.ASSIGN || len(x.Lhs) != 2 || len(x.Rhs) != 1 {
		return false
	}
	for _, lhs := range x.Lhs {
		if id, ok := lhs.(*ast.Ident); !ok || id.Name != "_" {
			return false
		}
	}
	c, ok := x.Rhs[0].(*ast.CallExpr)
	if !ok || len(c.Args) != 1 {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Write" || v.pure {
		return false
	}
	if v.expr(sel.X, *s, nil).data != v.http.writer || !v.expr(c.Args[0], *s, nil).object().readBytes {
		reject("unknown HTTP write")
	}
	s.vars[v.http.committed] = value{term: "true", boolean: true}
	return true
}

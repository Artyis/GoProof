package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

type edit struct {
	File   string `json:"file"`
	Offset int    `json:"offset"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type source struct {
	p    *packages.Package
	f    *ast.FuncDecl
	path string
	data []byte
}

func (s source) offset(pos token.Pos) int {
	return s.p.Fset.PositionFor(pos, false).Offset
}
func (s source) replace(n ast.Node, after string) edit {
	lo, hi := s.offset(n.Pos()), s.offset(n.End())
	if hi > len(s.data) || lo > hi {
		reject("source changed during analysis")
	}
	return edit{s.path, lo, string(s.data[lo:hi]), after}
}
func (s source) comments(n ast.Node, lines []string) edit {
	i := s.offset(n.Pos())
	if i > len(s.data) {
		reject("source changed during analysis")
	}
	prefix := string(s.data[bytes.LastIndexByte(s.data[:i], '\n')+1 : i])
	if strings.TrimSpace(prefix) != "" {
		reject("directive needs its own line")
	}
	nl := "\n"
	if bytes.Contains(s.data, []byte("\r\n")) {
		nl = "\r\n"
	}
	return edit{s.path, i, "", strings.Join(lines, nl+prefix) + nl + prefix}
}
func render(n ast.Node) string {
	var b bytes.Buffer
	if err := format.Node(&b, token.NewFileSet(), n); err != nil {
		reject("%v", err)
	}
	return b.String()
}

// Reparse and type-check the edited package without executing the program.
// For repair, replay the available witness values before proving all inputs.
func (o options) trial(s source, data []byte, witness map[string]string) bool {
	pkgs, err := loadOverlay([]string{s.p.PkgPath}, map[string][]byte{s.path: data})
	if err != nil || len(pkgs) != 1 {
		return false
	}
	p := pkgs[0]
	if o.trusted != nil {
		// Reattach signed clauses for the edited package and its imports.
		local := policy{}
		for _, dep := range localPackages(pkgs) {
			for name, spec := range o.trusted {
				if strings.HasPrefix(name, dep.PkgPath+".") {
					local[name] = spec
				}
			}
		}
		if _, err := bind(pkgs, local); err != nil {
			return false
		}
	}
	if p.IllTyped || len(p.Errors) > 0 {
		return false
	}
	for _, file := range p.Syntax {
		for _, d := range file.Decls {
			f, ok := d.(*ast.FuncDecl)
			if !ok || f.Recv != nil || f.Name.Name != s.f.Name.Name {
				continue
			}
			cs, err := contracts(f.Doc)
			if err != nil || len(cs) == 0 {
				return false
			}
			if o.mode == "fix" {
				replay := append([]clause{}, cs...)
				for _, key := range slices.Sorted(maps.Keys(witness)) {
					lhs := key
					if strings.HasPrefix(key, "nil(") {
						lhs = "(" + key[4:len(key)-1] + " == nil)"
					}
					if strings.HasPrefix(key, "*") {
						name := strings.Split(key[1:], ".")[0]
						if witness["nil("+name+")"] == "true" {
							continue
						}
						if strings.Contains(key, ".") {
							lhs = key[1:]
						}
					}
					if off := strings.IndexByte(key, '['); off > 0 {
						if size, ok := witness["len("+key[:off]+")"]; ok {
							n, err := strconv.Atoi(size)
							if err != nil {
								return false
							}
							i, err := strconv.Atoi(key[off+1 : len(key)-1])
							if err != nil || i < 0 || i >= n {
								continue
							}
						}
					}
					eq, err := parser.ParseExpr(lhs + " == " + witness[key])
					if err != nil {
						return false
					}
					replay = append(replay, clause{eq, "witness", true})
				}
				if len(replay) > len(cs) && verify(p, f, f.Name.Name, replay, o.solver, o.timeout).Status != "VERIFIED" {
					return false
				}
			}
			return verifyMode(p, f, f.Name.Name, cs, o.solver, o.timeout, nil, o.cross, false).Status == "VERIFIED"
		}
	}
	return false
}

func (o options) propose(p *packages.Package, f *ast.FuncDecl, cs []clause, name string) (r result) {
	r.Function = name
	defer recoverUnsupported(&r)
	if f.Body == nil || f.Recv != nil || f.Type.TypeParams != nil || f.Name.Name == "_" {
		if o.filter == "" {
			return result{}
		}
		reject("unsupported function")
	}
	path := p.Fset.PositionFor(f.Pos(), false).Filename
	b, err := os.ReadFile(path)
	if err != nil {
		reject("%v", err)
	}
	s := source{p, f, path, b}
	var candidates []edit
	switch o.mode {
	case "suggest":
		candidates = s.suggestions()
	case "infer":
		candidates = s.invariants()
	case "fix":
		r = verify(p, f, name, cs, o.solver, o.timeout)
		if r.Status != "FAILED" {
			return r
		}
		candidates = s.repairs(r)
	}
	if len(candidates) == 0 {
		if o.mode == "fix" {
			return r
		}
		if o.filter == "" {
			return result{}
		}
		reject("no applicable templates")
	}
	candidates = slices.Compact(candidates)
	for i, e := range candidates {
		if i >= 24 {
			break
		}
		if e.Offset < 0 || e.Offset > len(b) || !bytes.HasPrefix(b[e.Offset:], []byte(e.Before)) {
			reject("source does not match edit")
		}
		data := append([]byte{}, b[:e.Offset]...)
		data = append(data, e.After...)
		data = append(data, b[e.Offset+len(e.Before):]...)
		if !o.trial(s, data, r.Inputs) {
			continue
		}
		r.Edit = &e
		r.Status = "PROPOSED"
		if r.Reason == "" {
			r.Reason = "verified on source overlay"
		}
		if o.write {
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				reject("expected a regular source file")
			}
			now, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(now, b) {
				reject("source changed before write")
			}
			if err = writeAtomic(path, data, info.Mode().Perm()); err != nil {
				reject("%v", err)
			}
			r.Status = "APPLIED"
		}
		return r
	}
	if o.mode == "fix" {
		return r
	}
	reject("no candidate proved")
	return r
}

// Suggestions describe the implementation. They are never used as assumptions
// in the normal verification command without an explicit source edit.
func (s source) suggestions() []edit {
	sig := s.p.TypesInfo.Defs[s.f.Name].Type().(*types.Signature)
	if sig.Results().Len() != 1 || !scalarType(sig.Results().At(0).Type()) {
		return nil
	}
	result := sig.Results().At(0).Name()
	if result == "" {
		result = "result"
	}
	list := s.f.Body.List
	if len(list) == 2 {
		// Infer both the selection property and ordering for min/max.
		cond, ok := list[0].(*ast.IfStmt)
		tail, ret := list[1].(*ast.ReturnStmt)
		if !ok || !ret || len(tail.Results) != 1 || cond.Init != nil || cond.Else != nil || len(cond.Body.List) != 1 {
			return nil
		}
		first, ok := cond.Body.List[0].(*ast.ReturnStmt)
		cmp, pair := cond.Cond.(*ast.BinaryExpr)
		if !ok || !pair || len(first.Results) != 1 {
			return nil
		}
		a, b := render(cmp.X), render(cmp.Y)
		if render(first.Results[0]) != a || render(tail.Results[0]) != b {
			return nil
		}
		op := ">="
		switch cmp.Op {
		case token.LSS, token.LEQ:
			op = "<="
		case token.GTR, token.GEQ:
		default:
			return nil
		}
		return []edit{s.comments(s.f, []string{
			fmt.Sprintf("// proof:ensures %s %s %s && %s %s %s", result, op, a, result, op, b),
			fmt.Sprintf("// proof:ensures %s == %s || %s == %s", result, a, result, b),
		})}
	}
	if len(list) != 1 {
		return nil
	}
	ret, ok := list[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil
	}
	x := ret.Results[0]
	var guards []string
	ast.Inspect(x, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.IndexExpr:
			i := render(n.Index)
			guards = append(guards, fmt.Sprintf("// proof:requires 0 <= (%s) && (%s) < len(%s)", i, i, render(n.X)))
		case *ast.BinaryExpr, *ast.UnaryExpr:
			e := node.(ast.Expr)
			tv := s.p.TypesInfo.Types[e]
			if tv.Value == nil && scalarType(tv.Type) && !isBool(tv.Type) {
				lo, hi := integerBounds(s.p, tv.Type)
				text := render(e)
				guards = append(guards, fmt.Sprintf("// proof:requires %s <= (%s) && (%s) <= %s", lo, text, text, hi))
			}
		}
		return true
	})
	post := "// proof:ensures " + result + " == (" + render(x) + ")"
	out := []edit{s.comments(s.f, []string{post})}
	if len(guards) > 0 {
		out = append(out, s.comments(s.f, append(guards, post)))
	}
	return out
}

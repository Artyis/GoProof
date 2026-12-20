package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"
)

func (s source) invariants() []edit {
	var out []edit
	v := engine{pkg: s.p}
	for _, stmt := range s.f.Body.List {
		var index, limit string
		var body *ast.BlockStmt
		switch n := stmt.(type) {
		case *ast.ForStmt:
			cond, ok := n.Cond.(*ast.BinaryExpr)
			if !ok || cond.Op != token.LSS {
				continue
			}
			id, ok := cond.X.(*ast.Ident)
			if !ok {
				continue
			}
			index, limit, body = id.Name, render(cond.Y), n.Body
		case *ast.RangeStmt:
			id, ok := n.Key.(*ast.Ident)
			if !ok || id.Name == "_" {
				continue
			}
			index, limit, body = id.Name, "len("+render(n.X)+")", n.Body
		default:
			continue
		}
		var relations []string
		for _, item := range body.List {
			switch n := item.(type) {
			case *ast.IncDecStmt:
				if id, ok := n.X.(*ast.Ident); ok && id.Name != index && n.Tok == token.INC {
					relations = append(relations, id.Name+" == "+index)
				}
			case *ast.AssignStmt:
				if n.Tok == token.ADD_ASSIGN && len(n.Lhs) == 1 && len(n.Rhs) == 1 {
					relations = append(relations, fmt.Sprintf("%s == %s * (%s)", render(n.Lhs[0]), index, render(n.Rhs[0])))
				}
			}
		}
		bounds := fmt.Sprintf("0 <= %s && %s <= (%s)", index, index, limit)
		variants := []string{bounds, fmt.Sprintf("0 <= %s && (%s == 0 || %s <= (%s))", index, index, index, limit)}
		existing := v.invariants(stmt)
		for _, base := range variants {
			candidates := []string{base}
			if len(relations) > 0 {
				candidates = append([]string{base + " && " + strings.Join(relations, " && ")}, candidates...)
				for _, rel := range relations {
					candidates = append(candidates, base+" && "+rel)
				}
			}
			for _, expr := range candidates {
				line := "// proof:invariant " + expr
				duplicate := false
				for _, c := range existing {
					if "// "+c.text == line {
						duplicate = true
					}
				}
				if !duplicate {
					out = append(out, s.comments(stmt, []string{line}))
				}
			}
		}
	}
	return out
}

func (s source) repairs(r result) []edit {
	var out []edit
	ast.Inspect(s.f.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.IndexExpr:
			if strings.Contains(r.Reason, "bounds") {
				if call, ok := n.Index.(*ast.CallExpr); ok && render(call.Fun) == "len" {
					out = append(out, s.replace(n.Index, render(n.Index)+" - 1"))
				}
			}
		case *ast.BinaryExpr:
			alternatives := map[token.Token][]string{
				token.ADD: {"-"}, token.SUB: {"+"}, token.LSS: {"<=", ">"}, token.LEQ: {"<", ">="},
				token.GTR: {">=", "<"}, token.GEQ: {">", "<="}, token.EQL: {"!="}, token.NEQ: {"=="},
				token.LAND: {"||"}, token.LOR: {"&&"},
			}
			for _, op := range alternatives[n.Op] {
				out = append(out, edit{s.path, s.offset(n.OpPos), n.Op.String(), op})
			}
		case *ast.BasicLit:
			if n.Kind == token.INT && (n.Value == "0" || n.Value == "1") {
				alt := "0"
				if n.Value == "0" {
					alt = "1"
				}
				out = append(out, s.replace(n, alt))
			}
		}
		return true
	})
	return out
}

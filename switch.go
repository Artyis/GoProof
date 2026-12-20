package main

import (
	"go/ast"
	"go/token"
)

// Evaluate the tag once. Each successive case sees only paths on which
// every earlier expression failed, including expressions in the same list.
func (v *engine) runSwitch(n *ast.SwitchStmt, s state, tail []ast.Stmt, done func(state)) {
	if n.Init != nil {
		v.update(n.Init, &s)
	}
	tag := value{term: "true", boolean: true}
	if n.Tag != nil {
		tag = v.expr(n.Tag, s, nil)
		if tag.data != nil && !tag.data.text {
			reject("expected integer or boolean switch tag")
		}
	}
	cases := n.Body.List
	branch := func(i int, st state) {
		var body []ast.Stmt
		for ; i < len(cases); i++ {
			seq := cases[i].(*ast.CaseClause).Body
			fall := false
			if len(seq) > 0 {
				if b, ok := seq[len(seq)-1].(*ast.BranchStmt); ok && b.Label == nil && (b.Tok == token.BREAK || b.Tok == token.FALLTHROUGH) {
					fall = b.Tok == token.FALLTHROUGH
					seq = seq[:len(seq)-1]
				}
			}
			body = append(body, seq...)
			if !fall {
				break
			}
		}
		v.run(append(body, tail...), st, done)
	}
	fallback := len(cases)
	for i, c := range cases {
		list := c.(*ast.CaseClause).List
		if list == nil {
			fallback = i
			continue
		}
		start := s.clone()
		for _, e := range list {
			x := v.expr(e, s, nil)
			if tag.data != nil && tag.data.text {
				pred := v.textOp(tag, x, token.EQL, s, true)
				s.path = v.guard(s.path, "(not "+pred.term+")")
				continue
			}
			if x.data != nil || x.boolean != tag.boolean {
				reject("unsupported switch comparison")
			}
			s.path = v.guard(s.path, "(not (= "+tag.term+" "+x.term+"))")
		}
		start.path = v.guard(start.path, "(not "+s.path+")")
		branch(i, start)
	}
	branch(fallback, s)
}

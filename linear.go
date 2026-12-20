package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math/big"
	"strings"

	"golang.org/x/tools/go/packages"
	"goproof/internal/proof"
)

type linear struct {
	proof.Problem
	pkg  *packages.Package
	vars map[string]proof.Row
	args map[string]proof.Row
}

func (l *linear) constant(n *big.Int) proof.Row {
	r := make(proof.Row, l.Variables+1)
	for i := range r {
		r[i] = new(big.Int)
	}
	r[l.Variables].Set(n)
	return r
}
func combine(a, b proof.Row, subtract bool) proof.Row {
	r := make(proof.Row, len(a))
	for i, x := range a {
		if subtract {
			r[i] = new(big.Int).Sub(x, b[i])
		} else {
			r[i] = new(big.Int).Add(x, b[i])
		}
	}
	return r
}
func (l *linear) limits(t types.Type, x proof.Row) []proof.Row {
	lo, hi := integerBounds(l.pkg, t)
	return []proof.Row{combine(l.constant(lo), x, true), combine(x, l.constant(hi), true)}
}
func (l *linear) term(e ast.Expr, code bool) proof.Row {
	var r proof.Row
	switch n := ast.Unparen(e).(type) {
	case *ast.Ident:
		r = l.vars[n.Name]
		if code {
			r = l.args[n.Name]
		}
	case *ast.BasicLit:
		if n.Kind == token.INT {
			x, ok := new(big.Int).SetString(constant.MakeFromLiteral(n.Value, n.Kind, 0).ExactString(), 10)
			if ok {
				r = l.constant(x)
			}
		}
	case *ast.CallExpr:
		if id, ok := n.Fun.(*ast.Ident); ok && !code && id.Name == "old" && len(n.Args) == 1 && !n.Ellipsis.IsValid() {
			if arg, ok := n.Args[0].(*ast.Ident); ok {
				r = l.args[arg.Name]
			}
		}
	case *ast.UnaryExpr:
		if n.Op == token.ADD || n.Op == token.SUB {
			r = combine(l.constant(big.NewInt(0)), l.term(n.X, code), n.Op == token.SUB)
		}
	case *ast.BinaryExpr:
		if n.Op == token.MUL {
			a, b := l.term(n.X, code), l.term(n.Y, code)
			fixed := func(row proof.Row) bool {
				for _, c := range row[:l.Variables] {
					if c.Sign() != 0 {
						return false
					}
				}
				return true
			}
			if !fixed(a) {
				a, b = b, a
			}
			if !fixed(a) {
				reject("certificate: nonlinear product")
			}
			r = make(proof.Row, len(b))
			for i, x := range b {
				r[i] = new(big.Int).Mul(a[l.Variables], x)
			}
		}
		if n.Op == token.ADD || n.Op == token.SUB {
			r = combine(l.term(n.X, code), l.term(n.Y, code), n.Op == token.SUB)
		}
	}
	if r == nil {
		reject("certificate: expected linear integer expression")
	}
	if code {
		tv := l.pkg.TypesInfo.Types[ast.Unparen(e)]
		if tv.Value == nil {
			l.Goals = append(l.Goals, l.limits(tv.Type, r)...)
		}
	}
	return r
}
func (l *linear) predicate(e ast.Expr) []proof.Row {
	n, ok := ast.Unparen(e).(*ast.BinaryExpr)
	if !ok {
		reject("certificate: expected comparison")
	}
	if n.Op == token.LAND {
		return append(l.predicate(n.X), l.predicate(n.Y)...)
	}
	a, b := l.term(n.X, false), l.term(n.Y, false)
	switch n.Op {
	case token.GTR, token.GEQ:
		a, b = b, a
	case token.LSS, token.LEQ:
	case token.EQL:
		return []proof.Row{combine(a, b, true), combine(b, a, true)}
	default:
		reject("certificate: unsupported comparison")
	}
	r := combine(a, b, true)
	if n.Op == token.LSS || n.Op == token.GTR {
		r[l.Variables].Add(r[l.Variables], big.NewInt(1))
	}
	return []proof.Row{r}
}
func obligations(p *packages.Package, f *ast.FuncDecl, cs []clause) proof.Problem {
	if f.Recv != nil || f.Type.TypeParams != nil || f.Body == nil || len(f.Body.List) != 1 || f.Name.Name == "_" {
		reject("certificate: expected a single return")
	}
	sig := p.TypesInfo.Defs[f.Name].Type().(*types.Signature)
	ret, ok := f.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) == 0 || len(ret.Results) != sig.Results().Len() {
		reject("certificate: explicit return required")
	}
	l := linear{pkg: p, vars: map[string]proof.Row{}, args: map[string]proof.Row{}}
	l.Variables = sig.Params().Len()
	for i := 0; i < l.Variables; i++ {
		x := sig.Params().At(i)
		if x.Name() == "" || x.Name() == "_" {
			reject("certificate: named parameters required")
		}
		r := l.constant(big.NewInt(0))
		r[i].SetInt64(1)
		l.Assumptions = append(l.Assumptions, l.limits(x.Type(), r)...)
		l.vars[x.Name()] = r
		l.args[x.Name()] = r
	}
	for _, c := range cs {
		if !strings.HasPrefix(c.text, "proof:requires") && !strings.HasPrefix(c.text, "proof:ensures") {
			reject("certificate: only requires and ensures supported")
		}
		if c.requires {
			l.Assumptions = append(l.Assumptions, l.predicate(c.expr)...)
		}
	}
	for i, e := range ret.Results {
		out := sig.Results().At(i)
		name := out.Name()
		if name == "" && len(ret.Results) == 1 {
			name = "result"
		}
		if name == "" || name == "_" || l.vars[name] != nil {
			reject("certificate: ambiguous output")
		}
		r := l.term(e, true)
		l.Goals = append(l.Goals, l.limits(out.Type(), r)...)
		l.vars[name] = r
	}
	for _, c := range cs {
		if !c.requires {
			l.Goals = append(l.Goals, l.predicate(c.expr)...)
		}
	}
	if len(l.Goals)*(len(l.Assumptions)+1) > 8192 {
		reject("certificate too large")
	}
	return l.Problem
}

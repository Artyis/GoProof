package main

import (
	"slices"
	"testing"
)

func TestAuditOrigins(t *testing.T) {
	sampleModule(t, `package sample
 import ("fmt"; "go/ast"; "go/types")
 type Data struct{ S string; N int }
 type Callback int
 func(c Callback)String()string{panic("called")}
 func Plain(d Data) string{return fmt.Sprintf("%s %d %%",d.S,d.N)}
 func SimpleError(d Data)error{return fmt.Errorf("constant")}
 func Custom(d Callback, x Data)string{return fmt.Sprintf("%v",d)}
 func Dynamic(d Data)string{return fmt.Sprintf(d.S,d.N)}
 func Open(x []any)string{return fmt.Sprintf("%v",x...)}
 func Alter(d Data,c Callback)string{a:=[]any{d.N};a[0]=c;return fmt.Sprintf("%v",a...)}
 func Nested(d Data)ast.Expr{return ast.Unparen(&ast.ParenExpr{X:&ast.ParenExpr{X:ast.NewIdent(d.S)}})}
 func Unwrap(x *ast.Ident)ast.Expr{return ast.Unparen(x)}
 func Mixed(x *ast.ParenExpr, b bool)ast.Expr{var e ast.Expr=ast.NewIdent("x");if b{e=x};return ast.Unparen(e)}
 func Bad(d Data)ast.Expr{return ast.Unparen(&ast.ParenExpr{X:(*ast.ParenExpr)(nil)})}
 func Alias(x ast.Expr)ast.Expr{p:=&ast.ParenExpr{};q:=p;q.X=x;return ast.Unparen(p)}
 func GoodTypes(p *types.Pointer)bool{return types.IsInterface(p)}
 func UnsafeType(t types.Type)bool{return types.IsInterface(t)}
 func NonAlias(p *types.Basic)types.Type{return types.Unalias(p)}
 func UnknownAlias(p *types.Alias)types.Type{return types.Unalias(p)}
 func New(d Data)string{return ast.NewIdent(d.S).String()}
 func FromVar(d Data)bool{return types.NewVar(0,nil,d.S,nil).Embedded()}
 func At(t *types.Tuple,i int)*types.Var{if i<0||i>=t.Len(){return nil};return t.At(i)}
 func Other(t,u *types.Tuple,i int)*types.Var{if i<0||i>=t.Len(){return nil};return u.At(i)}
 func Changed(t *types.Tuple)*types.Var{if t.Len()>0{*t=types.Tuple{};return t.At(0)};return nil}
 func Negative(t *types.Tuple,i int)*types.Var{if i<t.Len(){return t.At(i)};return nil}
 `)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyze(pkgs, agentOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Plain", "SimpleError", "Nested", "Unwrap", "GoodTypes", "NonAlias", "New", "FromVar", "At"} {
		if !slices.Contains(r.Structural, "sample."+name) {
			t.Errorf("missing proof for %s: %v", name, r.Unresolved)
		}
	}
	for _, name := range []string{"Custom", "Dynamic", "Open", "Alter", "Mixed", "Bad", "Alias", "UnsafeType", "UnknownAlias", "Other", "Changed", "Negative"} {
		if slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("unsafe proof of %s", name)
		}
	}
}

func TestOriginContexts(t *testing.T) {
	c := contextSample(t, `package sample
 import ("go/ast";"go/types";"fmt")
 func show(e ast.Expr,v any,t types.Type){ast.Unparen(e);fmt.Sprintf("%v",v);types.IsInterface(t)}
 func Start(){show(ast.NewIdent("x"),1,types.NewPointer(nil))}`, "sample.Start")
	for _, name := range []string{"go/ast.Unparen", "fmt.Sprintf", "go/types.IsInterface"} {
		if c.Modeled[name] != 1 {
			t.Errorf("%s: %v", name, c)
		}
	}
}

func TestOriginDischarge(t *testing.T) {
	for _, tc := range []struct {
		name, calls string
		safe        bool
	}{
		{"only known", "use(ast.NewIdent(\"x\"))", true},
		{"mixed", "use(ast.NewIdent(\"x\"));use(p)", false},
		{"typed nil", "use((*ast.ParenExpr)(nil))", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := contextSample(t, `package sample
 import "go/ast"
 func use(x ast.Expr)ast.Expr{return ast.Unparen(x)}
 func Start(p ast.Expr){`+tc.calls+`}`, "sample.Start")
			if slices.Contains(c.Discharged, "sample.use") != tc.safe {
				t.Fatal(c)
			}
		})
	}
}

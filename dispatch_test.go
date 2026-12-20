package main

import (
	"slices"
	"testing"
)

func TestAuditModelsAndDispatch(t *testing.T) {
	sampleModule(t, `package sample
import ("go/types"; "go/ast"; "go/token"; "slices"; "strings"; "fmt")
type S struct{ N int }
type I interface{ Read() int }
func (s *S) Read() int{return s.N}
func A(s S)int{return s.N}
func B(s S)int{return 1}
func Both(s S,b bool)int{f:=A;if b{f=B};return f(s)}
func Open(s S,f func(S)int,b bool)int{if b{f=A};return f(s)}
func Via(s S)int{var i I=&s;return i.Read()}
func Nil(s S)int{var i I=(*S)(nil);return i.Read()}
func Unknown(i I)int{return i.Read()}
func Clip(x []S)[]S{return slices.Clip(x)}
func Trim(s S,x string)string{return strings.TrimSpace(x)}
func Tuple(t *types.Tuple)int{return t.Len()}
func Signature(s *types.Signature)*types.Var{return s.Recv()}
func Guard(s *types.Signature)*types.Var{if s==nil{return nil};return s.Recv()}
func Allocate(s S)*token.FileSet{return token.NewFileSet()}
func Expr(x ast.Expr)ast.Expr{return ast.Unparen(x)}
func Format(x any)string{return fmt.Sprintf("%v",x)}
type T struct{}
func (t T) TrimSpace(x string)string{panic("custom")}
func Fake(t T,x string)string{return t.TrimSpace(x)}
`)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyze(pkgs, agentOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Both", "Via", "Clip", "Trim", "Tuple", "Guard", "Allocate"} {
		if !slices.Contains(r.Structural, "sample."+name) {
			t.Errorf("missing proof for %s: %v", name, r.Unresolved)
		}
	}
	for _, name := range []string{"Unknown", "Open", "Nil", "Signature", "Expr", "Format", "Fake"} {
		if slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("unsafe proof of %s", name)
		}
	}
}

func TestInvokeTypedNil(t *testing.T) {
	c := contextSample(t, `package main
 type I interface{Read() int}
 type S struct{N int}
 func(s *S)Read()int{return s.N}
 func pass(x I){x.Read()}
 func main(){pass((*S)(nil))}`, "")
	if c.Resolved != 1 || c.Counts["REACHABLE"] != 1 || !slices.Equal(c.Sites[0].Path, []string{"sample.main", "sample.pass", "(*sample.S).Read"}) {
		t.Fatal(c)
	}
}

func TestMixedInvokeContexts(t *testing.T) {
	c := contextSample(t, `package sample
 type I interface{Read() int}
 type S struct{N int}
 type T struct{N int}
 func(s *S)Read()int{return s.N}
 func(t *T)Read()int{return t.N}
 func pass(x I){x.Read()}
 func Start(unknown I){pass(new(S));pass((*T)(nil));pass(unknown)}`, "sample.Start")
	if c.Resolved != 0 || c.Opaque != 1 || len(c.Sites) != 3 || c.Sites[0].Status != "GUARDED" || c.Sites[1].Status != "UNKNOWN" || c.Sites[2].Function != "sample.pass" || c.Sites[2].Status != "UNKNOWN" {
		t.Fatal(c)
	}
}
func TestCallbackResolution(t *testing.T) {
	c := contextSample(t, `package sample
 type S struct{N int}
 func call(f func(*S),x *S){f(x)}
 func Start(){call(func(p *S){p.N=1},new(S))}`, "sample.Start")
	if c.Resolved != 1 || c.Opaque != 0 {
		t.Fatal(c)
	}
}

func TestCallbackWitness(t *testing.T) {
	c := contextSample(t, `package main
 type S struct{ N int }
 func bad(p *S){p.N=1}
 func pass(f func(*S)){ f(nil) }
 func main(){pass(bad)}`, "")
	if c.Resolved != 1 || c.Counts["REACHABLE"] != 1 || !slices.Equal(c.Sites[0].Path, []string{"sample.main", "sample.pass", "sample.bad"}) {
		t.Fatal(c)
	}
}

func TestExternalSiteAccounting(t *testing.T) {
	c := contextSample(t, `package sample
 import ("go/types"; "strings"; "go/ast")
 func Start(p *types.Signature, x ast.Expr){
 if p!=nil{p.Params()}
 p.Results()
 strings.TrimSpace("x")
 ast.Unparen(x)
 }`, "sample.Start")
	if c.Opaque != 2 || c.Modeled["(*go/types.Signature).Params"] != 1 || c.Modeled["strings.TrimSpace"] != 1 || c.Unmodeled["go/ast.Unparen"] != 1 {
		t.Fatal(c)
	}
}

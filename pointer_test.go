package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"goproof/internal/audit"
)

func TestHeapSnapshots(t *testing.T) {
	for _, tc := range []struct{ name, want, src string }{
		{"three aliases", "VERIFIED", `// proof:requires a!=nil && a==b && b==c
// proof:ensures *c==7 && a==c
func F(a,b,c *int){*a=7}`},
		{"three distinct", "VERIFIED", `// proof:requires a!=nil && c!=nil && a!=c
// proof:ensures *c==old(*c)
func F(a,b,c *int){*a=7}`},
		{"third alias counterexample", "FAILED", `// proof:requires a!=nil && c!=nil
// proof:ensures *c==old(*c)
func F(a,b,c *int){*a=7}`},
		{"record update", "VERIFIED", `// proof:requires a!=nil && a==b
// proof:ensures b.X==7 && b.OK==old(b.OK)
func F(a,b *S){x:=&a.X; *x=7}
type S struct{X int;OK bool}`},
		{"conditional alias", "FAILED", `// proof:requires a!=nil && b!=nil
// proof:ensures b.X==old(b.X)
func F(a,b *S){a.X=0}
type S struct{X int}`},
		{"embedded pointers", "VERIFIED", `// proof:requires s.P!=nil && s.P==s.Q
// proof:ensures *s.Q==4
func F(s S){*s.P=4}
type S struct{P,Q *int}`},
		{"nested", "VERIFIED", `// proof:requires p!=nil && *p!=nil
// proof:ensures result==**p
func F(p **int)int{return **p}`},
		{"nested nil", "FAILED", `// proof:requires p!=nil
// proof:ensures true
func F(p *S)int{return *p.Q}
type S struct{Q *int}`},
		{"fresh field", "VERIFIED", `// proof:ensures result==x
func F(x int)int{p:=new(S);a:=&p.Inner.X;*a=x;return p.Inner.X}
type S struct{Inner struct{X int}}`},
		{"address of nil", "FAILED", `// proof:ensures true
func F(p *int){_ = &*p}`},
		{"nil field address", "FAILED", `// proof:ensures true
func F(p *S){_ = &p.X}
type S struct{X int}`},
		{"recursive shape", "UNKNOWN", `// proof:ensures true
func F(p *List){}
type List struct{Next *List}`},
		{"possible overlap", "UNKNOWN", `// proof:requires p!=nil && q!=nil
// proof:ensures p.X==old(p.X)
func F(p *S,q *int){*q=1}
type S struct{X int}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, tc.src, testSolver(t), time.Second*5)
			if r.Status != tc.want {
				t.Fatal(r)
			}
			if tc.name == "third alias counterexample" && r.Inputs["alias(a,c)"] != "true" {
				t.Fatal(r)
			}
		})
	}
}

func TestPointerDataflow(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
type S struct{P *int; Child *S}
func read(s *S)*int{return s.P}
func require(s *S)int{if s.P==nil{return 0};return *s.P}
func Guarded(s *S)int{if s==nil{return 0};return require(s)}
func Unguarded(s *S)int{return require(s)}
func Chain(s *S)int{if s==nil||s.Child==nil||s.Child.P==nil{return 0};return *s.Child.P}
func Phi(flag bool,s S)int{a,b:=10,20;p:=&a;if flag{p=&b};return *p}
func UnsafePhi(flag bool,s S)int{a:=10;p:=&a;if flag{p=nil};return *p}
func Create()*S{return new(S)}
func Use(s S)*int{return Create().P}
func Set(s *S){if s!=nil{s.P=new(int);*s.P=1}}
func Mutate(s,t *S)int{if s==nil||s.P==nil||t==nil{return 0};t.P=nil;return *s.P}
func Clear(s *S){s.P=nil}
func Invalidated(s *S)int{if s==nil||s.P==nil{return 0};Clear(s);return *s.P}
func Loop(s *S,flag bool)int{if s==nil||s.P==nil{return 0};for flag{s.P=nil;flag=false};return *s.P}
func Typed(x any)int{p,ok:=x.(*S);if !ok{return 0};if p.P==nil{return 0};return *p.P}
func NilReceiver(s *S)*int{return s.P}
func Protect(s *S){defer func(){recover()}();_ = s.P}
`)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyze(pkgs, o)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Guarded", "Chain", "Phi", "Use", "Set", "Create"} {
		if !slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("missing proof for %s: %+v", name, r.Unresolved)
		}
	}
	for _, name := range []string{"Mutate", "Invalidated", "Loop", "UnsafePhi", "Protect", "Unguarded"} {
		if !slices.ContainsFunc(r.Unresolved, func(u audit.Unresolved) bool { return u.Function == "sample."+name }) {
			t.Errorf("expected UNKNOWN %s: %+v", name, r)
		}
	}
	if err := r.Generate(t.TempDir(), true, time.Minute); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range r.Findings {
		if f.Status != "CONFIRMED" || f.Rule != "nil-dereference" || !strings.Contains(f.Witness, "nil pointer") {
			t.Fatal(f)
		}
		if f.Function == "sample.Typed" && f.NilSource != "typed-nil" {
			t.Fatal(f)
		}
		if f.Function == "sample.NilReceiver" && f.NilSource != "argument" {
			t.Fatal(f)
		}
		names = append(names, f.Function)
	}
	for _, name := range []string{"read", "require", "Clear", "Typed", "NilReceiver"} {
		if !slices.Contains(names, "sample."+name) {
			t.Error(names)
		}
	}
}

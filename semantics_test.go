package main

import (
	"strings"
	"testing"
	"time"

	"goproof/internal/audit"
)

func TestSemantics(t *testing.T) {
	for _, tc := range []struct{ name, want, reason, src string }{
		{"map alias", "VERIFIED", "", `// proof:requires m != nil
// proof:ensures m[k]==x && result==x
func F(m map[int]int,k,x int)int{a:=m;a[k]=x;return m[k]}`},
		{"nil map", "FAILED", "nil map", `// proof:ensures true
func F(m map[int]int){m[1]=0}`},
		{"membership", "VERIFIED", "", `// proof:ensures result
func F(k int)bool{m:=make(map[int]bool);m[k]=false;_,ok:=m[k];delete(m,k);_,after:=m[k];return ok&&!after}`},
		{"zero map", "VERIFIED", "", `// proof:ensures result==0
func F(k int)int{var m map[int]int;delete(m,k);return m[k]}`},
		{"map literal", "VERIFIED", "", `// proof:ensures result==5
func F()int{m:=map[int]int{2:5};return m[2]}`},
		{"typed nil", "VERIFIED", "", `// proof:ensures result
func F()bool{var p *int;var x any=p;return x!=nil}`},
		{"assert", "FAILED", "type assertion", `// proof:ensures true
func F()bool{var x any=1;return x.(bool)}`},
		{"comma ok", "VERIFIED", "", `// proof:ensures result==x
func F(x int)int{var a any=x;y,ok:=a.(int);if ok{return y};return 0}`},
		{"dispatch", "VERIFIED", "", `// proof:ensures result==x
func F(x int)int{var i I=S{x};return i.Get()}
type I interface{Get()int}
type S struct{X int}
func(s S)Get()int{return s.X}`},
		{"open interface", "UNKNOWN", "interface", `// proof:ensures true
func F(x any)bool{return x==nil}`},
		{"generic", "VERIFIED", "", `// proof:ensures result==x
func F(x int)int{return id[int](x)}
func id[T any](a T)T{return a}`},
		{"inferred generic", "FAILED", "overflow", `// proof:ensures true
func F(x int8)int8{return twice(x)}
func twice[T ~int8](a T)T{return a+a}`},
		{"LIFO", "VERIFIED", "", `// proof:ensures r==6
func F()(r int){defer func(){r*=2}(); defer func(){r++}();return 2}`},
		{"panic", "FAILED", "panic", `// proof:ensures true
func F(x int){if x<0 {panic("negative")}}`},
		{"implicit recovery", "UNKNOWN", "implicit panic", `// proof:ensures true
func F(x int)(r int){defer func(){if recover()!=nil{r=1}}();return 5/x}`},
		{"recover", "VERIFIED", "", `// proof:ensures (x>=0 && r==x) || (x<0 && r==0)
func F(x int)(r int){defer func(){if recover()!=nil {r=0}}();if x<0{panic("negative")};return x}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, tc.src, testSolver(t), time.Second*5)
			if r.Status != tc.want || !strings.Contains(r.Reason, tc.reason) {
				t.Fatal(r)
			}
		})
	}
}

func TestSelectAndContext(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	sampleModule(t, `package sample
import "context"
// proof:ensures result==3
func Buffer()int{ch:=make(chan int,1);select{case ch<-3:default:};x:=0;select{case y:=<-ch:x=y;default:x=-1};return x}
// proof:ensures result==1
func Choice()int{a:=make(chan int,1);b:=make(chan int,1);a<-1;b<-2;x:=0;select{case x=<-a:case x=<-b:};return x}
// proof:ensures result==2
func Cancel()int{ctx,cancel:=context.WithCancel(context.Background());defer cancel();x:=0;select{case <-ctx.Done():x=5;default:x=1};cancel();select{case <-ctx.Done():x++;default:x=0};return x}
// proof:concurrent
func Blocked(){ctx,cancel:=context.WithCancel(context.Background());defer cancel();<-ctx.Done()}
// proof:concurrent
func Closed(){ch:=make(chan int,1);close(ch);select{case ch<-1:default:}}
`)
	for name, want := range map[string]string{"Buffer": "VERIFIED", "Choice": "FAILED", "Cancel": "VERIFIED", "Blocked": "FAILED", "Closed": "FAILED"} {
		o.filter = name
		single(t, o, want)
	}
}

func TestFloatAndPointers(t *testing.T) {
	for _, tc := range []struct{ want, src string }{
		{"FAILED", `// proof:ensures result
func F(x float64)bool{return x==x}`},
		{"VERIFIED", `// proof:requires x==x
// proof:ensures result
func F(x float32)bool{return x==x}`},
		{"FAILED", `// proof:requires x==16777216
// proof:ensures result>x
func F(x float32)float32{return x+1}`},
		{"VERIFIED", `// proof:requires x==2.0
// proof:ensures result==1.0
func F(x float64)float64{return x/2.0}`},
		{"VERIFIED", `// proof:requires p!=nil && q!=nil && p!=q
// proof:ensures *q==old(*q)
func F(p,q *int){*p=10}`},
		{"VERIFIED", `// proof:requires p!=nil && p==q
// proof:ensures *q==10
func F(p,q *int){*p=10}`},
	} {
		r := checkSource(t, tc.src, testSolver(t), time.Second*5)
		if r.Status != tc.want {
			t.Errorf("%s %+v", tc.src, r)
		}
	}
}

func TestAuditExtensions(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
func Amount(cents int64)float64{return float64(cents/100)}
func Fixed(cents int64)float64{return float64(cents)/100}
func Set(m map[int]int){m[1]=0}
func Assert()bool{var x any=1;return x.(bool)}
func Panic(x int){if x<0{panic("negative")}}
`)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := audit.Analyze(pkgs, safetyCheck(o.solver, "", o.timeout))
	if err != nil {
		t.Fatal(err)
	}
	if err = report.Generate(t.TempDir(), true, time.Minute); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"sample.Amount": "division-before-float", "sample.Set": "go-safety", "sample.Assert": "go-safety", "sample.Panic": "go-safety"}
	for _, f := range report.Findings {
		if f.Status != "CONFIRMED" || want[f.Function] != f.Rule {
			t.Errorf("%+v", f)
		}
		delete(want, f.Function)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

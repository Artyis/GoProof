package main

import (
	"strings"
	"testing"
	"time"
)

func TestAdvanced(t *testing.T) {
	solver := testSolver(t)
	for _, tc := range []struct{ name, want, reason, src string }{
		{"induction", "VERIFIED", "", `// proof:requires n >= 0
// proof:ensures result == n
func F(n int) int {
 x:=0
 // proof:invariant x == i && i >= 0 && i <= n
 for i:=0;i<n;i++{x++}
 return x
}`},
		{"entry", "FAILED", "entry", `// proof:ensures true
func F() int {
 i:=0
 // proof:invariant i > 0
 for i<5{i++}
 return i
}`},
		{"preservation", "FAILED", "first step", `// proof:ensures true
func F() int {
 i:=0
 // proof:invariant i == 0
 for i<5{i++}
 return i
}`},
		{"weak invariant", "UNKNOWN", "", `// proof:ensures result == 5
func F() int {
 i:=0
 // proof:invariant i >= 0
 for i<5{i++}
 return i
}`},
		{"unroll", "VERIFIED", "", `// proof:ensures result == 6
func F() int { a:=[3]int{1,2,3}; x:=0;for i:=0;i<len(a);i++{x+=a[i]};return x }`},
		{"range", "VERIFIED", "", `// proof:ensures result == len(a)
func F(a []int)int{
 count:=0
 // proof:invariant i <= len(a) && count == i
 for i,v:=range a { _=a[i];_=v;count++ }
 return count
}`},
		{"copy array", "VERIFIED", "", `// proof:ensures result == a[0]
func F(a [2]int) int {b:=a;b[0]=1;return a[0]}`},
		{"write array", "VERIFIED", "", `// proof:ensures result[1] == x && result[0] == a[0]
func F(a [2]int,x int)[2]int{a[1]=x;return a}`},
		{"bounds", "FAILED", "bounds", `// proof:ensures true
func F(a []int)int{return a[len(a)]}`},
		{"negative", "FAILED", "bounds", `// proof:ensures true
func F(a [2]int,i int)int{if i<2{return a[i]};return 0}`},
		{"guard", "VERIFIED", "", `// proof:ensures result == (len(a)>0 && a[0])
func F(a []bool)bool{return len(a)>0 && a[0]}`},
		{"slice alias", "VERIFIED", "", `// proof:requires len(a)>0
// proof:ensures result == 1 && a[0] == 1
func F(a []int)int{b:=a;b[0]=1;return a[0]}`},
		{"ambiguous alias", "FAILED", "proof:ensures", `// proof:requires p != nil && q != nil
// proof:ensures *q == old(*q)
func F(p,q *int){*p=0}`},
		{"struct", "VERIFIED", "", `// proof:ensures result.X == a.X && result.Y == 2
func F(a Pair)Pair{b:=a;b.Y=2;return b}
type Pair struct{X,Y int}`},
		{"pointer", "VERIFIED", "", `// proof:requires p != nil && *p < 127
// proof:ensures *p == old(*p) + 1
func F(p *int8){q:=p;(*q)++}`},
		{"nil", "FAILED", "nil", `// proof:ensures true
func F(p *int)int{return *p}`},
		{"undefined precondition", "UNKNOWN", "undefined", `// proof:requires *p > 0
// proof:ensures true
func F(p *int)int{return *p}`},
		{"local address", "VERIFIED", "", `// proof:ensures result == 10
func F()int{var x int; p:=&x;*p=10;return x}`},
		{"call", "VERIFIED", "", `// proof:ensures result >= x && result >= y
func F(x,y int)int{return identity(maximum(x,y))}
func maximum(x,y int)int{if x>y{return x};return y}
func identity(x int)int{return x}`},
		{"call requires", "FAILED", "callee", `// proof:ensures true
func F(x int)int{return positive(x)}
// proof:requires x > 0
func positive(x int)int{return x}`},
		{"call ensures", "FAILED", "ensures", `// proof:ensures true
func F(x int)int{return bad(x)}
// proof:ensures result > x
func bad(x int)int{return x}`},
		{"call overflow", "FAILED", "overflow", `// proof:ensures true
func F(x int8)int8{return inc(x)}
func inc(x int8)int8{return x+1}`},
		{"recursion", "UNKNOWN", "recursive", `// proof:ensures true
func F(x int)int{return F(x)}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, tc.src, solver, 5*time.Second)
			if r.Status != tc.want || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestSliceViews(t *testing.T) {
	solver := testSolver(t)
	for _, tc := range []struct{ want, src string }{
		{"VERIFIED", `// proof:requires len(a) >= 3
// proof:ensures a[2] == 9 && result == old(a[2])
func F(a []int)int{b:=a[1:3:3];c:=b[1:];x:=c[0];c[0]=9;return x}`},
		{"VERIFIED", `// proof:requires cap(a) >= 1
// proof:ensures result == 1
func F(a []int)int{return len(a[:1])}`},
		{"FAILED", `// proof:ensures true
func F(a []int)int{return len(a[:2])}`},
		{"VERIFIED", `// proof:ensures result == 8
func F(a [3]int)int{b:=a[1:];b[0]=8;return a[1]}`},
		{"VERIFIED", `// proof:ensures result == 3
func F()int{a:=[]int{1,2,3};return a[2]}`},
	} {
		r := checkSource(t, tc.src, solver, 5*time.Second)
		if r.Status != tc.want {
			t.Errorf("%s: %+v", tc.src, r)
		}
	}
}

func TestArrayWitness(t *testing.T) {
	r := checkSource(t, `// proof:requires len(a) == 1 && a[0] == 42
// proof:ensures result != 42
func F(a []int)int{return a[0]}`, testSolver(t), time.Second)
	if r.Status != "FAILED" || r.Inputs["a[0]"] != "42" {
		t.Fatal(r)
	}
}

func TestProcedure(t *testing.T) {
	solver := testSolver(t)
	r := checkSource(t, `// proof:requires p != nil
// proof:ensures *p >= 0
func F(p *int){ clamp(p);clamp(p) }
// proof:requires x != nil
// proof:ensures *x >= 0
func clamp(x *int){ if *x >= 0 {return}; *x=0 }`, solver, 5*time.Second)
	if r.Status != "VERIFIED" {
		t.Fatal(r)
	}
	r = checkSource(t, `// proof:ensures result == 0
func F()int{ x:=0;set(&x);return x }
func set(p *int){*p=10}`, solver, 5*time.Second)
	if r.Status != "FAILED" {
		t.Fatal(r)
	}
}

func TestLocalNil(t *testing.T) {
	for _, src := range []string{"var p *int;return *p", "var a []int;return a[0]"} {
		r := checkSource(t, "// proof:ensures true\nfunc F()int{"+src+"}", testSolver(t), time.Second)
		if r.Status != "FAILED" {
			t.Fatalf("%s: %+v", src, r)
		}
	}
}

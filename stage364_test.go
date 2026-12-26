package main

import (
	"strings"
	"testing"
	"time"
)

func TestStage364(t *testing.T) {
	solver := testSolver(t)
	for _, tc := range []struct{ name, want, reason, src string }{
		{"make", "VERIFIED", "", `func F()bool{x:=make([]int,1,3);return x!=nil&&len(x)==1&&cap(x)==3&&x[:3][2]==0}`},
		{"badSize", "FAILED", "invalid slice size", `func F(n int)bool{x:=make([]int,n);return len(x)==n}`},
		{"badCap", "FAILED", "invalid slice size", `func F()bool{c:=1;x:=make([]int,2,c);return x!=nil}`},
		{"large", "UNKNOWN", "budget", `func F()bool{return make([]int,2000000)!=nil}`},
		{"overlap", "VERIFIED", "", `func F()bool{a:=[]int{1,2,3,4};n:=copy(a[1:],a);return n==3&&a[3]==3&&a[2]==2}`},
		{"overlapMutant", "FAILED", "ensures", `func F()bool{a:=[]int{1,2,3,4};copy(a[1:],a);return a[3]==1}`},
		{"bool", "VERIFIED", "", `func F()bool{a:=[]bool{true,false,true};copy(a,a[1:]);return !a[0]&&a[1]}`},
		{"nil", "VERIFIED", "", `func F()bool{var a []int;b:=[]int{1};n:=copy(b,a);return n==0&&b[0]==1}`},
		{"separateInputs", "UNKNOWN", "budget", `func F(a,b []int)bool{copy(a,b);return true}`},
		{"callerStorage", "UNKNOWN", "side effect", `func F()bool{a:=make([]int,1);return counts(a)==1&&a[0]==0}
func counts(a []int)int{return copy(a,[]int{1})}`},
		{"returnCount", "VERIFIED", "", `func F()bool{a:=make([]int,2);return counts(a)==2}
func counts(a []int)int{return copy(make([]int,3),a)}`},
		{"symbolicCopy", "VERIFIED", "", `func F(a []int)bool{if len(a)<2{return true};b:=make([]int,2);n:=copy(b,a);return n==2&&a[1]==b[1]}`},
		{"header", "VERIFIED", "", `func F()bool{a:=[]int{1};b:=a;a,a[0]=make([]int,1),2;return a[0]==0&&b[0]==2}`},
		{"induction", "UNKNOWN", "effectful", `func F()bool{a:=[]int{0};b:=[]int{1}
 // proof:invariant i>=0 && i<=2
 for i:=0;i<2;i++{_=copy(a,b)}
 return a[0]==0}`},
		{"copyLimit", "UNKNOWN", "budget", `func F()bool{a:=make([]int,17);b:=make([]int,17);a[16]=1;copy(b,a);return b[16]==0}`},
		{"frozen", "VERIFIED", "", `func F()bool{i:=0;a:=[]int{1,2};i,a[i]=1,42;return i==1&&a[0]==42&&a[1]==2}`},
		{"repeat", "VERIFIED", "", `func F()bool{a:=[]int{0};a[0],a[0]=1,2;return a[0]==2}`},
		{"swap", "VERIFIED", "", `func F()bool{a:=[]int{1,2};a[0],a[1]=a[1],a[0];return a[0]==2&&a[1]==1}`},
		{"tuple", "VERIFIED", "", `func F(x int)bool{a,b:=pair(x);return a+b==3}
func pair(x int)(int,int){if x<0{return 1,2};return 2,1}`},
		{"named", "VERIFIED", "", `func F()bool{x,y:=pair();return x==2&&y==1}
func pair()(a,b int){a,b=1,2;return b,a}`},
		{"method", "VERIFIED", "", `func F()bool{var g Gen; ok:=g.Next();return ok&&g.k==1&&g.a[0]==7}
type Gen struct{k int;a []int}
func(g *Gen)Next()bool{g.a=make([]int,1);g.a[0]=7;g.k++;return true}`},
		{"effect", "FAILED", "ensures", `func F(b bool)bool{var g Gen;ok:=g.Next(b);return !ok||g.k==0}
type Gen struct{k int}
func(g *Gen)Next(b bool)bool{if b{g.k=1;return true};return false}`},
		{"pointer", "VERIFIED", "", `func F(g *Gen)bool{if g==nil{return true};ok:=g.Next();return ok&&g.k==1}
type Gen struct{k int;a []int}
func(g *Gen)Next()bool{g.k=1;return true}`},
		{"divide", "VERIFIED", "", `func F()bool{i:=-11;i/=2;i%=3;return i== -2}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, "// proof:ensures result\n"+tc.src, solver, 5*time.Second)
			if r.Status != tc.want || !strings.Contains(r.Reason, tc.reason) {
				t.Fatalf("%+v", r)
			}
		})
	}
}

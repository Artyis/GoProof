package main

import (
	"go/ast"
	"go/types"
	"slices"
	"testing"

	"golang.org/x/tools/go/packages"
	"goproof/internal/audit"
)

func TestSSAIntervals(t *testing.T) {
	sampleModule(t, `package sample
 type S struct{ N int }
 func Asc(a []S){for i:=0;i<len(a);i++{a[i].N=0}}
 func Desc(a []S){for i:=len(a);i>0;i--{a[i-1].N=0}}
 func Each(a []S){for i:=range a{a[i].N=1}}
 func Last(a []S)S{if len(a)==0{return S{}};return a[len(a)-1]}
 func Wrong(a,b []S){for i:=range a{b[i].N=0}}
 func Past(a []S){for i:=0;i<=len(a);i++{a[i].N=0}}
 func Below(a []S,i int)S{if i<len(a){return a[i]};return S{}}
 func Shrink(a []S){for i:=range a{a=a[:0];a[i].N=3}}
 func Slice(a []S,l,h,m int)[]S{if l<0||l>h||h>m||m>cap(a){return nil};return a[l:h:m]}
 func Reslice(a []S,n int)[]S{if n>=0&&n<=cap(a){return a[:n]};return nil}
 func BadCap(a []S,n int)[]S{if n>=0&&n<=len(a){return a[:n:n-1]};return nil}
 func BadLength(a []S,i int)S{if i>=0&&i<cap(a){return a[i]};return S{}}
 func Copy(a,b []S)int{return copy(a,b)}
 func Fresh(n int)[]S{if n<0||n>128{return nil};return make([]S,n,128)}
 func Large(n int)[]S{return make([]S,n)}
 func Reversed(n int)[]S{if n<0||n>128{return nil};return make([]S,128,n)}
 func Shift(n int8,s S)int8{if n<127{return n+1};return n}
 func Wrap(n int8,s S)int8{return n+1}
 func Mul(n int16,s S)int16{if n >= -100 && n<=100{return n*n};return 0}
 func BigMul(n int16,s S)int16{if n>=-200&&n<=200{return n*n};return 0}
 func Diff(n,m uint64,s S)uint64{if n>=m{return n-m};return 0}
 func Under(n,m uint64,s S)uint64{return n-m}
 func Unsigned(n uint64,s S)uint64{if n<18446744073709551615{return n+1};return 0}
 func Broken(n uint64,s S)uint64{if n<=18446744073709551615{return n+1};return 0}
 func Signed(n int64,s S)int64{if n == -9223372036854775808{return 0};return n-1}
 func Overflow(n int64,s S)int64{return n-1}
 func Guarded(a []S)[]S{if len(a)<cap(a){return append(a,S{})};return a}
 func Untested(a []S)[]S{return append(a,S{})}
 var fixed=[]S{{},{}}
 var changing=[]S{{},{}}
 func change(x []S){changing=x}
 func Fixed()[]S{var r []S;for _,s:=range fixed{r=append(r,s)};return r}
 func Changing()[]S{var r []S;for _,s:=range changing{r=append(r,s)};return r}
 func Join(s S,b bool)int8{x:=int8(4);if b{x=100};return x+27}
 func UnsafeJoin(s S,b bool)int8{x:=int8(4);if b{x=101};return x+27}
 func Neg(n int8,s S)int8{if n!= -128{return -n};return 0}
 func MinNeg(n int8,s S)int8{return -n}
 func Quot(x,y int8,s S)int8{if y==0||x == -128{return 0};return x/y}
 func MinQuot(x,y int8,s S)int8{if y==0{return 0};return x/y}
 func Zero(x,y int8,s S)int8{return x%y}
 func Narrow(n int,s S)uint8{if n>=0&&n<=255{return uint8(n)};return 0}
 func LostBits(n int,s S)uint8{return uint8(n)}
 func Mutated(p *[1]*S){if p!=nil{a:=&p[0];if *a!=nil{clear(p[:]);(*a).N=1}}}
 type Box[T any] struct{Items []T}
 func (b Box[T]) Allocate(n int)[]T{if n<0||n>32{return nil};return make([]T,n)}
 `)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyze(pkgs, agentOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Asc", "Desc", "Each", "Last", "Slice", "Reslice", "Copy", "Fresh", "Shift", "Mul", "Diff", "Unsigned", "Signed", "Guarded", "Fixed", "Join", "Neg", "Quot", "Narrow"} {
		if !slices.Contains(r.Structural, "sample."+name) {
			t.Errorf("missing proof of %s: %v", name, r.Unresolved)
		}
	}
	for _, name := range []string{"Past", "Wrong", "Below", "Shrink", "BadCap", "BadLength", "Large", "Reversed", "Wrap", "BigMul", "Under", "Broken", "Overflow", "Untested", "Changing", "Mutated", "UnsafeJoin", "MinNeg", "MinQuot", "Zero", "LostBits"} {
		if slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("false proof of %s", name)
		}
	}
}

func TestIntervalFallback(t *testing.T) {
	sampleModule(t, `package sample
 func Width(n int)int{if n>=0&&n<=2147483647{return n+1};return 0}
 func Bad(a []int,i int)int{return a[i]}
 func Safe(a []int,i int)int{if i<0||i>=len(a){return 0};return a[i]}
 func Prior(a []int,i int)int{if i<0||i>=len(a){return 0};return a[i]}
 `)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"386", "amd64"} {
		pkgs[0].TypesSizes = types.SizesFor("gc", arch)
		r, err := audit.Analyze(pkgs, func(_ *packages.Package, f *ast.FuncDecl) (string, string, map[string]string) {
			if f.Name.Name == "Prior" {
				return "FAILED", "prior failure", nil
			}
			return "UNKNOWN", "solver unsupported", nil
		})
		if err != nil || len(r.Findings) != 1 || r.Findings[0].Function != "sample.Prior" || r.IntervalChecks["sample.Safe"] == 0 || r.IntervalChecks["sample.Bad"] != 0 || (r.IntervalChecks["sample.Width"] > 0) != (arch == "amd64") {
			t.Fatal(arch, err, r)
		}
	}
}

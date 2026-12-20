package main

import (
	"go/ast"
	"go/types"
	"slices"
	"testing"

	"golang.org/x/tools/go/packages"
	"goproof/internal/audit"
)

func TestStage20Refinements(t *testing.T) {
	r := inspectRequirements(t, `package sample
 import ("strings"; "maps"; "strconv";"math/big";"go/token")
 type S struct{P *int}
 func Start(s *S,x string)int{if s==nil||s.P==nil{return 0}; _=strings.TrimSpace(x);return *s.P}
 func Equal(p,q *S) *int { if p==nil||p!=q{return nil};return q.P }
 func Unequal(p,q *S) *int { if p==nil||p==q{return nil};return q.P }
 func Mutate(p *S){p.P=nil}
 func Reset(p *S) int {if p==nil||p.P==nil{return 0};Mutate(p);return *p.P}
 func Cloned(s S,m,n map[int]int){if len(m)==0{return};d:=maps.Clone(m);maps.Copy(d,n)}
 func NilDest(s S,m,n map[int]int){d:=maps.Clone(m);maps.Copy(d,n)}
 func AfterCopy(s S,m,n map[int]int){maps.Copy(m,n);m[0]=1}
 func SafeMap(s S,m map[int]int){if len(m)>0{m[2]=0}}
 func Prefix(s S,x,p string)string{if !strings.HasPrefix(x,p){return ""};return x[len(p):]}
 func Suffix(s S,x string)byte{if strings.HasSuffix(x,"!"){return x[len(x)-1]};return 0}
 func Wrong(s S,x,p string)string{if strings.Contains(x,p){return x[1:]};return ""}
 func Trim(s S,x string)string{return x[:len(strings.Trim(x,"!"))]}
 func Find(s S,x string)byte{i:=strings.IndexByte(x,'/');if i>=0{return x[i]};return 0}
 func End(s S,x string)byte{i:=strings.LastIndex(x,"");if i>=0{return x[i]};return 0}
 func Std(s S,x string,n int)bool{return token.IsIdentifier(x)&&strings.EqualFold(x,strconv.Itoa(n))}
 func Big(s S,n int64)*big.Int{return big.NewInt(n)}
 func Clip(s S,x int)[1]int { var a [1]int; a[max(0,min(x,0))]=3;return a }
 func Mask(a [8]S,x int)S{return a[x&7]}
 func BadMask(a [7]S,x int)S{return a[x&7]}
 func Rem(a [7]S,x int)S{if x<0{return S{}};return a[x%7]}
 func Negative(a [7]S,x int)S{return a[x%7]}
 func Div(s S,x int8)int8{return x/2+64}
 func Overflow(s S,x int8)int8{return x/2+65}
 func BadClamp(s S,x int8)int8{return max(x,1)+1}
 `)
	for _, n := range []string{"Start", "Equal", "Cloned", "SafeMap", "Prefix", "Suffix", "Trim", "Find", "Std", "Big", "Clip", "Mask", "Rem", "Div"} {
		if !slices.Contains(r.Structural, "sample."+n) {
			t.Errorf("missing %s: %v %v", n, r.Unresolved, r.Inferred)
		}
	}
	for _, n := range []string{"Unequal", "Reset", "NilDest", "AfterCopy", "Wrong", "End", "BadMask", "Negative", "Overflow", "BadClamp"} {
		if slices.Contains(r.Proved, "sample."+n) {
			t.Errorf("unsafe proof %s", n)
		}
	}
}

func TestStringTargetSize(t *testing.T) {
	sampleModule(t, `package sample
 type S struct{}
 func Join(s S,x string)string{return x+"!"}
 func Bounded(s S,x string)string{if len(x)>32{return x};return x+"!"}
 `)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"386", "amd64"} {
		pkgs[0].TypesSizes = types.SizesFor("gc", arch)
		r, err := audit.Analyze(pkgs, func(*packages.Package, *ast.FuncDecl) (string, string, map[string]string) {
			return "UNKNOWN", "unsupported", nil
		})
		if err != nil || !slices.Contains(r.Proved, "sample.Bounded") || slices.Contains(r.Proved, "sample.Join") != (arch == "amd64") {
			t.Fatal(arch, err, r)
		}
	}
}

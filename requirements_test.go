package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"goproof/internal/audit"
)

func inspectRequirements(t *testing.T, src string) audit.Report {
	t.Helper()
	sampleModule(t, src)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyzeFrom(pkgs, agentOptions(t), "sample.Start")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInferredSafety(t *testing.T) {
	r := inspectRequirements(t, `package sample
 type S struct{N int}
 func Get(a []S,i int)S{return a[i]}
 func Forward(j int,b []S)S{return Get(b,j)}
 func Start(a []S,i int)S{if i<0||i>=len(a){return S{}};return Forward(i,a)}
 func Wrong(a,b []S,i int)S{if i<0||i>=len(a){return S{}};return Forward(i,b)}
 func Part(a []S,l,h int)[]S{return a[l:h]}
 func Narrow(d S,x int8)int8{return x+1}
 func Safe(d S,x int8)int8{if x<127{return Narrow(d,x)};return 0}
 func Bad(d S)int8{return Narrow(d,127)}
 func Read(p *S)int{return p.N}
 func Both(m map[int]int,p *S){m[1]=Read(p)}
 func Key(m map[any]int,k any)int{return m[k]}
 func GoodKey(m map[any]int)int{return Key(m,3)}
 func BadKey(m map[any]int)int{return Key(m,[]int{1})}
 func Impossible(a []S,x int8)int8{_=a[x];return x-(-128)}
 `)
	expected := map[string][]string{
		"Get": {"i < len(a)", "i >= 0"}, "Forward": {"j < len(b)", "j >= 0"},
		"Part": {"h <= cap(a)", "l <= h", "l >= 0"}, "Narrow": {"x <= 126"},
		"Read": {"p != nil"}, "Both": {"m != nil", "p != nil"}, "Key": {"comparable(k)"},
	}
	for _, c := range r.Inferred {
		name := strings.TrimPrefix(c.Function, "sample.")
		if want, ok := expected[name]; ok {
			if !slices.Equal(c.Requires, want) {
				t.Errorf("%s: %v, want %v", name, c.Requires, want)
			}
			delete(expected, name)
		}
		if name == "Impossible" {
			t.Fatal(c)
		}
	}
	if len(expected) != 0 {
		t.Errorf("missing %v: %v", expected, r.Inferred)
	}
	for _, name := range []string{"Start", "Safe", "GoodKey"} {
		if !slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("missing proof %s: %v", name, r.Unresolved)
		}
	}
	for _, name := range []string{"Wrong", "Get", "Forward", "Bad", "BadKey", "Both", "Impossible"} {
		if slices.Contains(r.Proved, "sample."+name) {
			t.Errorf("false proof %s", name)
		}
	}
	for _, name := range []string{"sample.Get", "sample.Forward"} {
		if !slices.Contains(r.Context.Discharged, name) {
			t.Errorf("not discharged %s: %v", name, r.Context)
		}
	}
}

func TestMixedObligations(t *testing.T) {
	r := inspectRequirements(t, `package sample
 type S struct{N int}
 func Get(a []S,i int)S{return a[i]}
 func Start(a []S,i int){if i>=0&&i<len(a){Get(a,i)};Get(a,i)}`)
	if len(r.Context.Discharged) > 0 || len(r.Context.Coverage) != 2 {
		t.Fatal(r.Context)
	}
	c := r.Context.Coverage[0]
	if c.Contexts != 2 || c.Satisfied != 1 || len(c.Missing) != 2 || !slices.Equal(c.Path, []string{"sample.Start", "sample.Get"}) {
		t.Fatal(c)
	}
}

func TestResultReuse(t *testing.T) {
	r := inspectRequirements(t, `package sample
 type S struct{N int}
 func Limit(s S,n int)int{if n<0{return 0};if n>2{return 2};return n}
 func List()[]S{return []S{{},{},{}}}
 func Pass(p *S)*S{return p}
 func BadList(b bool)[]S{if b{return nil};return List()}
 func Start(s S,n int)int{x:=List()[Limit(s,n)];return Pass(&x).N}
 func Maybe(s S,b bool)int{return BadList(b)[0].N}
 func Unchecked(s S,n int)int{return n+1}
 func BadResult(s S,n int)int{return List()[Unchecked(s,n)].N}
 `)
	if !slices.Contains(r.Proved, "sample.Start") || slices.Contains(r.Proved, "sample.Maybe") || slices.Contains(r.Proved, "sample.BadResult") {
		t.Fatal(r.Proved, r.Unresolved)
	}
	if len(r.Guarantees["sample.Limit"]) != 2 || len(r.Guarantees["sample.List"]) != 2 || len(r.Guarantees["sample.Pass"]) != 1 {
		t.Fatal(r.Guarantees)
	}
}

func TestCrossPackageRequirementsMCP(t *testing.T) {
	sampleModule(t, `package sample
 import "sample/lib"
 func Start(x []lib.S,i int)int{if i>=0&&i<len(x){return lib.Read(x,i)};return 0}`)
	if err := os.Mkdir("lib", 0700); err != nil {
		t.Fatal(err)
	}
	put(t, "lib/lib.go", `package lib
 type S struct{N int}
 func Read(a []S,i int)int{return a[i].N}`)
	s := server{patterns: []string{"./..."}, options: agentOptions(t)}
	v, err := s.call([]byte(`{"name":"analyze","arguments":{"entry":"sample.Start"}}`))
	if err != nil || v["isError"] != false {
		t.Fatal(v, err)
	}
	for _, part := range []string{"condition_coverage", "sample/lib.Read", "inferred_conditions", "sample.Start"} {
		if !strings.Contains(fmt.Sprint(v["content"]), part) {
			t.Fatal(v)
		}
	}
}

func TestBlockerRanking(t *testing.T) {
	r := inspectRequirements(t, `package sample
 type S struct{}
 func leaf(s S){panic("stop")}
 func mid(s S){leaf(s)}
 func Start(s S){mid(s)}
 `)
	if len(r.Blockers) != 1 || r.Blockers[0].Count != 3 || !slices.Equal(r.Blockers[0].Example, []string{"sample.Start", "sample.mid", "sample.leaf"}) {
		t.Fatal(r.Blockers)
	}
}

func TestConditionalModels(t *testing.T) {
	r := inspectRequirements(t, `package sample
 import ("fmt"; "math/big"; "crypto/sha256")
 type S struct{Text string}
 type B [32]byte
 func (b B)String()string{panic("custom")}
 func Start(s S)string{return fmt.Sprintf("%x",sha256.Sum256([]byte{}))}
 func Bytes(x []byte)string{return fmt.Sprintf("%x",sha256.Sum256(x))}
 func Custom(b B)string{return fmt.Sprintf("%x",b)}
 func Parse(s S)(*big.Int,bool){if len(s.Text)>128{return nil,false};text:=s.Text;if len(text)>128{return nil,false};return new(big.Int).SetString(text,10)}
 func Unknown(s S)(*big.Int,bool){return new(big.Int).SetString(s.Text,10)}
 func Base(s S)(*big.Int,bool){return new(big.Int).SetString("5",1)}
 `)
	for _, fn := range []string{"Bytes", "Parse"} {
		if !slices.Contains(r.Proved, "sample."+fn) {
			t.Fatal(fn, r.Proved, r.Unresolved)
		}
	}
	for _, fn := range []string{"Unknown", "Base", "Custom"} {
		if slices.Contains(r.Proved, "sample."+fn) {
			t.Fatal(fn, r.Proved)
		}
	}
}

func TestSiteGuardDoesNotProveFunction(t *testing.T) {
	r := inspectRequirements(t, `package sample
 type S struct{ N int }
 func Start(p *S)int{n:=p.N;if n!=0{panic("bad")};return n}`)
	if len(r.Inferred) != 0 || len(r.Findings) != 1 || r.Findings[0].SiteGuard != "p != nil" || r.Context.Counts["REACHABLE"] != 1 {
		t.Fatal(r)
	}
}

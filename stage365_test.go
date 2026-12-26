package main

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestStage365(t *testing.T) {
	for _, tc := range []struct{ name, want, src string }{
		{"shared", "VERIFIED", `func F(a,b []int)bool{if len(a)<2||len(b)==0{return true};x:=b[0];a[1:][0]=42;return b[0]==x||b[0]==42}`},
		{"overlap", "UNKNOWN", `func F(a,b []int)bool{if len(a)<2||len(b)==0{return true};x:=b[0];a[1:][0]=42;return b[0]==x}`},
		{"disjoint", "UNKNOWN", `func F(a,b []int)bool{if len(a)<2||len(b)==0{return true};a[1:][0]=42;return b[0]==42}`},
		{"copy", "VERIFIED", `func F(a,b []int)bool{if len(a)!=2||len(b)!=2{return true};x,y:=b[0],b[1];copy(a,b);return a[0]==x&&a[1]==y}`},
		{"iterator", "VERIFIED", `func F()bool{a:=[]int{1};g:=NewGen(a);ok:=g.Next();a[0]=42;b:=g.View();done:=g.Next();return ok&&!done&&b[0]==42&&g.i==0}` + generatorFixture},
		{"stale", "FAILED", `func F()bool{a:=[]int{1};g:=NewGen(a);ok:=g.Next();a[0]=42;b:=g.View();return ok&&b[0]==1}` + generatorFixture},
		{"instances", "VERIFIED", `func F()bool{a:=[]int{1};g:=NewGen(a);h:=NewGen(a);ok:=g.Next();return ok&&h.i== -1}` + generatorFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkSource(t, "// proof:ensures result\n"+tc.src, testSolver(t), 5*time.Second)
			if r.Status != tc.want {
				t.Fatalf("%+v", r)
			}
		})
	}
}

const generatorFixture = `
type Gen struct{i int; a []int}
func NewGen(a []int)*Gen{return &Gen{i:-1,a:a}}
func(g *Gen)Next()bool{if g.i+1<len(g.a){g.i++;return true};return false}
func(g *Gen)View()[]int{return g.a}`

func TestPrefix365(t *testing.T) {
	sampleModule(t, `package sample
import "sort"
func Product(a int)int{p:=1;for i:=2;i<=a;i++{p*=i};return p}
func Wrap(xs []int)int{if !sort.IntsAreSorted(xs){return 0};return Product(len(xs)-1)}
func Guard(xs []int)int{if len(xs)>20{return 0};return Product(len(xs)-1)}
func Changed(xs []int)int{return Product(len(xs)-2)}
func Earlier(xs []int)int{return xs[len(xs)]+Product(len(xs)-1)}
// proof:ensures result
func Sorted()bool{a:=[]int{3,-1,-1,2};return sort.IntsAreSorted(a[1:])&&!sort.IntsAreSorted(a)}
// proof:ensures result
func TooLong()bool{return sort.IntsAreSorted(make([]int,17))}
`)
	var buf bytes.Buffer
	code := scanCLI([]string{"-extended", "-json", "."}, &buf, &buf)
	var s scanReport
	if err := json.Unmarshal(buf.Bytes(), &s); err != nil || code != 2 || s.Checked != 7 {
		t.Fatal(code, buf.String())
	}
	for _, r := range s.Results {
		want := "UNKNOWN"
		switch r.Function {
		case "sample.Product", "sample.Wrap":
			want = "FAILED"
		case "sample.Sorted":
			want = "VERIFIED"
		}
		if r.Status != want {
			t.Errorf("%+v", r)
		}
	}
}

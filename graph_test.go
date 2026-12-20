package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const leafSource = `package calc
// proof:requires x >= 0 && x < 100
// proof:ensures result == x + 1
func Inc(x int)int{return x+1}
type Box struct{Amount int}
func Wrap(x int) Box{return Box{x}}
func (b Box) Value() int{return b.Amount}
`

func multiModule(t *testing.T) {
	t.Helper()
	sampleModule(t, `package sample
import ("sample/service"; alias "sample/calc")
// proof:requires x>=0 && x<99
// proof:ensures result==x+2
func Chain(x int)int{return service.Next(x)}
// proof:ensures result==x+1
func Unguarded(x int)int{return alias.Inc(x)}
// proof:ensures result==x
func Get(x int)int{b:=alias.Box{Amount:x};return b.Value()}
func Pass(x int)alias.Box{return service.Wrap(x)}
func Dynamic(f func()int)int{return f()}
func Recur(x int)int{return Other(x)}
func Other(x int)int{return Recur(x)}
`)
	for _, dir := range []string{"calc", "service"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	put(t, "calc/leaf.go", leafSource)
	put(t, "service/service.go", `package service
import "sample/calc"
// proof:requires x>=0 && x<99
// proof:ensures result==x+2
func Next(x int)int{return calc.Inc(calc.Inc(x))}
func Wrap(x int)calc.Box{return calc.Wrap(x)}
`)
}
func TestModuleGraph(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.jobs = 3
	multiModule(t)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil || len(pkgs) != 1 {
		t.Fatal(pkgs, err)
	}
	server := server{options: o, patterns: []string{"."}}
	output, err := server.invoke("graph", "graph", nil)
	if err != nil || len(output.(*callGraph).Nodes) != 12 {
		t.Fatal(output, err)
	}
	plan := o.prepare(pkgs)
	nodes := map[string]*node{}
	for _, n := range plan.graph.Nodes {
		nodes[n.Name] = n
	}
	if len(nodes) != 12 || nodes["sample.Dynamic"].Dynamic != 1 || !nodes["sample.Recur"].Recursive || !nodes["sample.Other"].Recursive || nodes["sample/service.Next"].Root || !slices.Equal(nodes["sample.Chain"].Calls, []string{"sample/service.Next"}) {
		t.Fatal(nodes)
	}
	if next := plan.checked[nodes["sample/service.Next"].fn]; next.Status != "VERIFIED" || !slices.Equal(next.Reused, []string{"sample/calc.Inc"}) {
		t.Fatal(next)
	}
	rows := o.scan([]string{"."})
	if len(rows) != 3 || rows[0].Status != "VERIFIED" || !slices.Equal(rows[0].Reused, []string{"sample/service.Next"}) || rows[1].Status != "FAILED" || !strings.Contains(rows[1].Reason, "callee proof:requires") || rows[2].Status != "VERIFIED" {
		t.Fatalf("%+v", rows)
	}
	report, err := analyze(pkgs, o)
	if err != nil {
		t.Fatal(err)
	}
	if report.Functions != 7 || report.Unknown != len(report.Unresolved) || !slices.Contains(report.Structural, "sample.Pass") || !slices.Equal(report.Reused["sample.Pass"], []string{"sample/service.Wrap"}) {
		t.Fatalf("%+v", report)
	}
}
func TestTransitiveInvalidation(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.filter = "Chain"
	multiModule(t)
	var err error
	o.cache, err = newCache(t.TempDir(), o.solver)
	if err != nil {
		t.Fatal(err)
	}
	single(t, o, "VERIFIED")
	if !single(t, o, "VERIFIED").Cached {
		t.Fatal("missing source hit")
	}
	bad := strings.Replace(leafSource, "return x+1", "return x-1", 1)
	path, _ := filepath.Abs("calc/leaf.go")
	o.overlay = map[string][]byte{path: []byte(bad)}
	if r := single(t, o, "FAILED"); r.Cached || len(r.Reused) != 0 {
		t.Fatal(r)
	}
	o.overlay = nil
	single(t, o, "VERIFIED")
	put(t, path, bad)
	single(t, o, "FAILED")
}
func TestCrossPackagePolicy(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	o.filter = "Chain"
	multiModule(t)
	all, err := loadOverlay([]string{"./..."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	o.trusted, err = bind(all, nil)
	if err != nil {
		t.Fatal(err)
	}
	put(t, "calc/leaf.go", strings.Replace(leafSource, "// proof:requires x >= 0 && x < 100\n// proof:ensures result == x + 1\n", "", 1))
	single(t, o, "VERIFIED")
	put(t, "calc/leaf.go", strings.Replace(leafSource, "result == x + 1", "true", 1))
	if single(t, o, "UNKNOWN").Function != "contracts" {
		t.Fatal("accepted altered dependency")
	}
}
func TestStructuralGuards(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
type Row struct{P *int}
func Safe(r Row)int{if r.P==nil{return 0};return *r.P}
func Changed(r Row)int{if r.P==nil{return 0};r.P=nil;return *r.P}
func Missing(r Row)int{return *r.P}
func BadCall(r Row)int{return Missing(r)}
func Cyclic(r Row)int{return Cyclic(r)}
func Out(a [3]int,r Row)int{for i:=0;i<=3;i++{if a[i]>0{return i}};return 0}
func Eq(x,y any)bool{return x==y}
func Unknown(r Row,fn func(Row)int)int{return fn(r)}
`)
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := analyze(pkgs, o)
	if err != nil || r.Unknown != 5 || len(r.Findings) != 2 || !slices.Equal(r.Proved, []string{"sample.Safe"}) {
		t.Fatal(r, err)
	}
	for _, finding := range r.Findings {
		if finding.Rule != "nil-dereference" || finding.NilSource != map[string]string{"sample.Unknown": "nil-function", "sample.Missing": "field"}[finding.Function] {
			t.Fatal(finding)
		}
	}
}

func TestDerivedSummary(t *testing.T) {
	o := agentOptions(t)
	o.mode = "verify"
	sampleModule(t, `package sample
import "sample/lib"
// proof:ensures result == (x >= 0)
func Check(x int)bool{return lib.Nonnegative(x)}
// proof:ensures result == x + 1
func Bad(x int)int{return lib.Next(x)}
`)
	if err := os.Mkdir("lib", 0700); err != nil {
		t.Fatal(err)
	}
	put(t, "lib/lib.go", `package lib
const Min=0
func Nonnegative(x int)bool{return x>=0}
func Next(x int)int{return x+1}
`)
	rows := o.scan([]string{"."})
	if len(rows) != 2 || rows[0].Status != "VERIFIED" || !slices.Equal(rows[0].Reused, []string{"sample/lib.Nonnegative"}) || rows[1].Status != "FAILED" || len(rows[1].Reused) != 0 {
		t.Fatal(rows)
	}
	pkgs, err := loadOverlay([]string{"."}, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := analyze(pkgs, o)
	if err != nil || !slices.Equal(report.SummaryUses["sample.Check"], rows[0].Reused) || len(report.Findings) != 1 {
		t.Fatal(report, err)
	}
}

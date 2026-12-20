package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goproof/internal/proof"
)

func sampleModule(t *testing.T, src string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	put(t, "go.mod", "module sample\n\ngo 1.26.0\n")
	put(t, "sample.go", src)
}
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}
func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func single(t *testing.T, o options, want string) result {
	t.Helper()
	rs := o.scan([]string{"."})
	if len(rs) != 1 || rs[0].Status != want {
		t.Fatalf("want %s, got %+v", want, rs)
	}
	return rs[0]
}
func agentOptions(t *testing.T) options {
	path, err := filepath.Abs(testSolver(t))
	if err != nil {
		t.Fatal(err)
	}
	return options{solver: path, timeout: 5 * time.Second}
}

func TestAgentWorkflow(t *testing.T) {
	o := agentOptions(t)
	src := string(read(t, "testdata/agent/demo.go"))
	sampleModule(t, src)
	o.mode = "fix"
	o.write = true
	single(t, o, "UNKNOWN")
	o.write = false
	o.filter = "Sum"
	r := single(t, o, "PROPOSED")
	if r.Edit.After != "+" || r.Inputs["b"] == "0" || string(read(t, "sample.go")) != src {
		t.Fatal(r)
	}
	o.write = true
	for _, task := range []struct{ mode, name, expect string }{
		{"fix", "Sum", "+"}, {"fix", "Last", "len(xs) - 1"},
		{"infer", "Count", "count == i"},
		{"suggest", "Add", "proof:requires"}, {"suggest", "Max", "result >= a"}, {"suggest", "At", "len(xs)"},
	} {
		o.mode = task.mode
		o.filter = task.name
		r := single(t, o, "APPLIED")
		if !strings.Contains(r.Edit.After, task.expect) {
			t.Fatal(r)
		}
	}
	if !strings.Contains(string(read(t, "sample.go")), "// proof:ensures result == a + b") {
		t.Fatal("modified original contract")
	}
	rows := scan([]string{"."}, o.solver, o.timeout)
	if len(rows) != 6 {
		t.Fatal(rows)
	}
	for _, r := range rows {
		if r.Status != "VERIFIED" {
			t.Error(r)
		}
	}
}

func TestRejectPartialRepair(t *testing.T) {
	o := agentOptions(t)
	const src = `package sample
// proof:requires x >= 0 && x < 10
// proof:ensures result == x + 3
func F(x int)int{return x-1}
`
	sampleModule(t, src)
	o.mode = "fix"
	o.write = true
	o.filter = "F"
	single(t, o, "FAILED")
	if string(read(t, "sample.go")) != src {
		t.Fatal("invalid repair written")
	}
}

func TestCertificates(t *testing.T) {
	o := agentOptions(t)
	src := strings.Replace(string(read(t, "examples/bank.go")), "package examples", "package sample", 1)
	sampleModule(t, src)
	o.mode = "certify"
	o.dir = t.TempDir()
	rs := o.scan([]string{"."})
	if len(rs) != 2 {
		t.Fatal(rs)
	}
	for _, r := range rs {
		if r.Status != "VERIFIED" {
			t.Fatal(r)
		}
	}
	path := rs[0].Reason
	raw := read(t, path)
	o.mode = "check"
	o.solver = "./nonexistent"
	o.filter = "Withdraw"
	single(t, o, "VERIFIED")
	var c proof.Certificate
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c.Steps[0][0] = "0"
	if err := writeJSON(path, c); err != nil {
		t.Fatal(err)
	}
	single(t, o, "UNKNOWN")
	put(t, path, string(raw))
	put(t, "sample.go", strings.Replace(src, "return balance - amount", "return balance + amount", 1))
	single(t, o, "UNKNOWN")
	put(t, "sample.go", strings.Replace(src, "result >= 0", "result > 0", 1))
	single(t, o, "UNKNOWN")
	put(t, "sample.go", strings.Replace(src, "return balance - amount", "return balance * amount", 1))
	single(t, o, "UNKNOWN")
}

func TestIncremental(t *testing.T) {
	o := agentOptions(t)
	const src = `package sample
// proof:ensures result == x
func F(x int) int {return helper(x)}
func helper(x int)int{return inner(x)}
func inner(x int)int{return x}
// proof:ensures result == y
func Other(y int)int{return y}
`
	sampleModule(t, src)
	var err error
	o.cache, err = newCache(t.TempDir(), o.solver)
	if err != nil {
		t.Fatal(err)
	}
	o.mode = "verify"
	check := func(f, other bool, status string) {
		t.Helper()
		r := o.scan([]string{"."})
		if len(r) != 2 || r[0].Cached != f || r[1].Cached != other || r[0].Status != status || r[1].Status != "VERIFIED" {
			t.Fatalf("%+v", r)
		}
	}
	check(false, false, "VERIFIED")
	check(true, true, "VERIFIED")
	put(t, "sample.go", strings.Replace(src, "return x}", "return x+1}", 1))
	check(false, true, "FAILED")
	check(true, true, "FAILED")
	put(t, "sample.go", strings.Replace(src, "result == x", "result > x", 1))
	check(false, true, "FAILED")
	entries, err := os.ReadDir(o.cache.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		put(t, filepath.Join(o.cache.dir, e.Name()), "{broken")
	}
	check(false, false, "FAILED")
}

func TestInferredProofDoesNotLeakIntoPlainCache(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, string(read(t, "testdata/agent/demo.go")))
	var err error
	o.cache, err = newCache(t.TempDir(), o.solver)
	if err != nil {
		t.Fatal(err)
	}
	o.filter = "Count"
	o.mode = "verify"
	o.infer = true
	if r := single(t, o, "VERIFIED"); r.Edit == nil {
		t.Fatal("missing inferred invariant")
	}
	o.infer = false
	if r := single(t, o, "UNKNOWN"); r.Cached {
		t.Fatal("assumed uncommitted invariant")
	}
}

func TestRejectedCertificateForIntermediateOverflow(t *testing.T) {
	o := agentOptions(t)
	sampleModule(t, `package sample
// proof:ensures result == x
func F(x int8)int8{return (x+1)-1}
`)
	o.dir = t.TempDir()
	o.mode = "certify"
	single(t, o, "FAILED")
	o.mode = "check"
	single(t, o, "UNKNOWN")
}

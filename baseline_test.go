package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestBaselineGate(t *testing.T) {
	sampleModule(t, "package sample\n")
	const broken = "package sample\nfunc Quotient(a,b int)int{return a/b}\n"
	put(t, "op.go", broken)
	run := func(code int, args ...string) scanReport {
		t.Helper()
		var out, diagnostics bytes.Buffer
		got := scanCLI(append([]string{"-json"}, args...), &out, &diagnostics)
		var report scanReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || got != code || report.ExitCode != code {
			t.Fatalf("%v: %d %s %s", args, got, out.String(), diagnostics.String())
		}
		return report
	}
	file := "reviewed.json"
	if b := run(0, "-write-baseline", file).Baseline; b == nil || b.Known != 1 {
		t.Fatal(b)
	}
	before := read(t, file)
	if strings.Contains(string(before), "inputs") || strings.Contains(string(before), "op.go") {
		t.Fatal(string(before))
	}
	run(2, "-write-baseline", file)
	put(t, "op.go", "// moved\n"+broken)
	if b := run(0, "-baseline", file).Baseline; b.Known != 1 || b.Absent != 0 || b.New != 0 {
		t.Fatal(b)
	}
	run(2, "-baseline", file, ".")
	run(2, "-baseline", file, "-z3", "./missing")
	put(t, "op.go", strings.Replace(broken, "a/b", "b/a", 1))
	r := run(1, "-baseline", file)
	if r.Baseline.Absent != 1 || r.Baseline.New != 1 || r.Results[0].Baseline != "new" {
		t.Fatal(r)
	}
	put(t, "op.go", "package sample\nfunc Quotient(a,b int)int{return a}\n")
	if b := run(0, "-baseline", file).Baseline; b.Absent != 1 {
		t.Fatal(b)
	}
	run(0, "-write-baseline", "clean.json")
	put(t, "op.go", broken)
	run(1, "-baseline", "clean.json")
	put(t, "op.go", "package sample\nfunc Bad(){notDeclared()}")
	run(2, "-baseline", file)
	put(t, "op.go", "package sample\n// proof:bad\nfunc Bad(){}")
	run(2, "-baseline", file)
	if !bytes.Equal(before, read(t, file)) {
		t.Fatal("baseline was changed")
	}
	put(t, "op.go", broken)
	for _, raw := range []string{"{}", string(before) + "[]", strings.Replace(string(before), "v1", "v2", 1)} {
		if err := os.WriteFile("bad.json", []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		run(2, "-baseline", "bad.json")
	}
}

func TestBaselineUnresolved(t *testing.T) {
	s := summarizeScan([]result{{Function: "x", Status: "UNKNOWN", Reason: "unsupported", location: &location{path: "a.go"}}, {Function: "y", Status: "PARTIAL", location: &location{path: "a.go"}}}, 0)
	f := t.TempDir() + "/baseline.json"
	for _, mode := range []bool{false, true} {
		read, write := "", f
		if mode {
			read, write = write, read
		}
		if err := s.gate([]string{"."}, read, write); err != nil || s.ExitCode != 0 || s.Counts["UNKNOWN"] != 1 || s.Counts["PARTIAL"] != 1 {
			t.Fatal(err, s)
		}
	}
}

func TestBaselineBranchIdentity(t *testing.T) {
	const before = `package sample
func Ratio(a,b int,left bool) int {
 if left {return a/b}
 return 0
}`
	sampleModule(t, before)
	check := func(expected int, args ...string) {
		t.Helper()
		var b bytes.Buffer
		if code := scanCLI(args, &b, &b); code != expected {
			t.Fatalf("got %d want %d: %s", code, expected, b.String())
		}
	}
	check(0, "-write-baseline", "base.json")
	check(0, "-write-baseline", "copy.json")
	put(t, "sample.go", "// moved\n"+strings.Replace(before, "if left", "\n if left", 1))
	check(0, "-baseline", "base.json")
	for _, body := range []string{"if !left {return a/b};return 0", "if left {return 0};return a/b", "if left {return 0}else{return a/b}"} {
		put(t, "sample.go", before[:strings.Index(before, "if left")]+body+"\n}")
		check(1, "-baseline", "base.json")
	}
}

func TestSemanticContractBaseline(t *testing.T) {
	sampleModule(t, identity)
	var buf bytes.Buffer
	if scanCLI([]string{"-write-baseline", "good.json"}, &buf, &buf) != 0 {
		t.Fatal(buf.String())
	}
	for i, clause := range []string{"ensures 1", "ensures result", "requires x", "ensures true && 1", "ensures missing == 1", "ensures result == false"} {
		put(t, "sample.go", strings.Replace(identity, "ensures result == x", clause, 1))
		for _, args := range [][]string{{"-baseline", "good.json"}, {"-write-baseline", fmt.Sprintf("invalid%d.json", i)}} {
			buf.Reset()
			if code := scanCLI(args, &buf, &buf); code != 2 {
				t.Errorf("%s %v returned %d: %s", clause, args, code, buf.String())
			}
		}
	}
}

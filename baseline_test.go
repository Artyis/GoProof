package main

import (
	"bytes"
	"encoding/json"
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

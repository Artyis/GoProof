package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestScanFirstRun(t *testing.T) {
	sampleModule(t, `package sample
func Skip(s string) string { return s }
`)
	var out, diagnostics bytes.Buffer
	if code := scanCLI(nil, &out, &diagnostics); code != 2 || !strings.Contains(out.String(), "1 skipped") || !strings.Contains(out.String(), "proof:ensures") {
		t.Fatal(code, out.String(), diagnostics.String())
	}
	if err := os.Mkdir("sub", 0755); err != nil {
		t.Fatal(err)
	}
	put(t, "sub/helper.go", `package sub
func Divide(a,b int)int{return a/b}
`)
	out.Reset()
	if code := scanCLI([]string{"-json"}, &out, &diagnostics); code != 1 {
		t.Fatal(code, out.String(), diagnostics.String())
	}
	var report scanReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Schema != "goproof.scan.v1" || report.ExitCode != 1 || report.Checked != 1 || report.Skipped != 1 || report.Counts["FAILED"] != 1 || len(report.Results) != 1 {
		t.Fatal(out.String())
	}
	r := report.Results[0]
	if r.File != "sub/helper.go" || r.Line != 2 || r.Inputs["b"] != "0" {
		t.Fatal(out.String())
	}
	out.Reset()
	if code := scanCLI([]string{"./sub"}, &out, &diagnostics); code != 1 || !strings.Contains(out.String(), "sub/helper.go:2") || !strings.Contains(out.String(), "-func 'sample/sub.Divide' ./sub") {
		t.Fatal(code, out.String())
	}
}

func TestScanEnvironment(t *testing.T) {
	for _, c := range []struct {
		args []string
		code int
		hint string
	}{
		{[]string{"-z3", "./absent", "-json"}, 2, "Z3 not found"},
		{[]string{"-j", "0"}, 2, "positive"},
		{[]string{".", "-json"}, 2, "before package"},
		{[]string{"-help"}, 0, "Usage:"},
	} {
		var out bytes.Buffer
		if got := scanCLI(c.args, &out, &out); got != c.code || !strings.Contains(out.String(), c.hint) {
			t.Error(got, out.String())
		}
	}
}

package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseReport(t *testing.T) {
	for _, tc := range []struct {
		status string
		code   int
	}{{"VERIFIED", 0}, {"FAILED", 1}, {"UNKNOWN", 2}, {"PARTIAL", 2}, {"unexpected", 2}} {
		r := reportFor([]result{{Status: "VERIFIED"}, {Status: tc.status}})
		if r.ExitCode != tc.code || r.Counts[tc.status] == 0 || r.Version != version || r.Schema != "goproof.verify.v1" {
			t.Fatal(r)
		}
	}
	if reportFor(nil).ExitCode != 2 || reportFor([]result{{Status: "FAILED"}, {Status: "PARTIAL"}}).ExitCode != 2 {
		t.Fatal("incomplete must block CI")
	}
	o := agentOptions(t)
	if got := checkSolvers(o.solver, ""); got != "ok" {
		t.Fatal(got)
	}
	if got := checkSolvers(filepath.Join(t.TempDir(), "missing"), ""); !strings.HasPrefix(got, "ERROR") {
		t.Fatal(got)
	}
	if c, err := exec.LookPath("cvc5"); err == nil {
		if got := checkSolvers(o.solver, c); got != "ok" {
			t.Fatal(got)
		}
	}
}

func TestAgentHTTPReport(t *testing.T) {
	o := agentOptions(t)
	o.mode = "mcp"
	sampleModule(t, `package sample
import("net/http";"time")
func Test(w http.ResponseWriter,r *http.Request){_=time.Now();w.WriteHeader(201)}
`)
	s := server{options: o, patterns: []string{"."}}
	data, err := s.invoke("verify_http", "http", nil)
	if err != nil {
		t.Fatal(err)
	}
	report := data.(verificationReport)
	if report.Counts["PARTIAL"] != 1 || report.ExitCode != 2 {
		t.Fatal(report)
	}
	s.options.trusted = policy{}
	if _, err := s.invoke("verify_http", "http", nil); err == nil {
		t.Fatal("signed policy bypass")
	}
}

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Ask a second solver about feasibility and the disjunction of violations,
// independent of Z3's nested ite encoding used for witness selection.
func (v *engine) cross(path string, timeout time.Duration, status string) {
	if path == "" || status == "UNKNOWN" {
		return
	}
	var b strings.Builder
	b.WriteString("(set-logic ALL)\n")
	b.WriteString(v.script.String())
	b.WriteString("(check-sat)\n(assert (or false")
	for _, q := range v.checks {
		fmt.Fprintf(&b, " %s", q.condition)
	}
	b.WriteString("))\n(check-sat)\n")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--lang=smt2", "--incremental", "--arrays-exp")
	cmd.Stdin = strings.NewReader(b.String())
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		reject("CVC5: %v", ctx.Err())
	}
	if err != nil {
		reject("CVC5: %v %.300s", err, out)
	}
	want := "sat\nunsat"
	if status == "FAILED" {
		want = "sat\nsat"
	}
	if strings.ReplaceAll(strings.TrimSpace(string(out)), "\r\n", "\n") != want {
		reject("CVC5 did not confirm %s: %.200s", status, out)
	}
}

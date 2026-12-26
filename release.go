package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const version = "0.3.1-dev"

type verificationReport struct {
	Schema   string         `json:"schema"`
	Version  string         `json:"version"`
	ExitCode int            `json:"exitCode"`
	Counts   map[string]int `json:"counts"`
	Results  []result       `json:"results"`
}

func reportFor(rows []result) verificationReport {
	report := verificationReport{
		Schema: "goproof.verify.v1", Version: version, Results: rows,
		Counts: map[string]int{"VERIFIED": 0, "FAILED": 0, "PARTIAL": 0, "UNKNOWN": 0},
	}
	for _, r := range rows {
		report.Counts[r.Status]++
		switch r.Status {
		case "VERIFIED":
		case "FAILED":
			report.ExitCode = max(1, report.ExitCode)
		default:
			report.ExitCode = 2
		}
	}
	if len(rows) == 0 {
		report.ExitCode = 2
	}
	return report
}

const usage = `GoProof ` + version + ` — verify Go contracts

  goproof scan                     start here: scan ./... without configuration
  goproof scan -write-baseline baseline.json  record existing failures
  goproof scan -baseline baseline.json        gate new failures in CI
  goproof scan -json ./api         export findings for one package
  goproof scan -generate-tests .   write supported regression tests without running them
  goproof scan -sarif scan.sarif . export diagnostics for code scanning
  goproof doctor                   check Go and Z3
  goproof verify ./...             verify annotated functions
  goproof verify -http -report .   check HTTP handlers, with JSON totals
  goproof verify -auto ./...       infer scalar postconditions
  goproof verify -h                list verifier flags
  goproof version                  print version

Other commands: effects, routes, reach, audit, graph, contracts, coverage, suggest, infer, fix,
                certify, check, mcp, lsp
Exit codes for scan and verify: 0 verified, 1 failure, 2 incomplete or error.`

func doctor(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	solver := fs.String("z3", defaultZ3(), "Z3 executable")
	cross := fs.String("cvc5", "", "optional CVC5 executable")
	jsonMode := fs.Bool("json", false, "emit JSON")
	fs.Parse(args)
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "doctor takes no packages")
		return 2
	}
	checks := map[string]string{"version": version, "target": runtime.GOOS + "/" + runtime.GOARCH}
	failed := false
	probe := func(key, path string, args ...string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
		first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		if err != nil {
			failed = true
			first = fmt.Sprintf("ERROR %v %s", err, first)
		}
		checks[key] = first
	}
	probe("go", "go", "version")
	probe("z3", *solver, "--version")
	if *cross != "" {
		probe("cvc5", *cross, "--version")
	}
	if !failed {
		checks["solver"] = checkSolvers(*solver, *cross)
		failed = checks["solver"] != "ok"
	}
	if *jsonMode {
		if err := json.NewEncoder(os.Stdout).Encode(checks); err != nil {
			return 2
		}
	} else {
		for _, k := range []string{"version", "target", "go", "z3", "cvc5", "solver"} {
			if s, ok := checks[k]; ok {
				fmt.Println(k, s)
			}
		}
	}
	if failed {
		return 2
	}
	return 0
}

func checkSolvers(solver, cross string) (message string) {
	defer func() {
		if p := recover(); p != nil {
			if why, ok := p.(unsupported); ok {
				message = "ERROR " + string(why)
				return
			}
			panic(p)
		}
	}()
	for _, want := range []string{"VERIFIED", "FAILED"} {
		v := engine{}
		x := v.bind(value{})
		v.witnesses = map[string]value{"x": x}
		fmt.Fprintf(&v.script, "(assert (= %s 42))\n", x.term)
		v.fail("true", fmt.Sprint(want == "FAILED"), "probe")
		status, why, witness := v.solve(solver, 5*time.Second)
		if status != want || want == "FAILED" && witness["x"] != "42" {
			return "ERROR unexpected solver response " + status + " " + why
		}
		v.cross(cross, 5*time.Second, status)
	}
	return "ok"
}

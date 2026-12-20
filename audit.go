package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"os"
	"os/exec"
	"time"

	"golang.org/x/tools/go/packages"
	"goproof/internal/audit"
)

func auditCLI(args []string) int {
	fs := flag.NewFlagSet("audit", flag.ExitOnError)
	entry := fs.String("entry", "", "context analysis root (fully qualified SSA function, defaults to executable init/main)")
	replay := fs.Bool("replay", false, "execute generated tests via go test in the selected packages")
	dir := fs.String("tests", "", "write regression tests to a separate directory")
	jsonMode := fs.Bool("json", false, "write JSON")
	cross := fs.String("cvc5", "", "cross-check safety queries with CVC5")
	solver := fs.String("z3", defaultZ3(), "Z3 binary")
	timeout := fs.Duration("timeout", 5*time.Second, "solver deadline per function")
	testTimeout := fs.Duration("test-timeout", time.Minute, "deadline per generated test")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"."}
	}
	for _, tool := range []string{*solver, *cross} {
		if tool != "" {
			if _, err := exec.LookPath(tool); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		}
	}
	pkgs, err := loadOverlay(patterns, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	report, err := analyzeFrom(pkgs, options{solver: *solver, cross: *cross, timeout: *timeout}, *entry)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if *replay || *dir != "" {
		if *dir == "" {
			tmp, err := os.MkdirTemp("", "goproof-tests-")
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			*dir = tmp
		}
		if err := report.Generate(*dir, *replay, *testTimeout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	if *jsonMode {
		if err = json.NewEncoder(os.Stdout).Encode(report); err != nil {
			return 2
		}
	} else {
		fmt.Printf("%d packages, %d functions, %d safety proofs, %d unresolved, %d findings\n", report.Packages, report.Functions, report.ScalarVerified, report.Unknown, len(report.Findings))
	}
	if !*jsonMode {
		for _, b := range report.Blockers[:min(5, len(report.Blockers))] {
			fmt.Printf("UNKNOWN %d functions blocked by %s via %v\n", b.Count, b.Reason, b.Example)
		}
		for _, inf := range report.Inferred {
			fmt.Printf("CONDITIONAL %s requires %v\n", inf.Function, inf.Requires)
		}
	}
	if c := report.Context; c != nil && !*jsonMode {
		fmt.Printf("roots %v, nil sites %v, %d contextual proofs, %d remaining unresolved\n", c.Roots, c.Counts, len(c.Discharged), c.Remaining)
		modeled := 0
		for _, count := range c.Modeled {
			modeled += count
		}
		fmt.Printf("%d modeled external sites, %d resolved dynamic sites, %d opaque sites\n", modeled, c.Resolved, c.Opaque)
		for _, row := range c.Coverage {
			fmt.Printf("  %s %d/%d contexts satisfy conditions", row.Function, row.Satisfied, row.Contexts)
			if len(row.Missing) > 0 {
				fmt.Printf(", unproved %v via %v", row.Missing, row.Path)
			}
			fmt.Println()
		}
		for _, site := range c.Sites {
			fmt.Printf("  %s %s %v\n", site.Status, site.Function, site.Path)
		}
	}
	code := 0
	for _, r := range report.Findings {
		if !*jsonMode {
			fmt.Printf("%s %s [%s] %s — %s\n", r.Status, r.Rule, r.Scope, r.Location, r.Reason)
			if r.SiteGuard != "" {
				fmt.Println("  guard for this site only", r.SiteGuard)
			}
			if len(r.Inputs) > 0 {
				fmt.Println(" ", r.Inputs)
			}
			if r.Witness != "" {
				fmt.Println(" ", r.Witness)
			}
			if r.Test != "" {
				fmt.Println(" ", r.Test)
			}
		}
		switch r.Status {
		case "UNKNOWN", "TIMEOUT":
			code = 2
		case "CONFIRMED", "CONFIRMED_SLICE", "FAILED", "CANDIDATE":
			if code == 0 {
				code = 1
			}
		}
	}
	return code
}

func analyze(pkgs []*packages.Package, o options) (audit.Report, error) {
	return analyzeFrom(pkgs, o, "")
}
func analyzeFrom(pkgs []*packages.Package, o options, entry string) (audit.Report, error) {
	o.mode = "audit"
	plan := o.prepare(pkgs)
	uses := map[string][]string{}
	report, err := audit.AnalyzeFrom(pkgs, safetyWithPlan(o.solver, o.cross, o.timeout, plan, uses), entry)
	report.SummaryUses = uses
	return report, err
}
func safetyCheck(solver, cross string, timeout time.Duration) audit.Safety {
	return safetyWithPlan(solver, cross, timeout, nil, nil)
}
func safetyWithPlan(solver, cross string, timeout time.Duration, plan *proofPlan, uses map[string][]string) audit.Safety {
	return func(p *packages.Package, f *ast.FuncDecl) (string, string, map[string]string) {
		always, _ := parser.ParseExpr("0 == 0")
		cs := []clause{{expr: always, text: "implicit safety"}}
		r := verifyMode(p, f, f.Name.Name, cs, solver, timeout, nil, cross, false, plan)
		if r.Status == "UNKNOWN" {
			for _, stmt := range f.Body.List {
				if len(descendingGuard(stmt)) > 0 {
					if inferred := verifyMode(p, f, f.Name.Name, cs, solver, timeout, nil, cross, true, plan); inferred.Status == "VERIFIED" {
						r = inferred
					}
					break
				}
			}
		}
		if uses != nil && len(r.Reused) != 0 {
			uses[qualified(p, f)] = r.Reused
		}
		return r.Status, r.Reason, r.Inputs
	}
}

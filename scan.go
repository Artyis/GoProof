package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Set only when packaging a self-contained release. A regular build never
// discovers executables in the target project or next to its own binary.
var portable string

func defaultZ3() string {
	if portable == "true" {
		if exe, err := os.Executable(); err == nil {
			name := "z3"
			if runtime.GOOS == "windows" {
				name += ".exe"
			}
			return filepath.Join(filepath.Dir(exe), "libexec", name)
		}
	}
	return "z3"
}

type finding struct {
	Baseline string `json:"baseline,omitempty"`
	result
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
}
type scanReport struct {
	Extended bool           `json:"extended,omitempty"`
	Baseline *comparison    `json:"baseline,omitempty"`
	Error    string         `json:"error,omitempty"`
	Schema   string         `json:"schema"`
	Version  string         `json:"version"`
	ExitCode int            `json:"exitCode"`
	Counts   map[string]int `json:"counts"`
	Checked  int            `json:"checked"`
	Skipped  int            `json:"skipped"`
	Results  []finding      `json:"results"`
}

func summarizeScan(rows []result, skipped int) scanReport {
	base := reportFor(rows)
	s := scanReport{Schema: "goproof.scan.v1", Version: version, ExitCode: base.ExitCode, Counts: base.Counts, Skipped: skipped}
	cwd, _ := os.Getwd()
	for _, r := range rows {
		f := finding{result: r}
		if loc := r.location; loc != nil {
			s.Checked++
			f.File, f.Line = loc.path, loc.line+1
			if rel, err := filepath.Rel(cwd, f.File); err == nil {
				f.File = rel
			}
		}
		f.File = filepath.ToSlash(f.File)
		s.Results = append(s.Results, f)
	}
	return s
}

func packageArgs(patterns []string) string {
	args := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if strings.ContainsAny(p, " \t\n;&|$`<>*?[]{}()!#~\\\"'") {
			p = "'" + strings.ReplaceAll(p, "'", "'\\''") + "'"
		}
		args = append(args, p)
	}
	return strings.Join(args, " ")
}

func (s scanReport) print(w io.Writer, patterns []string) {
	fmt.Fprintf(w, "GoProof %s | %d selected, %d skipped\n", version, s.Checked, s.Skipped)
	fmt.Fprintf(w, "VERIFIED %d   FAILED %d   PARTIAL %d   UNKNOWN %d\n", s.Counts["VERIFIED"], s.Counts["FAILED"], s.Counts["PARTIAL"], s.Counts["UNKNOWN"])
	if b := s.Baseline; b != nil {
		fmt.Fprintf(w, "Baseline (%s): %d new, %d known, %d absent. Exit %d.\n", b.Mode, b.New, b.Known, b.Absent, s.ExitCode)
		if b.New == 0 {
			return
		}
	}
	// Keep failures that need no zero-initialized receiver assumption first.
	var first string
	shown := 0
	for _, status := range []string{"FAILED", "receiver", "UNKNOWN", "PARTIAL", "VERIFIED"} {
		if status == "VERIFIED" && shown != 0 {
			break
		}
		for _, r := range s.Results {
			if s.Baseline != nil && r.Baseline != "new" {
				continue
			}
			group := r.Status
			if group == "FAILED" && r.Auto != nil && r.Auto.Scope == "http-entry-nil" {
				group = "receiver"
			}
			if group != status || shown >= 5 {
				continue
			}
			shown++
			fmt.Fprintf(w, "\n%s  %s", r.Status, r.Function)
			if r.File != "" {
				fmt.Fprintf(w, "  %s:%d", r.File, r.Line)
				if first == "" {
					first = r.Function
				}
			}
			if r.Auto != nil {
				fmt.Fprintf(w, "  [%s]", r.Auto.Scope)
				if r.Auto.Via != "" {
					fmt.Fprint(w, " via ", r.Auto.Via)
				}
			}
			fmt.Fprintln(w)
			if r.Reason != "" {
				reason := r.Reason
				if r.location != nil && strings.HasPrefix(reason, r.location.path+":") {
					reason = r.File + strings.TrimPrefix(reason, r.location.path)
				}
				fmt.Fprintln(w, " ", reason)
			}
			if r.Status == "FAILED" {
				r.excerpt(w)
			}
			if len(r.Inputs) > 0 {
				b, _ := json.Marshal(r.Inputs)
				fmt.Fprintln(w, "  inputs:", string(b))
			}
			if r.Auto != nil && len(r.Auto.Contracts) > 0 {
				fmt.Fprintln(w, "  //", r.Auto.Contracts[0])
			}
		}
	}
	extra := ""
	if s.Extended {
		extra = " -extended"
	}
	if shown < len(s.Results) && s.Baseline == nil {
		fmt.Fprintln(w, "\nAll results: goproof scan -json"+extra, packageArgs(patterns))
	}
	if first != "" {
		fmt.Fprintf(w, "Inspect: goproof verify -auto -http%s -func '%s' %s\n", extra, first, packageArgs(patterns))
	}
	if s.Checked == 0 && len(s.Results) > 0 && s.Results[0].Function != "environment" {
		fmt.Fprintln(w, "No functions checked. Run go list ./... and check the package selection.")
		if s.Skipped > 0 {
			fmt.Fprintln(w, "Add a // proof:ensures contract above a supported function. Example for an absolute value: // proof:ensures result >= 0")
		}
	}
	if s.Counts["FAILED"] > 0 {
		fmt.Fprintln(w, "Review the inputs and caller assumptions before treating a counterexample as a production bug.")
	}
	if s.Extended {
		fmt.Fprintln(w, "Extended safety checks include methods and non-scalar signatures. UNKNOWN is inconclusive.")
		return
	}
	fmt.Fprintln(w, "Scope: explicit contracts, scalar helpers and named HTTP handlers (query values up to 20 bytes).")
}

func scanCLI(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: goproof scan [flags] [packages...]\nChecks contracts, scalar helpers and HTTP handlers. Default: ./...")
		fs.PrintDefaults()
	}
	readPath := fs.String("baseline", "", "compare with a reviewed baseline, fail only on new FAILED findings or errors")
	writePath := fs.String("write-baseline", "", "record existing FAILED findings in a new file")
	sarifPath := fs.String("sarif", "", "create a new SARIF 2.1.0 report")
	generate := fs.Bool("generate-tests", false, "write regression tests for supported scalar counterexamples")
	extended := fs.Bool("extended", false, "also analyze methods and non-scalar signatures for safety")
	jsonMode := fs.Bool("json", false, "emit all results with file names and line numbers")
	z3 := fs.String("z3", defaultZ3(), "Z3 executable")
	jobs := fs.Int("j", min(4, runtime.GOMAXPROCS(0)), "parallel workers")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	emptyPath := false
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "baseline" || f.Name == "write-baseline" || f.Name == "sarif") && strings.TrimSpace(f.Value.String()) == "" {
			emptyPath = true
		}
	})
	if emptyPath {
		fmt.Fprintln(stderr, "output or baseline file path is required")
		return 2
	}
	if *readPath != "" && *writePath != "" {
		fmt.Fprintln(stderr, "-baseline and -write-baseline are mutually exclusive")
		return 2
	}
	if *generate && *writePath != "" {
		fmt.Fprintln(stderr, "record baseline separately from test generation")
		return 2
	}
	if *jobs < 1 {
		fmt.Fprintln(stderr, "-j must be positive")
		return 2
	}
	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	for _, p := range patterns {
		if strings.HasPrefix(p, "-") {
			fmt.Fprintln(stderr, "Place flags before package names: goproof scan -json ./...")
			return 2
		}
	}
	var problem string
	if _, err := exec.LookPath("go"); err != nil {
		problem = "Go not found. Install Go 1.26+ and run goproof doctor."
	} else if _, err := exec.LookPath(*z3); err != nil {
		problem = "Z3 not found. Keep libexec next to the portable binary or use -z3 /path/to/z3. Run goproof doctor."
	} else if check := checkSolvers(*z3, ""); check != "ok" {
		problem = "Z3 check failed. Run goproof doctor. " + check
	}
	var rows []result
	skipped := 0
	if problem != "" {
		rows = []result{{Function: "environment", Status: "UNKNOWN", Reason: problem}}
	} else {
		o := options{mode: "verify", solver: *z3, timeout: 5 * time.Second, jobs: *jobs, auto: true, extended: *extended, http: true, unroll: 16, skipped: &skipped}
		if terminal(stderr) && !*jsonMode {
			fmt.Fprintln(stderr, "Scanning", packageArgs(patterns), "…")
		}
		rows = o.scan(patterns)
	}
	s := summarizeScan(rows, skipped)
	s.Extended = *extended
	if *readPath != "" || *writePath != "" {
		selection := patterns
		if s.Extended {
			selection = append([]string{"-extended"}, patterns...)
		}
		if err := s.gate(selection, *readPath, *writePath); err != nil {
			s.Error = err.Error()
			s.ExitCode = 2
			fmt.Fprintln(stderr, "baseline:", err)
		}
	}
	if *generate && s.Error == "" && *writePath == "" {
		if err := s.generateTests(stderr); err != nil {
			s.Error = err.Error()
			s.ExitCode = 2
			fmt.Fprintln(stderr, err)
		}
	}
	if *sarifPath != "" {
		data, err := json.MarshalIndent(s.sarif(), "", "  ")
		if err == nil {
			err = createReport(*sarifPath, append(data, '\n'))
		}
		if err != nil {
			s.Error = err.Error()
			s.ExitCode = 2
			fmt.Fprintln(stderr, "sarif:", err)
		}
	}
	if *jsonMode {
		if json.NewEncoder(out).Encode(s) != nil {
			return 2
		}
	} else {
		s.print(out, patterns)
	}
	return s.ExitCode
}

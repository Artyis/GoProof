package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

//go:embed testdata/grid_test.go
var grid []byte

//go:embed testdata/replay_test.go
var replay []byte

type combinResult struct {
	verdict
	Line int
	Auto struct {
		Scope, Via string
		Contracts  []string `json:",omitempty"`
	}
	NativeCoverage string
	Replay         *[2]string `json:",omitempty"` // observed, exact
}
type combinReport struct {
	Module, Version  string
	Checked, Skipped int
	Counts           map[string]int
	Results          []combinResult
}

func checkCombin(bin, out string, p target) {
	root, err := os.MkdirTemp("", "combin-")
	must(err)
	defer os.RemoveAll(root)
	unpack(root, p)
	dir := filepath.Join(root, p.dir)
	var report combinReport
	must(json.Unmarshal(run(dir, bin, "scan", "-extended", "-json", "."), &report))
	report.Module = p.module + "/" + p.dir
	report.Version = p.version
	write := func(name string, b []byte) { must(os.WriteFile(filepath.Join(dir, name), b, 0600)) }
	write("grid_test.go", grid)
	fmt.Print(string(run(dir, "go", "test", "-count=1", "-run=^Test(Grid|SubForOverflow|GeneratorState)$", "-coverprofile=grid.out", ".")))
	coverage := map[int]string{}
	for _, line := range strings.Split(string(run(dir, "go", "tool", "cover", "-func=grid.out")), "\n") {
		cols := strings.Fields(line)
		if len(cols) != 3 {
			continue
		}
		_, s, ok := strings.Cut(cols[0], "combin.go:")
		if !ok {
			continue
		}
		n, e := strconv.Atoi(strings.TrimSuffix(s, ":"))
		must(e)
		coverage[n] = cols[2]
	}
	cases := map[string]map[string]string{}
	for i := range report.Results {
		r := &report.Results[i]
		r.Reason = strings.ReplaceAll(r.Reason, dir+string(filepath.Separator), "")
		r.NativeCoverage = coverage[r.Line]
		if r.Status == "FAILED" {
			cases[strings.TrimPrefix(r.Function, report.Module+".")] = r.Inputs
		}
	}
	data, err := json.Marshal(cases)
	must(err)
	write("cases.json", data)
	// Interpose a stop only for the second run, after measuring coverage
	// of the unmodified package. The original arithmetic bodies stay intact.
	b, err := os.ReadFile(filepath.Join(dir, p.file))
	must(err)
	code := string(b)
	for _, name := range []string{"Binomial", "NumPermutations", "Card", "factorial"} {
		code = strings.Replace(code, "func "+name+"(", "func original"+name+"(", 1)
	}
	code = strings.Replace(code, "stride *= dims[i]", "stride *= dims[i]\n replayStride = stride", 1)
	write(p.file, []byte(code))
	write("replay_test.go", replay)
	fmt.Print(string(run(dir, "go", "test", "-count=1", "-run=^TestReplay$", ".")))
	b, err = os.ReadFile(filepath.Join(dir, "replays.json"))
	must(err)
	var got map[string][2]string
	must(json.Unmarshal(b, &got))
	for i := range report.Results {
		r := &report.Results[i]
		if pair, ok := got[strings.TrimPrefix(r.Function, report.Module+".")]; ok {
			r.Replay = &pair
		}
	}
	must(report.validate(365))
	b, err = json.MarshalIndent(report, "", "  ")
	must(err)
	must(os.MkdirAll(filepath.Dir(out), 0755))
	must(os.WriteFile(out, append(b, '\n'), 0644))
	fmt.Println("Gonum:", report.Checked, "selected,", report.Skipped, "skipped,", report.Counts, len(got), "confirmed")
}

func (r combinReport) validate(stage int) error {
	if r.Module != "gonum.org/v1/gonum/stat/combin" || r.Version != "v0.16.0" || r.Checked != 30 || r.Skipped != 0 || len(r.Results) != 30 {
		return fmt.Errorf("changed corpus: %d checked, %d skipped", r.Checked, r.Skipped)
	}
	seen := map[int]bool{}
	byName := map[string]combinResult{}
	for _, x := range r.Results {
		if _, ok := byName[x.Function]; ok || !strings.HasPrefix(x.Function, r.Module+".") {
			return fmt.Errorf("invalid or duplicate function %q", x.Function)
		}
		byName[x.Function] = x
	}
	paths := 0
	counts := map[string]int{}
	for _, x := range r.Results {
		if seen[x.Line] || x.NativeCoverage == "" || x.NativeCoverage == "0.0%" {
			return fmt.Errorf("missing native coverage or duplicate: %s", x.Function)
		}
		seen[x.Line] = true
		counts[x.Status]++
		if x.Status != "FAILED" && (x.Replay != nil || x.Auto.Via != "" || len(x.Inputs) > 0) {
			return fmt.Errorf("unexpected witness %s", x.Function)
		}
		switch x.Status {
		case "FAILED":
			if len(x.Inputs) == 0 || x.Auto.Scope != "overflow-review" || x.Replay == nil || x.Replay[0] == x.Replay[1] || !strings.Contains(x.Reason, " overflow int") {
				return fmt.Errorf("unconfirmed %s", x.Function)
			}
			if x.Auto.Via != "" {
				callee := byName[x.Auto.Via]
				if callee.Status != "FAILED" || callee.Auto.Via != "" || callee.Reason != x.Reason || callee.Replay == nil || *callee.Replay != *x.Replay {
					return fmt.Errorf("invalid overflow path %s", x.Function)
				}
				paths++
			}
		case "VERIFIED":
			if x.Function != r.Module+".(sortInts).Len" || len(x.Auto.Contracts) != 1 || x.Auto.Contracts[0] != "proof:ensures result >= 0" {
				return fmt.Errorf("unexpected proof %s", x.Function)
			}
		case "UNKNOWN":
			if x.Reason == "" {
				return fmt.Errorf("missing reason %s", x.Function)
			}
		default:
			return fmt.Errorf("unexpected status %s", x.Status)
		}
	}
	wantPaths, failures := 6, 11
	if stage == 365 {
		wantPaths, failures = 12, 18
	} else if stage == 364 {
		wantPaths, failures = 8, 14
	}
	if paths != wantPaths || counts["VERIFIED"] != 1 || counts["FAILED"] != failures || counts["UNKNOWN"] != 29-failures {
		return fmt.Errorf("unexpected stage %d results %v, %d paths", stage, counts, paths)
	}
	for k, n := range counts {
		if n != r.Counts[k] {
			return fmt.Errorf("invalid count %s", k)
		}
	}
	return nil
}

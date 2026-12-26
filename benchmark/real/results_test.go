package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// Validate the frozen report without downloading or executing upstream code.
func TestPublishedResults030(t *testing.T) {
	b, err := os.ReadFile("results-v0.3.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []row
	if err := json.Unmarshal(b, &rows); err != nil {
		t.Fatal(err)
	}
	var proofs, failures, unknown, controls, runs, diffs int
	for _, r := range rows {
		runs += r.Go.Runs
		diffs += r.Go.Violations
		if r.Go.Runs <= 0 || r.Go.FirstGood == nil {
			t.Fatal("missing samples", r.Verify.Function)
		}
		switch r.Verify.Status {
		case "VERIFIED":
			proofs++
			if r.Go.Violations != 0 {
				t.Fatal("contradicted proof", r.Verify.Function)
			}
		case "FAILED":
			failures++
			if !r.Go.VerifyHit || r.Go.Violations == 0 {
				t.Fatal("unconfirmed witness", r.Verify.Function)
			}
		case "UNKNOWN":
			unknown++
		default:
			t.Fatal("missing verdict", r.Verify.Function)
		}
		switch r.Control.Status {
		case "FAILED":
			controls++
			if !r.Go.ControlHit {
				t.Fatal("unconfirmed control", r.Verify.Function)
			}
		case "UNKNOWN":
		default:
			t.Fatal("unexpected negative control", r.Control)
		}
	}
	if proofs != 19 || failures != 2 || unknown != 6 || controls != 21 || runs != 925607 || diffs != 12 {
		t.Fatal("report and documentation disagree", proofs, failures, unknown, controls, runs, diffs)
	}
}

// Compare like-for-like: neither input domains nor contract predicates can
// change when a regression report is regenerated.
func TestStage361Results(t *testing.T) { checkRealResults(t, "results-stage36.1.json") }
func TestStage362Results(t *testing.T) { checkRealResults(t, "results-stage36.2.json") }

func checkRealResults(t *testing.T, file string) {
	t.Helper()
	load := func(file string) []row {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var rows []row
		if err := json.Unmarshal(b, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before, after := load("results-v0.3.0.json"), load(file)
	if len(before) != len(after) {
		t.Fatal("changed corpus")
	}
	resolved, automatic := 0, 0
	for i, r := range after {
		b := before[i]
		if b.Module != r.Module || b.Version != r.Version || b.Source != r.Source || b.Verify.Function != r.Verify.Function || b.Requires != r.Requires || b.Ensures != r.Ensures || b.Go.Runs != r.Go.Runs || b.Go.Violations != r.Go.Violations || b.Go.MinusOne != r.Go.MinusOne {
			t.Fatalf("changed case %d: %s", i, r.Source)
		}
		if b.Verify.Status == "UNKNOWN" {
			resolved++
		} else if b.Verify.Status != r.Verify.Status {
			t.Fatal("changed prior result", r.Verify)
		}
		if r.Go.Violations == 0 {
			if r.Verify.Status != "VERIFIED" {
				t.Fatal(r.Verify)
			}
		} else if r.Verify.Status != "FAILED" || !r.Go.VerifyHit {
			t.Fatal(r.Verify)
		}
		if r.Control.Status != "FAILED" || !r.Go.ControlHit {
			t.Fatal(r.Control)
		}
		if b.Automatic != nil {
			automatic++
			v, d := r.Automatic, r.Go.AutomaticReplay
			if v == nil || v.Function != r.Verify.Function || v.Status != "FAILED" || !strings.Contains(v.Reason, " overflow ") || d == nil || d.Got == d.Want || !slices.Equal(d.Args, inputs(v.Function[strings.LastIndexByte(v.Function, '.')+1:], *v)) {
				t.Fatal("missing automatic witness", r.Source)
			}
		}
	}
	if resolved != 6 || automatic != 2 {
		t.Fatal(resolved, automatic)
	}
}

func TestStage363Results(t *testing.T) {
	b, err := os.ReadFile("results-stage36.3.json")
	if err != nil {
		t.Fatal(err)
	}
	var report combinReport
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatal(err)
	}
	if err := report.validate(363); err != nil {
		t.Fatal(err)
	}
	for i, x := range report.Results {
		if x.Auto.Via != "" {
			report.Results[i].Auto.Via = x.Function
			if report.validate(363) == nil {
				t.Fatal("accepted circular witness")
			}
			return
		}
	}
	t.Fatal("no forwarded witness")
}

func TestStage364Results(t *testing.T) {
	read := func(file string, stage int) combinReport {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var r combinReport
		if err = json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		if err = r.validate(stage); err != nil {
			t.Fatal(err)
		}
		return r
	}
	old := read("results-stage36.3.json", 363)
	next := read("results-stage36.4.json", 364)
	for i, x := range next.Results {
		prev := old.Results[i]
		if x.Function != prev.Function || x.Line != prev.Line {
			t.Fatal(x.Function)
		}
		switch strings.TrimPrefix(x.Function, next.Module+".") {
		case "IndexToCombination", "IndexToPermutation", "SubFor":
			if prev.Status != "UNKNOWN" || x.Status != "FAILED" || x.Inputs["idx"] != "0" {
				t.Fatal(x)
			}
			if x.Line == 387 && (x.Auto.Via != "" || *x.Replay != [2]string{"-2", "18446744073709551614"}) {
				t.Fatal(x)
			}
		default:
			if x.Status != prev.Status || x.Auto.Via != prev.Auto.Via {
				t.Fatal(x)
			}
		}
	}
}

func TestStage365Results(t *testing.T) {
	var old, next combinReport
	for stage, r := range map[int]*combinReport{364: &old, 365: &next} {
		file := "results-stage36.4.json"
		if stage == 365 {
			file = "results-stage36.5.json"
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(b, r); err != nil {
			t.Fatal(err)
		}
		if err = r.validate(stage); err != nil {
			t.Fatal(err)
		}
	}
	added := map[string]string{"CombinationIndex": "Binomial", "PermutationIndex": "factorial", "equalPermutationIndex": "factorial", "indexToEqualPermutation": "factorial"}
	for i, x := range next.Results {
		prev := old.Results[i]
		if x.Function != prev.Function || x.Line != prev.Line {
			t.Fatal(x.Function)
		}
		if via, ok := added[strings.TrimPrefix(x.Function, next.Module+".")]; ok {
			if prev.Status != "UNKNOWN" || x.Status != "FAILED" || x.Auto.Via != next.Module+"."+via {
				t.Fatal(x)
			}
		} else if x.Status != prev.Status || x.Auto.Via != prev.Auto.Via {
			t.Fatal(x)
		}
	}
}

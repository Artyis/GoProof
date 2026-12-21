package main

import (
	"encoding/json"
	"os"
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

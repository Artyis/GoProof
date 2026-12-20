package main

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"testing"
)

func TestFrozenCorpus(t *testing.T) {
	tasks, src, oracle := generate()
	sizes := map[string]int{}
	ids := map[string]bool{}
	h := sha256.New()
	h.Write(src)
	h.Write(oracle)
	valid := 0
	for _, c := range tasks {
		if ids[c.Name] {
			t.Fatal("duplicate id", c.Name)
		}
		ids[c.Name] = true
		sizes[c.Category]++
		if c.Want == "VERIFIED" {
			valid++
		} else if c.Want != "FAILED" {
			t.Fatal(c)
		}
		fmt.Fprintln(h, c)
	}
	if valid != 250 || !maps.Equal(sizes, map[string]int{"arithmetic": 100, "pointers": 75, "arrays": 75, "business": 75, "concurrency": 50, "calls": 50, "stdlib": 50, "combined": 25}) {
		t.Fatal(valid, sizes)
	}
	if digest := fmt.Sprintf("%x", h.Sum(nil)); digest != "d05960d1818079ef16766e7d60d66b56a7b404befa5fd18a436ae8dc6b7229e7" {
		t.Fatalf("benchmark v1 changed: %s", digest)
	}
}

func TestScoring(t *testing.T) {
	cases := []task{{"Broken", "calls", "FAILED"}, {"Safe", "calls", "VERIFIED"}}
	failures := map[string][]int{"Broken": {1}}
	bad := result{Function: "bench.Broken", Status: "FAILED", Inputs: map[string]string{"x": "1"}}
	good := result{Function: "bench.Safe", Status: "VERIFIED"}
	check := func(rows []result, want counts) {
		t.Helper()
		r, err := score(cases, failures, rows)
		if err != nil || r.Totals != want || *r.Categories["calls"] != want {
			t.Fatal(err, r)
		}
	}
	check([]result{good, bad}, counts{Detected: 1, CorrectProofs: 1})
	bad.Inputs["x"] = "2"
	check([]result{good, bad}, counts{BadWitness: 1, CorrectProofs: 1})
	bad.Status, good.Status = "VERIFIED", "FAILED"
	check([]result{bad, good}, counts{FalseVerified: 1, FalseFailed: 1})
	bad.Status, good.Status = "UNKNOWN", "UNKNOWN"
	check([]result{bad, good}, counts{UnknownValid: 1, UnknownInvalid: 1})
	for _, rows := range [][]result{{bad}, {good, good}, {good, {Function: "bench.Invalid", Status: "VERIFIED"}}} {
		if _, err := score(cases, failures, rows); err == nil {
			t.Fatal("incomplete or duplicate results accepted")
		}
	}
}

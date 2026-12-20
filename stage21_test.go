package main

import (
	"strings"
	"testing"
	"time"

	cases "goproof/testdata/verify21"
)

// The oracle invokes the compiled fixtures, independent of the AST/SMT model.
func TestVerify21Runtime(t *testing.T) {
	x := cases.Count(3)
	if got := cases.Alias(&x, (*int)(&x)); got != 7 {
		t.Fatalf("alias: %d", got)
	}
	if cases.Capture() != 0 || cases.CaptureRange() != 0 || cases.LocalCapture() != 0 || cases.OuterCapture() != 6 {
		t.Fatal("unexpected closure capture")
	}
	if !cases.GenericPtr() || !cases.GenericAssert() || !cases.GenericNew() || !cases.GenericSlice() || !cases.GenericValue() || !cases.SameType() || cases.DistinctType() {
		t.Fatal("unexpected generic type identity")
	}
	if cases.Minimum(1, 0) >= 1 || cases.WrongIndex([2]int8{0, 1}, 0) == 0 {
		t.Fatal("negative controls no longer violate contracts")
	}
	for i := -128; i <= 127; i++ {
		for j := -128; j <= 127; j++ {
			x, y := int8(i), int8(j)
			if cases.Short(x, y) != (j != 0 && i > 0) {
				t.Fatalf("Short(%d,%d)", i, j)
			}
			if j == 0 || i == -128 && j == -1 {
				continue
			}
			q, r := cases.DivRem(x, y)
			// Evaluate the specification in wider integers, without Go int8 wrap.
			if int(q)*j+int(r) != i || r != 0 && (r < 0) != (i < 0) || int(r) <= min(j, -j) || int(r) >= max(j, -j) {
				t.Fatalf("DivRem(%d,%d) = %d,%d", i, j, q, r)
			}
		}
	}
}

func TestVerify21Statuses(t *testing.T) {
	want := map[string]string{
		"Alias": "FAILED", "Capture": "UNKNOWN", "CaptureRange": "UNKNOWN", "LocalCapture": "UNKNOWN",
		"GenericPtr": "FAILED", "GenericAssert": "FAILED", "GenericNew": "FAILED", "GenericSlice": "FAILED", "GenericValue": "FAILED",
		"DistinctType": "VERIFIED", "SameType": "VERIFIED", "OuterCapture": "VERIFIED", "DivRem": "VERIFIED", "Short": "VERIFIED",
		"Minimum": "FAILED", "WrongIndex": "FAILED",
	}
	for _, r := range scan([]string{"./testdata/verify21"}, testSolver(t), 5*time.Second) {
		name := strings.TrimPrefix(r.Function, "goproof/testdata/verify21.")
		if want[name] != r.Status || r.Status == "UNKNOWN" && !strings.Contains(r.Reason, "defer captures") {
			t.Errorf("%s: want %s, got %s %s", name, want[name], r.Status, r.Reason)
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("missing results: %v", want)
	}
}

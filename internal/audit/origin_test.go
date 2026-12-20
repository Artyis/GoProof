package audit

import (
	"golang.org/x/tools/go/ssa"
	"testing"
)

func TestTypedNilFormat(t *testing.T) {
	var c *ssa.Const
	if safeFormat(c, nil, nil, nil) {
		t.Fatal("typed nil is not a format string")
	}
}

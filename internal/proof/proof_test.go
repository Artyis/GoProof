package proof

import (
	"math/big"
	"testing"
)

func TestKernel(t *testing.T) {
	row := func(a, b int64) Row { return Row{big.NewInt(a), big.NewInt(b)} }
	// 2*x <= 6 implies x <= 3 at scale 2.
	p := Problem{1, []Row{row(2, -6)}, []Row{row(1, -3)}}
	valid := Certificate{1, "key", []string{"2"}, [][]string{{"2", "1"}}}
	if err := Check(p, "key", valid); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][]string{{}, {"0", "0"}, {"-2", "-1"}, {"1", "-1"}, {"2", "0"}, {"1", "1"}, {"2", "abc"}} {
		c := valid
		c.Steps = [][]string{step}
		if Check(p, "key", c) == nil {
			t.Fatal("accepted", step)
		}
	}
	p.Goals[0] = row(1, -2)
	if Check(p, "key", valid) == nil {
		t.Fatal("accepted stronger conclusion")
	}
	p.Goals[0] = row(1, -3)
	valid.Witness = []string{"4"}
	if Check(p, "key", valid) == nil {
		t.Fatal("accepted infeasible witness")
	}
}

func TestGeneratedBounds(t *testing.T) {
	for limit := int64(-16); limit <= 16; limit++ {
		for factor := int64(1); factor <= 8; factor++ {
			p := Problem{1, []Row{{big.NewInt(factor), big.NewInt(-limit * factor)}}, []Row{{big.NewInt(1), big.NewInt(-limit)}}}
			c := Certificate{1, "generated", []string{big.NewInt(limit).String()}, [][]string{{big.NewInt(factor).String(), "1"}}}
			if err := Check(p, "generated", c); err != nil {
				t.Fatal(err)
			}
			// The boundary witness itself contradicts this stronger goal.
			p.Goals[0][1] = big.NewInt(1 - limit)
			if Check(p, "generated", c) == nil {
				t.Fatalf("accepted x <= %d for x=%d", limit-1, limit)
			}
		}
	}
}

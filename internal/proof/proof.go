// Package proof checks linear implication certificates with exact integer
// arithmetic. It does not import the frontend or invoke a solver.
package proof

import (
	"fmt"
	"math/big"
)

// A row denotes A*x + c <= 0. The final coefficient is c.
type Row []*big.Int
type Problem struct {
	Variables   int
	Assumptions []Row
	Goals       []Row
}
type Certificate struct {
	Version int      `json:"version"`
	Digest  string   `json:"digest"`
	Witness []string `json:"witness"`
	// Each row contains a positive scale followed by nonnegative multipliers.
	Steps [][]string `json:"steps"`
}

func number(s string) (*big.Int, error) {
	if len(s) > 4096 {
		return nil, fmt.Errorf("coefficient too large")
	}
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		return nil, fmt.Errorf("invalid coefficient")
	}
	return n, nil
}

func Check(p Problem, digest string, c Certificate) error {
	if c.Version != 1 || c.Digest != digest {
		return fmt.Errorf("certificate does not match obligation")
	}
	if len(c.Witness) != p.Variables || len(c.Steps) != len(p.Goals) || len(p.Goals) == 0 {
		return fmt.Errorf("incomplete certificate")
	}
	x := make(Row, p.Variables)
	for i, s := range c.Witness {
		n, err := number(s)
		if err != nil {
			return err
		}
		x[i] = n
	}
	for _, a := range p.Assumptions {
		if len(a) != len(x)+1 {
			return fmt.Errorf("bad assumption dimension")
		}
		total := new(big.Int).Set(a[len(x)])
		for j, v := range x {
			total.Add(total, new(big.Int).Mul(a[j], v))
		}
		if total.Sign() > 0 {
			return fmt.Errorf("witness violates assumptions")
		}
	}
	for i, g := range p.Goals {
		step := c.Steps[i]
		if len(g) != len(x)+1 || len(step) != len(p.Assumptions)+1 {
			return fmt.Errorf("bad dimension at step %d", i)
		}
		scale, err := number(step[0])
		if err != nil || scale.Sign() <= 0 {
			return fmt.Errorf("invalid scale")
		}
		// Sum(weights * assumptions) - scale * goal must be a nonnegative constant.
		delta := make(Row, len(g))
		for j, b := range g {
			delta[j] = new(big.Int).Mul(b, new(big.Int).Neg(scale))
		}
		for k, a := range p.Assumptions {
			weight, err := number(step[k+1])
			if err != nil || weight.Sign() < 0 {
				return fmt.Errorf("invalid multiplier")
			}
			for j, b := range a {
				delta[j].Add(delta[j], new(big.Int).Mul(weight, b))
			}
		}
		for _, d := range delta[:len(x)] {
			if d.Sign() != 0 {
				return fmt.Errorf("coefficient mismatch at step %d", i)
			}
		}
		if delta[len(x)].Sign() < 0 {
			return fmt.Errorf("insufficient bound at step %d", i)
		}
	}
	return nil
}

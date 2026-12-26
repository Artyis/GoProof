package combin

import (
	"math"
	"math/big"
	"slices"
	"testing"
)

// Small valid inputs only. These observations cannot establish a proof.
func TestGrid(t *testing.T) {
	for n := 0; n <= 6; n++ {
		for k := 0; k <= n; k++ {
			b := int(new(big.Int).Binomial(int64(n), int64(k)).Int64())
			p := int(new(big.Int).MulRange(int64(n-k+1), int64(n)).Int64())
			c := Combinations(n, k)
			ps := Permutations(n, k)
			g := NewCombinationGenerator(n, k)
			h := NewPermutationGenerator(n, k)
			x, y := GeneralizedBinomial(float64(n), float64(k)), LogGeneralizedBinomial(float64(n), float64(k))
			if len(c) != b || len(ps) != p || !(math.Abs(x-float64(b)) < 1e-9 && math.Abs(y-math.Log(float64(b))) < 1e-9) {
				t.Fatal(n, k, x, y)
			}
			for i, row := range c {
				if !g.Next() || !slices.Equal(row, g.Combination(nil)) || CombinationIndex(row, n, k) != i || !slices.Equal(row, IndexToCombination(nil, i, n, k)) {
					t.Fatal(n, k, i, row)
				}
			}
			for i, row := range ps {
				if !h.Next() || !slices.Equal(row, h.Permutation(nil)) || PermutationIndex(row, n, k) != i {
					t.Fatal(n, k, i, row)
				}
			}
			if g.Next() || h.Next() {
				t.Fatal(n, k)
			}
		}
	}
	for a := 1; a <= 4; a++ {
		for b := 1; b <= 4; b++ {
			dims := []int{a, b}
			rows := Cartesian(dims)
			g := NewCartesianGenerator(dims)
			if len(rows) != a*b {
				t.Fatal(dims)
			}
			for i, row := range rows {
				if !g.Next() || !slices.Equal(row, g.Product(nil)) || !slices.Equal(row, []int{i / b, i % b}) || IdxFor(row, dims) != i {
					t.Fatal(dims, i, row)
				}
			}
			if g.Next() {
				t.Fatal(dims)
			}
		}
	}
	for n := 0; n <= 10; n++ {
		s := sortInts{data: make([]int, n), idx: make([]int, n)}
		if s.Len() != n {
			t.Fatal(n)
		}
	}
}

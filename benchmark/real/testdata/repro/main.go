// Standalone public API replay. No GoProof, SMT solver or injected contracts.
package main

import (
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/shopspring/decimal"
	"gonum.org/v1/gonum/stat/combin"
)

func main() {
	if strconv.IntSize != 64 {
		panic("64-bit int required")
	}
	got := decimal.New(1, math.MinInt32).IsInteger()
	adjacent := decimal.New(1, math.MinInt32+1).IsInteger()
	fmt.Printf("IsInteger(1e-2147483648) = %t, want false (adjacent exponent: %t)\n", got, adjacent)
	if !got || adjacent {
		panic("decimal result changed")
	}
	count := 0
	for n := 3037000495; n <= 3037000510; n++ {
		got := combin.Binomial(n, 2)
		want := new(big.Int).Binomial(int64(n), 2)
		if !want.IsInt64() {
			panic("reference outside int64")
		}
		if int64(got) != want.Int64() {
			if count == 0 {
				fmt.Printf("Binomial(%d, 2) = %d, want %s\n", n, got, want)
			}
			count++
		}
	}
	fmt.Printf("Binomial differences: %d/16\n", count)
	if count != 10 {
		panic("Gonum results changed")
	}
}

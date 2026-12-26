package combin

import (
	"encoding/json"
	"math/big"
	"os"
	"strconv"
	"testing"
)

// Stop after the actual first call. In particular, do not attempt to
// allocate a matrix with billions of rows after its size overflowed.
var replayStride int

type stop struct {
	fn  string
	got int
}

var factorialArg, binN, binK int

func factorial(a int) int          { factorialArg = a; panic(stop{"factorial", originalfactorial(a)}) }
func Binomial(n, k int) int        { binN, binK = n, k; panic(stop{"Binomial", originalBinomial(n, k)}) }
func NumPermutations(n, k int) int { panic(stop{"NumPermutations", originalNumPermutations(n, k)}) }
func Card(d []int) int             { panic(stop{"Card", originalCard(d)}) }
func through(t *testing.T, via string, call func()) (got int) {
	defer func() {
		s, ok := recover().(stop)
		if !ok || s.fn != via {
			t.Fatal("did not reach", via)
		}
		got = s.got
	}()
	call()
	t.Fatal("missing stop")
	return
}
func TestReplay(t *testing.T) {
	raw, err := os.ReadFile("cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]map[string]string
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	results := map[string][2]string{}
	for name, m := range cases {
		get := func(key string) int {
			n, e := strconv.Atoi(m[key])
			if e != nil {
				t.Fatal(name, key, e)
			}
			return n
		}
		pair := func(key string) []int {
			if get("len("+key+")") != 2 || get("cap("+key+")") != 2 || m["nil("+key+")"] != "false" {
				t.Fatal(name, key)
			}
			return []int{get(key + "[0]"), get(key + "[1]")}
		}
		var got int
		var exact *big.Int
		switch name {
		case "factorial":
			a := get("a")
			if a < 21 || a > 32 {
				t.Fatal(a)
			}
			got = originalfactorial(a)
			exact = new(big.Int).MulRange(1, int64(a))
		case "equalPermutationIndex", "indexToEqualPermutation", "PermutationIndex":
			key := "perm"
			if name == "indexToEqualPermutation" {
				key = "dst"
			}
			n := get("len(" + key + ")")
			if n < 22 || n > 65 || get("cap("+key+")") != n || m["nil("+key+")"] != "false" {
				t.Fatal(m)
			}
			data := make([]int, n)
			for i := range data {
				data[i] = get(key + "[" + strconv.Itoa(i) + "]")
				if data[i] != i {
					t.Fatal(m)
				}
			}
			got = through(t, "factorial", func() {
				switch name {
				case "PermutationIndex":
					if get("n") != n || get("k") != n {
						t.Fatal(m)
					}
					PermutationIndex(data, n, n)
				case "equalPermutationIndex":
					equalPermutationIndex(data)
				default:
					if get("idx") != 0 {
						t.Fatal(m)
					}
					indexToEqualPermutation(data, 0)
				}
			})
			if factorialArg != n-1 {
				t.Fatal(factorialArg, n)
			}
			exact = new(big.Int).MulRange(1, int64(factorialArg))
		case "SubFor":
			if m["nil(sub)"] != "true" || get("len(sub)") != 0 || get("cap(sub)") != 0 || get("idx") != 0 || get("len(dims)") != 3 || get("cap(dims)") != 3 || m["nil(dims)"] != "false" {
				t.Fatal(m)
			}
			d := []int{get("dims[0]"), get("dims[1]"), get("dims[2]")}
			if d[0] != 1 || d[1] != int(^uint(0)>>1) || d[2] != 2 {
				t.Fatal(d)
			}
			checkSubFor(t, d)
			got = replayStride
			exact = new(big.Int).Mul(big.NewInt(int64(d[1])), big.NewInt(int64(d[2])))
		case "IdxFor":
			s, d := pair("sub"), pair("dims")
			for i, v := range s {
				if v < 0 || v >= d[i] {
					t.Fatal(s, d)
				}
			}
			got = IdxFor(s, d)
			exact = new(big.Int).Mul(big.NewInt(int64(s[0])), big.NewInt(int64(d[1])))
			exact.Add(exact, big.NewInt(int64(s[1])))
		case "Card", "Cartesian", "NewCartesianGenerator":
			key := "lens"
			if name == "Card" {
				key = "dims"
			}
			d := pair(key)
			if d[0] < 1 || d[1] < 1 {
				t.Fatal(d)
			}
			exact = new(big.Int).Mul(big.NewInt(int64(d[0])), big.NewInt(int64(d[1])))
			switch name {
			case "Card":
				got = originalCard(d)
			case "Cartesian":
				got = through(t, "Card", func() { Cartesian(d) })
			case "NewCartesianGenerator":
				got = through(t, "Card", func() { NewCartesianGenerator(d) })
			}
		default:
			if name == "IndexToCombination" || name == "IndexToPermutation" {
				if get("idx") != 0 || m["nil(dst)"] != "true" || get("len(dst)") != 0 || get("cap(dst)") != 0 {
					t.Fatal(m)
				}
			}
			n, k := get("n"), get("k")
			if k < 0 || k > 16 || k > n || n > 1<<32 {
				t.Fatal(name, n, k)
			}
			switch name {
			case "Binomial", "CombinationIndex", "Combinations", "NewCombinationGenerator", "IndexToCombination":
				exact = new(big.Int).Binomial(int64(n), int64(k))
				switch name {
				case "Binomial":
					got = originalBinomial(n, k)
				case "CombinationIndex":
					comb := pair("comb")
					if k != 2 || comb[0] != n-2 || comb[1] != n-1 {
						t.Fatal(m)
					}
					got = through(t, "Binomial", func() { CombinationIndex(comb, n, k) })
					if binN != n || binK != k {
						t.Fatal(binN, binK)
					}
				case "Combinations":
					got = through(t, "Binomial", func() { Combinations(n, k) })
				case "IndexToCombination":
					got = through(t, "Binomial", func() { IndexToCombination(nil, 0, n, k) })
				case "NewCombinationGenerator":
					got = through(t, "Binomial", func() { NewCombinationGenerator(n, k) })
				}
			case "NumPermutations", "Permutations", "NewPermutationGenerator", "IndexToPermutation":
				exact = new(big.Int).MulRange(int64(n-k+1), int64(n))
				switch name {
				case "NumPermutations":
					got = originalNumPermutations(n, k)
				case "Permutations":
					got = through(t, "NumPermutations", func() { Permutations(n, k) })
				case "IndexToPermutation":
					got = through(t, "NumPermutations", func() { IndexToPermutation(nil, 0, n, k) })
				case "NewPermutationGenerator":
					got = through(t, "NumPermutations", func() { NewPermutationGenerator(n, k) })
				}
			default:
				t.Fatal("unexpected failure", name)
			}
		}
		if exact.Cmp(big.NewInt(int64(got))) == 0 {
			t.Fatal("not confirmed", name, got)
		}
		results[name] = [2]string{strconv.Itoa(got), exact.String()}
	}
	data, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("replays.json", data, 0600); err != nil {
		t.Fatal(err)
	}
}

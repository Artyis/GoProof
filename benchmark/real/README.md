[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [v0.3.0 JSON](results-v0.3.0.json) · [36.1 JSON](results-stage36.1.json) · [36.2 JSON](results-stage36.2.json) · [Gonum 36.3 JSON](results-stage36.3.json) · [Gonum 36.4 JSON](results-stage36.4.json) · [Gonum 36.5 JSON](results-stage36.5.json)

# GoProof on six Go libraries

**Same 27 contracts, same six libraries. UNKNOWN fell from 6 to 0.** Five previously inconclusive cases are now proved. One now reproduces a historical bug. Only selected functions and input domains were checked.

| Project | VERIFIED | FAILED | UNKNOWN | Native checks |
|---|---:|---:|---:|---:|
| [shopspring/decimal](https://github.com/shopspring/decimal/blob/v1.4.0/decimal.go#L1269-L1293) v1.4.0 | 0 | 1 | 0 | 133121 |
| [Gonum](https://github.com/gonum/gonum/blob/v0.16.0/stat/combin/combin.go#L18-L45) v0.16.0 | 3 | 1 | 0 | 419 |
| [go-humanize](https://github.com/dustin/go-humanize/commit/40bf541cde2525d6f62c860877790fbe918b67e1) d52b465 → 40bf541 | 1 | 1 | 0 | 4 |
| [go-imath](https://github.com/adam-lavrik/go-imath/tree/265a42a96f0b) 265a42a | 12 | 0 | 0 | 786432 |
| [readline](https://github.com/chzyer/readline/tree/v1.5.1) v1.5.1 | 3 | 0 | 0 | 4351 |
| [blackfriday](https://github.com/russross/blackfriday/tree/v2.0.1) v2.0.1 | 5 | 0 | 0 | 1280 |
| **27** | **24** | **3** | **0** | **925607** |

## Replay the two numerical cases

From the repository root with 64-bit Go 1.26+. The [standalone program](testdata/repro/main.go) calls public APIs directly. No solver required. It exits successfully when both observations match the pinned versions.

```sh
(cd benchmark/real/testdata/repro && GOWORK=off go run -mod=readonly .)
```

### decimal.New(1, math.MinInt32).IsInteger()

```text
IsInteger(1e-2147483648) = true, want false (adjacent exponent: false)
```

On the unchanged source, `verify -auto` found `abs(-2147483648)` returning a negative int32. GoProof checked the helper. A separate native call confirmed the public consequence. The loop in `IsInteger` skips all iterations, so a nonzero fraction is classified as an integer. The adjacent exponent returns false.

### combin.Binomial

```text
Automatic: Binomial(4294967294, 2) = -10737418237, want 9223372026117357571
Binomial(3037000501, 2) = -4611686016836150558, want 4611686020018625250
Binomial differences: 10/16
```

On the original unannotated package, both `scan` and `verify -auto` found the first input above. The product overflows before division by two, although the exact answer fits in int64. The original contract checks a separate 16-input range. Gonum documents that it does not check overflow. We compare the actual automatic witness against `math/big.Int.Binomial` outside the grid.

For multiplication in loops, an extra search tries at most two iterations and integer arguments with magnitudes below 2^(bit width/2). It can report only a concrete overflow as the first failing check on that path. Otherwise normal verification continues. The search cannot establish VERIFIED.

### Gonum factorial · 36.2

With default settings, if a product loop reaches the unrolling limit, GoProof searches up to 32 iterations with integer inputs in [−32, 32]. This search can find an overflow, never prove safety. On the original Gonum v0.16.0 code without contracts, it found `a=29`. The harness replays that input and checks the boundary against `math/big` on amd64. `20!` fits in int64. `21!` returns −4249290049419214848 instead of 51090942171709440000. This is a representation limit. The replay is separate from the 27 JSON cases. On `stat/combin`, `goproof scan .` checked 3 functions and skipped 27.

### Gonum stat/combin · 36.3

On Linux amd64 with Gonum v0.16.0, `scan .` selected 3 of 30 functions. With no manual contracts, `scan -extended .` selected all 30. Among the 27 additions, eight reached an overflow, one proved `result >= 0` for `sortInts.Len`, and 18 remained `UNKNOWN`.

The 11 `FAILED` results cover five overflow sites and six direct callers. The two new sites are `Card([MaxInt, 2])` returning −2 and `IdxFor([MaxInt−1, 1], [MaxInt, 2])` returning −3. Both exact results exceed MaxInt. Counting each caller as a separate defect would overstate the impact.

[Small inputs](testdata/grid_test.go) exercised 83.9% of statements in the original package. [Witness replay](testdata/replay_test.go) compares arithmetic with `math/big` and stops callers immediately after size calculation, before allocation. The two-element slice search can only produce counterexamples. Expect exit code 2 with `UNKNOWN`.

### Gonum stat/combin · 36.4

On the same Gonum v0.16.0 (Linux amd64), three of the previous 18 unknowns produced reproducible failures. Across 30 functions we got **1 VERIFIED, 14 FAILED, 15 UNKNOWN**. All 14 witnesses replayed, covering six overflow sites and eight caller paths. The two new paths reach `Binomial` from `IndexToCombination` and `NumPermutations` from `IndexToPermutation`.

`combin.SubFor(nil, 0, []int{1, math.MaxInt, 2})` panics on integer division by zero in the original package. The dimensions are positive and the index is zero. On 64-bit Go the product 18446744073709551614 wraps to −2. Dividing by MaxInt then sets the stride to zero. The [native test](testdata/grid_test.go) checks the panic. A second run records the intermediate stride and compares it with `math/big`.

Native tests exercised 84.7% of statements, including writes to preallocated buffers. Checking a prefix through the first loop can expose an overflow. A proof requires the full function. Open cases include potentially overlapping inputs, generator state, external calls and analysis limits.

### Gonum stat/combin · 36.5

On Gonum v0.16.0 (Linux amd64), **11 of the previous 15 UNKNOWN remain** without manual contracts. The 30 functions yielded 1 VERIFIED, 18 FAILED and 11 UNKNOWN. The only proof is still nonnegative length in `sortInts.Len`. All 18 replays matched an overflow against `math/big`, covering six sites and 12 caller paths.

* `CombinationIndex([]int{4294967292, 4294967293}, 4294967294, 2)` passes sorting and uniqueness checks and calls `Binomial(4294967294, 2)`.
* For the identity permutation [0,…,29], `PermutationIndex` and `equalPermutationIndex` evaluate `factorial(29)`. So does `indexToEqualPermutation` with a 30-element buffer and index 0. The replay checks intermediate arithmetic. The final index can still be correct.

GoProof follows a concrete SSA path to the exact callee and arguments. Search limits are 64 elements, two calls and 4,096 instructions per function. This search cannot produce VERIFIED. Symbolic checks model `sort.IntsAreSorted` up to 16 elements and account for overlapping `[]int` inputs. Witnesses requiring a shared memory layout remain UNKNOWN.

A [separate test](testdata/grid_test.go) constructs `NewCartesianGenerator([]int{1,1,1})`, calls `Next()`, then changes the last two elements of the original slice to MaxInt and 2. Calling `Product(nil)` divides by zero. A detached copy avoids the panic. The automatic scan cannot yet reconstruct this sequence, so `Product` remains UNKNOWN. Other limits include method preconditions, loop branches, `math.Exp` and `math.Lgamma`. Native statement coverage was 84.7%.

### humanize.Ordinal(-1)

For x ∈ {−1, 1}, GoProof now models `strconv.Itoa` and the literal suffix. It reports FAILED at −1 before the fix (`-1th`) and VERIFIED after (`-1st`). The four remaining cases are MinSlice and MaxSlice on two-element i8 and u8 slices. Passing a slice with `xs...` now preserves the backing storage and offset.

## Full experiment

Build from this checkout. The v0.3.0 binaries predate these changes.

0.3.1-dev · Linux amd64 · Go 1.27.3 · Z3 5.5.0 · cvc5 1.1.2 · 5 s

The harness downloads pinned modules, checks their sums, runs automatic checks on abs, Binomial and factorial, then inserts [reviewable contracts](projects.go) into temporary copies. It checks each predicate and its negation separately, restores the original sources and executes native checks. Use an isolated environment because this runs third-party Go code.

```sh
go build -o .goproof/goproof .
.goproof/goproof doctor
go run ./benchmark -bin .goproof/goproof -max-unknown 0 -cvc5 cvc5
go run ./benchmark/real -bin .goproof/goproof -unroll 3 -cvc5 cvc5 -out .goproof/real.json
go run ./benchmark/real -bin .goproof/goproof -gonum-out .goproof/gonum.json
```

All 27 negated controls failed as expected. Native checks confirmed all three contract failures and all three automatic overflow witnesses, and contradicted none of the 24 proofs. The original 925,607 checks include 12 differing inputs across three cases. Automatic replays are separate. This does not estimate overall accuracy. The report uses three loop unfoldings. Timeout behavior and witnesses can vary.

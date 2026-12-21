[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [JSON](results-v0.3.0.json)

# GoProof on six Go libraries

**One automatic finding, one result requiring a contract, one missed historical bug.** These are selected functions with pinned versions, not a whole-project audit or a claim of first discovery.

| Project | VERIFIED | FAILED | UNKNOWN | Native checks |
|---|---:|---:|---:|---:|
| [shopspring/decimal](https://github.com/shopspring/decimal/blob/v1.4.0/decimal.go#L1269-L1293) v1.4.0 | 0 | 1 | 0 | 133121 |
| [Gonum](https://github.com/gonum/gonum/blob/v0.16.0/stat/combin/combin.go#L18-L45) v0.16.0 | 3 | 1 | 0 | 419 |
| [go-humanize](https://github.com/dustin/go-humanize/commit/40bf541cde2525d6f62c860877790fbe918b67e1) d52b465 → 40bf541 | 0 | 0 | 2 | 4 |
| [go-imath](https://github.com/adam-lavrik/go-imath/tree/265a42a96f0b) 265a42a | 8 | 0 | 4 | 786432 |
| [readline](https://github.com/chzyer/readline/tree/v1.5.1) v1.5.1 | 3 | 0 | 0 | 4351 |
| [blackfriday](https://github.com/russross/blackfriday/tree/v2.0.1) v2.0.1 | 5 | 0 | 0 | 1280 |
| **27** | **19** | **2** | **6** | **925607** |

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

### combin.Binomial(3037000501, 2)

```text
Binomial(3037000501, 2) = -4611686016836150558, want 4611686020018625250
Binomial differences: 10/16
```

The automatic run stopped at the documented panic for negative n. We excluded that domain and checked `k=2` and `3037000495 ≤ n ≤ 3037000510` against `2 × result = n × (n − 1)`. The multiplication overflows before division by two, although the final answer fits. The upstream documentation explicitly disclaims overflow checks. We classify this as a numerical limitation. The standalone program compares against `math/big.Int.Binomial`.

### humanize.Ordinal(-1)

Native Go returned `-1th` before the fix and `-1st` after. GoProof reported UNKNOWN for both revisions because it could not model `strconv.Itoa`. The other four UNKNOWN results were MinSlice and MaxSlice in i8 and u8 (`expected direct call`).

## Full experiment

[GoProof v0.3.0](https://github.com/Artyis/GoProof/releases/tag/v0.3.0) · Linux amd64 · Go 1.27.3 · Z3 5.5.0 · 5 s

The harness downloads pinned modules, checks their sums, runs automatic checks on abs and Binomial, then inserts [reviewable contracts](projects.go) into temporary copies. It checks each predicate and its negation separately, restores the original sources and executes native checks. Use an isolated environment because this runs third-party Go code.

```sh
goproof doctor
go run ./benchmark/real -bin "$(command -v goproof)" -unroll 3 -out .goproof/real.json
```

12 differing inputs across three cases. Native checks contradicted none of the 19 proofs and confirmed both FAILED witnesses. Negated controls produced 21 confirmed FAILED and 6 UNKNOWN. Samples are unevenly distributed and do not establish an overall accuracy rate. A preliminary run with the default loop bound timed out on Binomial. The published run uses three unfoldings, enough for k=2. Solver timeouts and witnesses may vary.

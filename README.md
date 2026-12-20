# GoProof Verify

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md)　|　[Guide](docs/guide.md) · [MITNC-1.0](LICENSE)

**Catch new counterexamples in Go pull requests.** Start with the code you have. Add contracts to critical functions when you need stronger guarantees.

`v0.2.0-beta.7`　·　Go 1.26+　·　Linux / macOS / Windows　·　Z3

## First scan

Unpack the portable archive for your platform, keep `libexec` beside the executable and add the directory to PATH. From a Go module run

```sh
goproof scan
```

GoProof checks explicit contracts, eligible scalar functions and named HTTP handlers. It reports source locations and example inputs without editing your code.

```go
// proof:requires b > 0
// proof:ensures result <= 100
func Divide(b int) int { return 100 / b }
```

Remove the precondition and the verifier can find `b = 0`. Keep it only if callers enforce it.

## Adopt in CI

```sh
# Once on a trusted branch. Review and commit the file.
goproof scan -write-baseline goproof-baseline.json

# On every pull request, using the reviewed baseline.
goproof scan -baseline goproof-baseline.json
```

```mermaid
flowchart LR
  A[Scan] --> B{New FAILED?}
  B -->|No| C[Pass · 0]
  B -->|Yes| D[Block · 1]
  A -->|Invalid run| E[Stop · 2]
```

Known failures, PARTIAL and UNKNOWN stay visible. A passing baseline means no new reported failures. Use `goproof verify ./...` for strict contract checks.

## Benchmark

![220 correct proofs, 220 violations detected, 60 unknown](docs/benchmark.svg)

No false VERIFIED or FAILED on this 500-case suite. Production coverage depends on the code and specifications. [Limits, installation and CI examples](docs/guide.md)

Source available under [MIT + NO CLAUDE](LICENSE), with exclusions for Anthropic and related parties.

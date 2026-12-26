# GoProof

**Find bugs in Go that your tests miss.**<br>
Run `goproof scan ./...` without annotations to see which inputs trigger panics or integer overflows.<br>
Add contracts to critical functions and GoProof will use Z3 to check whether they hold for every allowed input.

[![CI](https://github.com/Artyis/GoProof/actions/workflows/goproof.yml/badge.svg?branch=main)](https://github.com/Artyis/GoProof/actions/workflows/goproof.yml) [![Release](https://img.shields.io/github/v/release/Artyis/GoProof)](https://github.com/Artyis/GoProof/releases/latest) ![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-007d9c)

![GoProof · InRange · int64 overflow](docs/scan.svg)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Downloads](https://github.com/Artyis/GoProof/releases/tag/v0.3.0) · [Guide](docs/guide.md) · [MITNC-1.0](LICENSE)

[Six Go libraries · 27 contracts · all 30 Gonum stat/combin functions](benchmark/real/README.md)

## Why use it?

Would your range check accept a huge read from an empty file? A signed addition can wrap and pass the check. GoProof uses Z3 to find cases like this in supported functions, even without annotations. It runs locally and adds no production runtime code.

## Quick start

Linux and macOS with Go 1.26+, curl and tar. The installer checks the portable archive and includes Z3. Run in a trusted Go module.

```sh
curl -fsSL https://raw.githubusercontent.com/Artyis/GoProof/b4197cf0296ec212ab1450f9cbd1a64d646728a8/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
goproof scan .
```

Start with one package. Use `goproof scan ./...` for the whole module. Exit 1 indicates a failure, 2 an incomplete scan or error.

In a source build, `goproof scan -extended .` adds methods and functions with slice parameters. Record a separate baseline for this mode.

[Windows · Homebrew · Docker · GitHub Actions · SARIF](docs/guide.md)

## Reproduce the failure

```go
package demo

func InRange(offset, size, total int64) bool {
    return offset >= 0 && size >= 0 && offset + size <= total
}
```

With `offset=1`, `size=9223372036854775807` and `total=0`, the sum wraps to a negative number. Keep both nonnegative checks and replace the last comparison with

```go
offset <= total && size <= total - offset
```

Run `goproof scan .` again. `VERIFIED [safety]` covers the modeled safety checks only. Add `// proof:ensures` for business rules.

```sh
goproof scan -generate-tests .  # supported counterexamples only
goproof scan -sarif scan.sarif .
```

### Introduce CI gradually

Run the first command once on a trusted branch. Review and commit the snapshot. Use the second in CI with the approved file.

```sh
goproof scan -write-baseline goproof-baseline.json
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

Exit 1 means new FAILED results. Exit 2 means an invalid comparison or run error. Known failures, PARTIAL and UNKNOWN stay visible. [Baseline v2 migration and limits](docs/guide.md)

## Which tool fits?

| Tool | Use it for |
|---|---|
| [go vet](https://pkg.go.dev/cmd/vet) | Suspicious constructs such as mismatched Printf arguments |
| [Staticcheck](https://staticcheck.dev/) | Lint rules for bugs, performance and style |
| [Gobra](https://github.com/viperproject/gobra) | Modular verification of Go programs using Viper |
| **GoProof** | Explicit contracts, selected unannotated helpers and HTTP handlers, CI baselines |

**0.3.1-dev** · 500 regression cases with known answers. 250 valid contracts proved, 250 violations confirmed, 0 UNKNOWN. No incorrect verdicts observed across 12,500 Go runs.

![Benchmark of 500 cases](docs/benchmark.svg)

These are GoProof regression results. A proof covers only the modeled properties. Keep your Go tests. Source available under [MIT + NO CLAUDE](LICENSE).

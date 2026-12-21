# GoProof Verify

**GoProof checks Go contracts with Z3 and shows inputs that break them.**

![GoProof finds division by zero for b = 0](docs/scan.svg)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [Downloads](https://github.com/Artyis/GoProof/releases/tag/v0.2.0-beta.8) · [Guide](docs/guide.md) · [MITNC-1.0](LICENSE)

## Why use it?

A test for `Divide(5)` passes. A caller can still send zero. GoProof looks for a counterexample across the inputs allowed by your contract. Start with a scan of existing code and keep CI focused on new failures with a reviewed baseline.

## Quick start

Run in a trusted Go module on Linux x64 with Go 1.26+, curl and tar. The portable archive includes Z3. [Windows, macOS and Linux ARM64](docs/guide.md)

```sh
set -eu
version=0.2.0-beta.8
pkg=goproof-$version-linux-amd64-portable
url=https://github.com/Artyis/GoProof/releases/download/v$version
tools=$(mktemp -d)
(
  cd "$tools"
  curl -fsSLO "$url/$pkg.tar.gz"
  curl -fsSLO "$url/SHA256SUMS"
  grep -F "  $pkg.tar.gz" SHA256SUMS | sha256sum -c -
  tar -xzf "$pkg.tar.gz"
)
export PATH="$tools/$pkg:$PATH"
goproof doctor
goproof scan
```

## Reproduce the failure

Save this as `divide.go` in an empty package inside your module and run `goproof scan .`.

```go
package demo

// proof:ensures result <= 100
func Divide(b int) int { return 100 / b }
```

The tool finds `b = 0`. Handle zero in the implementation. If callers already guarantee a positive divisor, document that assumption with `// proof:requires b > 0` above the postcondition and verify again.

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

![Benchmark of 500 cases](docs/benchmark.svg)

These are GoProof regression results. A proof covers only the modeled properties. Keep your Go tests. Source available under [MIT + NO CLAUDE](LICENSE).

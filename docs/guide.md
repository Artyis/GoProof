[English](guide.md) · [Русский](guide.ru.md) · [简体中文](guide.zh-CN.md) · [GoProof](../README.md)

# GoProof Verify · 0.3.0

Baseline v2 includes branch context in fingerprints for located expressions. Regenerate v1 files on a trusted commit with a fresh file name, review the changes and replace the old snapshot. Invalid contract predicates block baseline comparison and recording with exit 2.

## Windows · Homebrew · Docker

The shell installer uses `~/.local` by default. Windows x64 requires the Visual C++ runtime. Run PowerShell in a trusted environment.

```powershell
irm https://raw.githubusercontent.com/Artyis/GoProof/v0.3.0/install.ps1 | iex
goproof scan .
```

```sh
brew tap artyis/goproof https://github.com/Artyis/GoProof.git
brew install artyis/goproof/goproof
```

```sh
docker build -t goproof:0.3.0 https://github.com/Artyis/GoProof.git#v0.3.0
docker run --rm -v "$PWD:/src:ro" goproof:0.3.0 scan .
```

## Regression tests

Review the generated files before running them. Only local scalar functions with complete integer or Boolean inputs are supported for selected arithmetic panics and simple comparisons of an unnamed result with a constant. Overflow alone does not specify the expected return value. Existing files are preserved.

```sh
goproof scan -generate-tests .
go test -run '^TestGoProof_' .
```

## GitHub Actions · SARIF

Use a Linux runner with Go 1.26+ and checkout. Strict mode is the default. For new failures only, supply both `fail-on: new` and a trusted baseline from the base branch. Never give untrusted code write tokens. SARIF omits known findings and VERIFIED. Use a fresh output path.

```yaml
name: GoProof
on: [pull_request]
permissions:
  contents: read
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          persist-credentials: false
      - uses: actions/setup-go@v5
        with:
          go-version: '1.26.x'
      - uses: Artyis/GoProof@v0.3.0
        id: proof
        with:
          packages: ./...
      - uses: actions/upload-artifact@v4
        if: always() && steps.proof.outputs.sarif != ''
        with:
          name: goproof-sarif
          path: ${{ steps.proof.outputs.sarif }}
```

## Install

Choose a `-portable` archive. Match its SHA-256 against the accompanying checksum from a trusted source. Unpack it and keep `libexec` beside the executable. Go 1.26+ is required. The regular Linux archive and local Go builds use Z3 on PATH. Portable builds include Z3 5.5.0.

| Platform | Target | Requirements |
|---|---|---|
| Linux | linux-amd64 / linux-arm64 | glibc 2.27+ / 2.38+ and libstdc++ |
| macOS 13+ | darwin-arm64 / darwin-amd64 | Apple silicon / Intel |
| Windows | windows-amd64 | x64, Visual C++ runtime |

Linux x86-64 was tested locally. Other targets were cross-compiled. The archives are unsigned and the macOS builds are not notarized. Run these commands inside the unpacked directory. The PATH change lasts for the current shell.

**Linux / macOS**

```sh
export PATH="$PWD:$PATH"
goproof doctor
```

**Windows PowerShell**

```powershell
$env:Path = "$PWD;$env:Path"
goproof doctor
```

## One package first

In your trusted Go module run `goproof scan ./internal/api` with your own package path. With no arguments scan selects `./...`. Use `-j 2` to limit parallelism. No server starts. Go may fetch module dependencies. For loading errors try `go list ./...`.

Scan selects explicit contracts, supported integer and Boolean helpers, and named HTTP handlers. Query values are limited to 20 bytes. A nil receiver field in an example may be impossible after normal construction. Check caller assumptions. A VERIFIED result covers only the modeled properties. Skipped declarations have no verdict. PARTIAL and UNKNOWN indicate gaps.

For integer and boolean slices, GoProof models `make` with length and optional capacity up to 1 MiB of backing storage and `copy` of up to 16 elements, including overlapping views. Multiple assignments evaluate slice indices before writes. For `ok := g.Next()`, GoProof tracks receiver changes on each return path. Larger operations and uncertain aliasing between inputs can yield `UNKNOWN`.

## CI baseline

Record once on a trusted branch. Have reviewers check the report and commit the baseline. Use the same tool version, package patterns in the same order, build environment and working directory relative to the module.

```sh
goproof scan -write-baseline goproof-baseline.json ./...
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

| Exit | Baseline comparison | Strict scan |
|---|---|---|
| 0 | No new FAILED | All selected results VERIFIED |
| 1 | At least one new FAILED | FAILED with no incomplete results |
| 2 | Invalid snapshot, empty scope or run error | PARTIAL, UNKNOWN, empty scope or error |

Recording creates a new file and returns 0 even with findings. It never replaces an existing file. Comparison keeps every verdict in `goproof.scan.v1`. Its `baseline` block reports new, known and absent counts. Absent means the failure was not observed this time. The function could be skipped or inconclusive. Inspect `counts`, `checked` and `skipped`. Baseline mode does not gate proof coverage.

The snapshot stores package patterns, function names and hashes of relative file, function, scope, diagnostic and source expression where available. Line shifts and alternative witnesses normally match. A rename or changed expression can count as new. Identical diagnostics can coincide, and scan may report only one failure per function. After fixing issues, generate a fresh snapshot under another name and review its diff before replacing the old one. Otherwise a returning failure can still match.

Protect the baseline from unreviewed PR changes. Example for a Linux CI checkout with the trusted base commit available locally, GoProof on PATH and BASE_SHA set by CI

```sh
set -eu
base=$(mktemp)
trap 'rm -f "$base"' EXIT
git show "${BASE_SHA}:goproof-baseline.json" > "$base"
goproof scan -baseline "$base" -json ./... > scan.json
```

## Beyond scan

- `goproof verify -report ./...` checks annotated functions. Use `proof:requires`, `proof:ensures` and `proof:invariant`. Preconditions are assumptions. Validate them at call sites.
- `goproof coverage -min 80 ./...` gates proof coverage. `goproof verify -h` lists cache, policy, timeout and solver options.
- `goproof effects` checks declared call order. `routes`, `reach` and `verify -http-cases` execute project code. Use isolated trusted fixtures. `goproof mcp ./...` and `goproof lsp ./...` use stdio. Keep reports private and review AI-generated changes.
- Build from source with `go build -o goproof .`. With Z3 on PATH, run `sh ci/check.sh` on Linux. The 500-task suite is a regression test. Keep ordinary Go tests and review for unmodeled dependencies and concurrency.

The [license](../LICENSE) uses the [MITNC-1.0 template](https://github.com/the-shop/mitnc). Third-party licenses remain separate.

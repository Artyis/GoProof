## GoProof v0.3.0 — Developer Experience

[English](https://github.com/Artyis/GoProof/blob/v0.3.0/docs/guide.md) · [Русский](https://github.com/Artyis/GoProof/blob/v0.3.0/docs/guide.ru.md) · [简体中文](https://github.com/Artyis/GoProof/blob/v0.3.0/docs/guide.zh-CN.md)

Start with an existing Go package. No annotations are required for supported scalar helpers and HTTP handlers.

```sh
curl -fsSL https://raw.githubusercontent.com/Artyis/GoProof/b4197cf0296ec212ab1450f9cbd1a64d646728a8/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
goproof scan .
```

- **CLI** shows failing expressions with source lines and a caret.
- **Regression tests** can be written with `goproof scan -generate-tests .` for selected arithmetic panics and simple scalar postconditions. Review them before running. The generator never runs tests or overwrites files.
- **CI** adds `Artyis/GoProof@v0.3.0`, source annotations and `goproof scan -sarif scan.sarif .`. Strict mode is the default. Baseline v2 remains compatible.
- **Installation** includes shell and PowerShell installers, a Homebrew formula and a Dockerfile.

**Русский** · Начните с одного пакета без аннотаций. CLI показывает строку сбоя и контрпример. Для части нарушений можно создать Go-тесты. GitHub Action добавляет диагностику к строкам кода и формирует SARIF.

**简体中文** · 可从未加注解的单个包开始。命令行显示出错源码和反例，并可为部分违规生成 Go 回归测试。GitHub Action 提供行级注释及 SARIF 报告。

### Downloads

Go 1.26+ required. Choose a portable archive for Linux x64/ARM64, macOS Intel/Apple silicon or Windows x64. Keep libexec next to the executable. Verify SHA-256 against SHA256SUMS. Binaries are unsigned. The smaller Linux archive requires a separate Z3 executable.

### Verification scope

500 regression cases with known answers · 220 valid contracts proved · 220 violations detected · 60 inconclusive · 0 incorrect verdicts on this suite. Inspect assumptions, skipped functions, PARTIAL and UNKNOWN separately. Keep your tests.

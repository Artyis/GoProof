## GoProof Verify · Beta 8

[English](https://github.com/Artyis/GoProof/blob/v0.2.0-beta.8/docs/guide.md) · [Русский](https://github.com/Artyis/GoProof/blob/v0.2.0-beta.8/docs/guide.ru.md) · [简体中文](https://github.com/Artyis/GoProof/blob/v0.2.0-beta.8/docs/guide.zh-CN.md)

**Baseline v2** · Recreate your baseline from a trusted commit. Branch changes, malformed predicates, Windows file URIs, scan paths, MCP checks and solver line endings are covered by this update.

**English** · Adopt GoProof in existing projects with a reviewed CI baseline. Known findings remain visible. New FAILED results block the build. An invalid run still returns exit code 2.

**Русский** · Пересоздайте baseline v2 на доверенном коммите. Исправлены распознавание веток, проверка контрактов и работа в Windows. Запишите известные находки в baseline. CI покажет их в отчёте и остановит сборку при новых FAILED. Ошибки запуска возвращают код 2.

**简体中文** · 请在可信提交上重新生成 v2 基线。此版本修复了分支识别、契约检查和 Windows 兼容性问题。 在现有项目中记录并审核基线。报告保留已知问题，新增 FAILED 会阻止构建。运行错误仍返回退出码 2。

```sh
goproof scan -write-baseline goproof-baseline.json
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

| Platform | Portable archive |
| --- | --- |
| Linux x64 / ARM64 | linux-amd64 / linux-arm64 |
| macOS Intel / Apple silicon | darwin-amd64 / darwin-arm64 |
| Windows x64 | windows-amd64 |

Go 1.26+ required. Portable archives include Z3. Keep the libexec directory next to the executable. Verify downloads against SHA256SUMS. The standard Linux archive requires Z3 on PATH. The binaries are unsigned.

A passing baseline means no new reported failures. Review PARTIAL, UNKNOWN and skipped functions separately. This beta complements Go tests and code review.

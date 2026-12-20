# GoProof Verify

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md)　|　[使用指南](docs/guide.zh-CN.md) · [MITNC-1.0](LICENSE)

**在合并 Go 代码之前发现新的反例。** 可以直接扫描现有项目，再为关键函数添加契约，验证更具体的行为。

`v0.2.0-beta.7`　·　Go 1.26+　·　Linux / macOS / Windows　·　Z3

## 首次扫描

解压适合当前平台的便携版，将 `libexec` 保留在可执行文件旁边，并将解压目录加入 PATH。在 Go 模块根目录运行

```sh
goproof scan
```

GoProof 会检查显式契约、符合条件的标量函数和具名 HTTP 处理函数。报告包含代码位置和输入示例，扫描不会修改源代码。

```go
// proof:requires b > 0
// proof:ensures result <= 100
func Divide(b int) int { return 100 / b }
```

删除前置条件后，验证器可以找到 `b = 0` 这个反例。只有在调用方能保证该条件时才应保留它。

## 接入 CI

```sh
# 在可信分支上执行一次，审核基线文件后提交到 Git。
goproof scan -write-baseline goproof-baseline.json

# 每次提交合并请求时使用已审核的基线。
goproof scan -baseline goproof-baseline.json
```

```mermaid
flowchart LR
  A[扫描] --> B{有新的 FAILED 吗？}
  B -->|否| C[通过 · 0]
  B -->|是| D[阻止合并 · 1]
  A -->|运行出错| E[停止 · 2]
```

报告仍会显示已知问题、PARTIAL 和 UNKNOWN。基线检查通过仅表示没有发现新的违规。若需严格检查契约，请运行 `goproof verify ./...`。

## 基准测试

![220 个正确证明，220 个已发现的违规，60 个未知结果](docs/benchmark.svg)

在这 500 道测试题中，VERIFIED 和 FAILED 均无误判。实际项目的覆盖率取决于代码和规格。[安装、限制和 CI 示例](docs/guide.zh-CN.md)

源代码采用 [MIT + NO CLAUDE](LICENSE) 许可，Anthropic 及相关方受排除条款限制。

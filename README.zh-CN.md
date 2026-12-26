# GoProof

**找出测试遗漏的 Go 代码缺陷。**<br>
无需添加注解，运行 `goproof scan ./...` 即可查看哪些输入会触发 panic 或整数溢出。<br>
为关键函数添加契约后，GoProof 会使用 Z3 验证契约是否对所有允许的输入都成立。

[![CI](https://github.com/Artyis/GoProof/actions/workflows/goproof.yml/badge.svg?branch=main)](https://github.com/Artyis/GoProof/actions/workflows/goproof.yml) [![Release](https://img.shields.io/github/v/release/Artyis/GoProof)](https://github.com/Artyis/GoProof/releases/latest) ![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-007d9c)

![GoProof · InRange · int64 overflow](docs/scan.svg)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [下载](https://github.com/Artyis/GoProof/releases/tag/v0.3.0) · [使用指南](docs/guide.zh-CN.md) · [MITNC-1.0](LICENSE)

[六个 Go 库 · 27 个契约 · Gonum stat/combin 全部 30 个函数](benchmark/real/README.zh-CN.md)

## 为什么使用 GoProof

空文件能通过超大范围的读取检查吗？当偏移量与长度相加发生溢出时，检查可能意外通过。GoProof 使用 Z3 在支持的函数中查找此类输入，无需预先编写契约。分析在本地运行，不增加生产运行时开销。

## 快速开始

适用于装有 Go 1.26+、curl 和 tar 的 Linux 或 macOS。安装脚本校验内含 Z3 的压缩包。请在可信的 Go 模块中运行。

```sh
curl -fsSL https://raw.githubusercontent.com/Artyis/GoProof/b4197cf0296ec212ab1450f9cbd1a64d646728a8/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
goproof scan .
```

建议先扫描一个包。使用 `goproof scan ./...` 检查整个模块。退出码 1 表示发现违规，2 表示检查不完整或运行出错。

从源码构建后，可用 `goproof scan -extended .` 检查方法和带切片参数的函数。请为此模式单独创建基线。

[Windows · Homebrew · Docker · GitHub Actions · SARIF](docs/guide.zh-CN.md)

## 复现错误

```go
package demo

func InRange(offset, size, total int64) bool {
    return offset >= 0 && size >= 0 && offset + size <= total
}
```

当 `offset=1`、`size=9223372036854775807`、`total=0` 时，和溢出为负数。保留前两个非负检查，将最后的比较替换为

```go
offset <= total && size <= total - offset
```

再次运行 `goproof scan .`。`VERIFIED [safety]` 仅涵盖已建模的安全属性。业务规则可通过 `// proof:ensures` 声明。

```sh
goproof scan -generate-tests .  # 仅支持部分反例
goproof scan -sarif scan.sarif .
```

### 逐步接入 CI

在可信分支上运行一次第一条命令。审核基线并提交到 Git。CI 使用已审核的文件运行第二条命令。

```sh
goproof scan -write-baseline goproof-baseline.json
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

退出码 1 表示出现新的 FAILED，退出码 2 表示比较或运行出错。报告保留已知问题、PARTIAL 和 UNKNOWN。[基线 v2 迁移与限制](docs/guide.zh-CN.md)

## 工具对比

| 工具 | 适用场景 |
|---|---|
| [go vet](https://pkg.go.dev/cmd/vet) | 检查可疑代码，例如 Printf 的参数不匹配 |
| [Staticcheck](https://staticcheck.dev/) | 检查常见错误、性能和代码风格问题 |
| [Gobra](https://github.com/viperproject/gobra) | 基于 Viper 对 Go 程序进行模块化验证 |
| **GoProof** | 检查显式契约、受支持的无注解函数和 HTTP 处理函数，并通过 CI 基线跟踪新增问题 |

**0.3.1-dev** · 500 个已知答案的回归用例中，证明了 250 个有效契约，确认了 250 处违规，0 个 UNKNOWN。12,500 次 Go 运行未发现错误判定。

![GoProof 在 500 道基准测试题上的结果](docs/benchmark.svg)

图表展示 GoProof 回归测试的结果。证明仅适用于模型所覆盖的属性，请保留 Go 测试。源代码采用 [MIT + NO CLAUDE](LICENSE) 许可。

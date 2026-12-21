# GoProof Verify

**GoProof 使用 Z3 验证 Go 契约，并给出违反契约的输入。**

![GoProof 找到 b = 0 时的除零错误](docs/scan.svg)

[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [下载](https://github.com/Artyis/GoProof/releases/tag/v0.2.0-beta.8) · [使用指南](docs/guide.zh-CN.md) · [MITNC-1.0](LICENSE)

## 为什么使用 GoProof

`Divide(5)` 的测试可以通过，但调用方仍可能传入零。GoProof 在契约允许的输入范围内寻找反例。先扫描现有项目，再把已知问题保存为基线，让 CI 专注于新增违规。

## 快速开始

在可信的 Go 模块中运行以下命令。适用于 Linux x64，需要 Go 1.26+、curl 和 tar。便携版已包含 Z3。[Windows、macOS 和 Linux ARM64 安装指南](docs/guide.zh-CN.md)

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

## 复现错误

在模块内新建空目录，将以下代码保存为 `divide.go`，然后在该目录执行 `goproof scan .`。

```go
package demo

// proof:ensures result <= 100
func Divide(b int) int { return 100 / b }
```

GoProof 会找到 `b = 0`。请在实现中处理除数为零的情况。若调用方已保证除数为正，可在后置条件之前添加 `// proof:requires b > 0`，然后再次验证。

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

![GoProof 在 500 道基准测试题上的结果](docs/benchmark.svg)

图表展示 GoProof 回归测试的结果。证明仅适用于模型所覆盖的属性，请保留 Go 测试。源代码采用 [MIT + NO CLAUDE](LICENSE) 许可。

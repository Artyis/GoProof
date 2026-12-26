[English](guide.md) · [Русский](guide.ru.md) · [简体中文](guide.zh-CN.md) · [GoProof](../README.zh-CN.md)

# GoProof Verify · 0.3.0

基线 v2 的指纹会记录可定位表达式所在的分支。请在可信提交上用新文件名重新生成基线，审核差异后替换 v1 文件。契约谓词无效时，生成和比较都会返回退出码 2。

## Windows · Homebrew · Docker

Linux 和 macOS 安装脚本默认使用 `~/.local`。Windows x64 需要 Visual C++ 运行库。请在可信环境中运行 PowerShell。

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

## 回归测试

运行前请检查生成的文件。仅支持具有完整整数或布尔输入的本地函数，涵盖部分算术 panic 及未命名返回值与常量的简单比较。仅凭溢出无法推断正确返回值。已有文件不会被覆盖。

```sh
goproof scan -generate-tests .
go test -run '^TestGoProof_' .
```

## GitHub Actions · SARIF

请使用 Linux 运行器、Go 1.26+ 和 checkout。默认采用严格模式。仅拦截新问题时，请同时指定 `fail-on: new` 和来自基础分支的可信基线。不要向不可信代码提供可写令牌。SARIF 排除已知问题和 VERIFIED。请使用新文件路径。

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

## 安装

选择带有 `-portable` 后缀的压缩包，用可信来源提供的校验值核对 SHA-256。解压后将 `libexec` 保留在可执行文件旁。需要 Go 1.26 或更高版本。普通 Linux 版和本地源码构建从 PATH 查找 Z3，便携版自带 Z3 5.5.0。

| 平台 | 目标 | 要求 |
|---|---|---|
| Linux | linux-amd64 / linux-arm64 | glibc 2.27+ / 2.38+ 和 libstdc++ |
| macOS 13+ | darwin-arm64 / darwin-amd64 | Apple 芯片 / Intel |
| Windows | windows-amd64 | x64、Visual C++ 运行库 |

已在 Linux x86-64 上进行本地测试。其余平台采用交叉编译。压缩包未签名，macOS 版本未经过 Apple 公证。在解压目录中运行以下命令，PATH 设置只对当前终端有效。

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

## 从一个包开始

在可信的 Go 模块中运行 `goproof scan ./internal/api`，并替换为实际包路径。默认扫描 `./...`。使用 `-j 2` 限制并发。扫描不会启动服务器，但 Go 可能下载依赖项。加载失败时先运行 `go list ./...`。

检查范围包括显式契约、受支持的整数和布尔辅助函数，以及具名 HTTP 处理函数。查询参数值最多为 20 字节。构造函数可能已经排除了反例中出现的空指针字段，请核实调用条件。VERIFIED 仅覆盖模型中的属性。跳过的声明没有结论，PARTIAL 和 UNKNOWN 表示验证仍有缺口。

对于整数和布尔切片，GoProof 支持指定长度和可选容量的 `make`（底层存储最多 1 MiB）以及最多 16 个元素的 `copy`，包括重叠区域。多重赋值在写入前计算切片索引。对于 `ok := g.Next()`，工具按返回路径跟踪接收者的变化。超出限制或无法确定输入是否共享内存时可能返回 `UNKNOWN`。

## CI 基线

在可信分支上生成一次基线，审核报告并将基线提交到 Git。请保持工具版本、包匹配模式及其顺序、构建环境和相对于模块的工作目录一致。

```sh
goproof scan -write-baseline goproof-baseline.json ./...
goproof scan -baseline goproof-baseline.json -json ./... > scan.json
```

| 退出码 | 基线比较 | 严格扫描 |
|---|---|---|
| 0 | 没有新的 FAILED | 所有选中结果均为 VERIFIED |
| 1 | 至少一个新的 FAILED | 存在 FAILED 且没有未完成的结果 |
| 2 | 基线无效、范围为空或运行出错 | PARTIAL、UNKNOWN、范围为空或运行出错 |

生成基线时即使有发现也会返回 0，且不会覆盖已有文件。对比时 `goproof.scan.v1` 会保留全部结论。`baseline` 包含新增 (new)、已知 (known) 和本次未出现 (absent) 的数量。未出现也可能是因为函数被跳过或无法得出结论。请检查 `counts`、`checked` 和 `skipped`。基线模式不强制要求证明覆盖率。

文件保存包匹配模式、函数名和由相对路径、函数、检查范围、诊断信息及可用的源码表达式计算出的哈希。行号移动和不同的反例通常不影响匹配。重命名或更改表达式可能产生新发现。相同的诊断可能被视为同一问题，每个函数可能只报告一个违规。修复后请另存新基线，审核差异后再替换旧文件，否则复发的问题可能仍会被视为已知问题。

请防止合并请求未经审核就修改基线。以下示例适用于 Linux CI，要求本地已有可信的基准提交，GoProof 位于 PATH 中，并由 CI 设置 BASE_SHA。

```sh
set -eu
base=$(mktemp)
trap 'rm -f "$base"' EXIT
git show "${BASE_SHA}:goproof-baseline.json" > "$base"
goproof scan -baseline "$base" -json ./... > scan.json
```

## 其他命令

- `goproof verify -report ./...` 检查带契约的函数。可用 `proof:requires`、`proof:ensures` 和 `proof:invariant`。前置条件属于假设，需在调用处确认。
- `goproof coverage -min 80 ./...` 设置证明覆盖率门槛。`goproof verify -h` 列出缓存、策略、超时和求解器选项。
- `goproof effects` 检查声明的调用顺序。`routes`、`reach` 和 `verify -http-cases` 会执行项目代码，请使用隔离且可信的测试环境。`goproof mcp ./...` 和 `goproof lsp ./...` 使用标准输入输出。请妥善保管报告并审核 AI 生成的改动。
- 从源码构建可运行 `go build -o goproof .`。在 Linux 上将 Z3 加入 PATH 后运行 `sh ci/check.sh`。500 道测试题用于回归测试。未建模的依赖和并发行为仍需要常规 Go 测试和代码审查。

[许可证](../LICENSE)采用 [MITNC-1.0 模板](https://github.com/the-shop/mitnc)。第三方依赖保留各自的许可证。

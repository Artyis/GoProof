[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [JSON](results-v0.3.0.json)

# GoProof 实测六个 Go 库

**自动发现一处问题，借助契约发现另一处，漏掉一处已知错误。** 本次只检查固定版本中的部分函数，结论不适用于整个项目，也不主张首次发现。

| 项目 | VERIFIED | FAILED | UNKNOWN | 原生检查 |
|---|---:|---:|---:|---:|
| [shopspring/decimal](https://github.com/shopspring/decimal/blob/v1.4.0/decimal.go#L1269-L1293) v1.4.0 | 0 | 1 | 0 | 133121 |
| [Gonum](https://github.com/gonum/gonum/blob/v0.16.0/stat/combin/combin.go#L18-L45) v0.16.0 | 3 | 1 | 0 | 419 |
| [go-humanize](https://github.com/dustin/go-humanize/commit/40bf541cde2525d6f62c860877790fbe918b67e1) d52b465 → 40bf541 | 0 | 0 | 2 | 4 |
| [go-imath](https://github.com/adam-lavrik/go-imath/tree/265a42a96f0b) 265a42a | 8 | 0 | 4 | 786432 |
| [readline](https://github.com/chzyer/readline/tree/v1.5.1) v1.5.1 | 3 | 0 | 0 | 4351 |
| [blackfriday](https://github.com/russross/blackfriday/tree/v2.0.1) v2.0.1 | 5 | 0 | 0 | 1280 |
| **27** | **19** | **2** | **6** | **925607** |

## 复现两个数值问题

在仓库根目录使用 64 位 Go 1.26+。[独立程序](testdata/repro/main.go) 直接调用公开 API，无需求解器。退出码 0 表示在固定版本上复现了两项差异。

```sh
(cd benchmark/real/testdata/repro && GOWORK=off go run -mod=readonly .)
```

### decimal.New(1, math.MinInt32).IsInteger()

```text
IsInteger(1e-2147483648) = true, want false (adjacent exponent: false)
```

使用 `verify -auto` 检查原始代码时，GoProof 发现 `abs(-2147483648)` 返回负的 int32。工具检查的是辅助函数。单独调用公开 API 确认，`IsInteger` 跳过循环，把非零小数判断为整数。相邻指数返回 false。

### combin.Binomial(3037000501, 2)

```text
Binomial(3037000501, 2) = -4611686016836150558, want 4611686020018625250
Binomial differences: 10/16
```

自动模式首先报告了文档已说明的负数 n 引发的 panic。我们限定 `k=2` 和 `3037000495 ≤ n ≤ 3037000510`，检查 `2 × result = n × (n − 1)`。最终结果可用 int64 表示，但除以二之前的乘法溢出。上游文档明确说明不检查溢出，因此归为数值限制。独立程序使用 `math/big.Int.Binomial` 对照。

### humanize.Ordinal(-1)

原生 Go 在修复前返回 `-1th`，修复后返回 `-1st`。由于无法建模 `strconv.Itoa`，两个版本都得到 UNKNOWN。其余四个 UNKNOWN 来自 i8 和 u8 的 MinSlice 和 MaxSlice（`expected direct call`）。

## 完整实验

[GoProof v0.3.0](https://github.com/Artyis/GoProof/releases/tag/v0.3.0) · Linux amd64 · Go 1.27.3 · Z3 5.5.0 · 5 s

工具下载固定版本并校验模块，对 abs 和 Binomial 运行自动检查，在临时副本中加入[契约](projects.go)，分别验证每个谓词及其否定，随后恢复原始代码并运行原生检查。由于会执行第三方代码，请使用隔离环境。

```sh
goproof doctor
go run ./benchmark/real -bin "$(command -v goproof)" -unroll 3 -out .goproof/real.json
```

12 个输入差异对应三个案例。原生检查未推翻 19 个证明中的任何一个，并确认了两个 FAILED 反例。否定契约得到 21 个已确认的 FAILED 和 6 个 UNKNOWN。样本分布不均，不能据此推算整体准确率。初测时 Binomial 在默认循环展开限制下超时；正式报告使用三次展开，足够覆盖 k=2。超时和反例可能随环境变化。

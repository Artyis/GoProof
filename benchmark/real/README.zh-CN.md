[English](README.md) · [Русский](README.ru.md) · [简体中文](README.zh-CN.md) · [v0.3.0 JSON](results-v0.3.0.json) · [36.1 JSON](results-stage36.1.json) · [36.2 JSON](results-stage36.2.json) · [Gonum 36.3 JSON](results-stage36.3.json) · [Gonum 36.4 JSON](results-stage36.4.json) · [Gonum 36.5 JSON](results-stage36.5.json)

# GoProof 实测六个 Go 库

**相同的六个库、27 个契约，UNKNOWN 从 6 降至 0。** 原先无法判定的案例中，五个得到证明，一个复现了历史错误。结论仅限所选函数及指定输入范围。

| 项目 | VERIFIED | FAILED | UNKNOWN | 原生检查 |
|---|---:|---:|---:|---:|
| [shopspring/decimal](https://github.com/shopspring/decimal/blob/v1.4.0/decimal.go#L1269-L1293) v1.4.0 | 0 | 1 | 0 | 133121 |
| [Gonum](https://github.com/gonum/gonum/blob/v0.16.0/stat/combin/combin.go#L18-L45) v0.16.0 | 3 | 1 | 0 | 419 |
| [go-humanize](https://github.com/dustin/go-humanize/commit/40bf541cde2525d6f62c860877790fbe918b67e1) d52b465 → 40bf541 | 1 | 1 | 0 | 4 |
| [go-imath](https://github.com/adam-lavrik/go-imath/tree/265a42a96f0b) 265a42a | 12 | 0 | 0 | 786432 |
| [readline](https://github.com/chzyer/readline/tree/v1.5.1) v1.5.1 | 3 | 0 | 0 | 4351 |
| [blackfriday](https://github.com/russross/blackfriday/tree/v2.0.1) v2.0.1 | 5 | 0 | 0 | 1280 |
| **27** | **24** | **3** | **0** | **925607** |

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

### combin.Binomial

```text
Automatic: Binomial(4294967294, 2) = -10737418237, want 9223372026117357571
Binomial(3037000501, 2) = -4611686016836150558, want 4611686020018625250
Binomial differences: 10/16
```

在未加注解的原始包上，`scan` 和 `verify -auto` 都找到了上面的第一个输入。最终结果可用 int64 表示，但除以二之前的乘法溢出。原契约覆盖另一组 16 个输入。Gonum 文档注明不检查溢出。自动反例在原样本之外单独与 `math/big.Int.Binomial` 对照。

循环含乘法时，额外搜索最多两次迭代，整型参数的绝对值小于 2^(位宽/2)。仅当路径上首个违规是具体溢出时才报告，否则继续正常验证。此搜索不会产生 VERIFIED。

### Gonum factorial · 36.2

默认设置下，含乘法的循环达到展开上限后，GoProof 会在整数输入范围 [−32, 32] 内额外搜索最多 32 次迭代。该搜索只能发现溢出，不能证明安全性。在没有契约的 Gonum v0.16.0 原始代码中找到了 `a=29`。工具在 amd64 上重放该输入并用 `math/big` 检查边界。`20!` 可用 int64 表示，`21!` 返回 −4249290049419214848，精确值为 51090942171709440000。这是位宽限制。此检查独立于 JSON 中的 27 个用例。 在 `stat/combin` 中，`goproof scan .` 检查了 3 个函数，跳过了 27 个。

### Gonum stat/combin · 36.3

在 Linux amd64 上，Gonum v0.16.0 的 30 个函数中，默认的 `scan .` 选中 3 个。无需手写契约，`scan -extended .` 选中全部 30 个。新增的 27 个函数中，8 个可触发溢出，`sortInts.Len` 已证明满足 `result >= 0`，其余 18 个仍为 `UNKNOWN`。

11 个 `FAILED` 对应 5 处溢出和 6 个直接调用者。新增的两处是 `Card([MaxInt, 2])` 返回 −2 和 `IdxFor([MaxInt−1, 1], [MaxInt, 2])` 返回 −3。两者的精确结果均超过 MaxInt，不能算作 11 个独立缺陷。

[小规模输入测试](testdata/grid_test.go) 覆盖原始包 83.9% 的语句。[反例回放](testdata/replay_test.go) 将结果与 `math/big` 比较，并在计算大小后、分配内存前停止调用者。长度为 2 的切片搜索仅用于寻找反例。出现 `UNKNOWN` 时，预期退出码为 2。

### Gonum stat/combin · 36.4

在同一版本的 Gonum v0.16.0（Linux amd64）上，原有的 18 个未知结果中有 3 个复现了失败。30 个函数的结果为 **1 VERIFIED、14 FAILED、15 UNKNOWN**。全部 14 个反例均已复现，涉及 6 处溢出和 8 条调用路径。新增路径为 `IndexToCombination` 调用 `Binomial` 和 `IndexToPermutation` 调用 `NumPermutations`。

在原始包中，`combin.SubFor(nil, 0, []int{1, math.MaxInt, 2})` 会触发整数除零异常。所有维度均为正，索引为零。在 64 位平台上，乘积 18446744073709551614 溢出为 −2，再除以 MaxInt 后步长变为零。[原生测试](testdata/grid_test.go) 验证该异常，第二次运行记录中间步长并用 `math/big` 核对。

原生测试覆盖了 84.7% 的语句，包括写入预分配的缓冲区。分析至首个循环结束的代码前缀可用于发现溢出。证明需要分析完整函数。剩余限制包括输入切片可能重叠、生成器状态、外部调用和分析预算。

### Gonum stat/combin · 36.5

在 Gonum v0.16.0（Linux amd64）上，无需手写契约，**原来的 15 个 UNKNOWN 还剩 11 个**。30 个函数中有 1 个 VERIFIED、18 个 FAILED 和 11 个 UNKNOWN。唯一证明的性质仍是 `sortInts.Len` 的结果非负。18 个结果均已通过 Go 回放并与 `math/big` 对照，涉及 6 处溢出和 12 条调用路径。

* `CombinationIndex([]int{4294967292, 4294967293}, 4294967294, 2)` 通过有序性和唯一性检查后调用 `Binomial(4294967294, 2)`。
* 对于恒等排列 [0,…,29]，`PermutationIndex` 和 `equalPermutationIndex` 都会计算 `factorial(29)`。当缓冲区长度为 30、索引为 0 时，`indexToEqualPermutation` 也会执行同一计算。回放检查中间结果。即使中间值溢出，最终索引仍可能正确。

GoProof 沿具体的 SSA 路径检查目标函数及实参。搜索最多处理 64 个元素、两层调用，每个函数最多 4096 条指令。此搜索不会产生 VERIFIED。符号验证支持最多 16 个元素的 `sort.IntsAreSorted`，并考虑输入 `[]int` 之间的重叠。需要描述共享内存布局的反例仍为 UNKNOWN。

[单独测试](testdata/grid_test.go) 创建 `NewCartesianGenerator([]int{1,1,1})`，调用 `Next()`，然后将原切片最后两个元素改为 MaxInt 和 2。调用 `Product(nil)` 会触发除零错误。使用独立副本时不会发生此错误。自动扫描尚不能重建该序列，因此 `Product` 仍为 UNKNOWN。其他限制包括方法前置条件、循环分支、`math.Exp` 和 `math.Lgamma`。原生测试的语句覆盖率为 84.7%。

### humanize.Ordinal(-1)

对于 x ∈ {−1, 1}，GoProof 现在能建模 `strconv.Itoa` 和字面量后缀。修复前在 −1 处得到 FAILED（`-1th`），修复后得到 VERIFIED（`-1st`）。其余四个案例为 i8 和 u8 双元素切片上的 MinSlice 和 MaxSlice。`xs...` 保留底层数组和偏移量。

## 完整实验

请从当前源码构建。v0.3.0 发布版不包含这些更改。

0.3.1-dev · Linux amd64 · Go 1.27.3 · Z3 5.5.0 · cvc5 1.1.2 · 5 s

工具下载固定版本并校验模块，对 abs、Binomial 和 factorial 运行自动检查，在临时副本中加入[契约](projects.go)，分别验证每个谓词及其否定，随后恢复原始代码并运行原生检查。由于会执行第三方代码，请使用隔离环境。

```sh
go build -o .goproof/goproof .
.goproof/goproof doctor
go run ./benchmark -bin .goproof/goproof -max-unknown 0 -cvc5 cvc5
go run ./benchmark/real -bin .goproof/goproof -unroll 3 -cvc5 cvc5 -out .goproof/real.json
go run ./benchmark/real -bin .goproof/goproof -gonum-out .goproof/gonum.json
```

27 个否定契约均按预期得到 FAILED。原生检查确认了三处违规和三个自动溢出反例，没有推翻任何一个证明。原来的 925607 次检查中，12 个输入差异对应三个案例。自动反例单独检查。这些数据不能代表整体准确率。本实验循环展开上限为三次，超时和反例可能变化。

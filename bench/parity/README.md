# Go 与 XGo 行为对照

用原生 Go 编译 [cases.json](cases.json) 中的样例。每个样例在同一个实例中依次输入 0、1、5、2，核对每次返回的值和函数的实际返回类型。七种宿主签名共用 `bridge` 包中的真实 Go 函数，ixgo2 直接通过 `Bindings` 注册。另行执行 24 项 Go 对照，包括嵌套映射中的闭包调用和别名接收者的接口分派。

原生 Go 和两套解释器共用 [snapshot](../ixgo/internal/snapshot/results.go)，每次返回立即编码，后续覆写不会改变先前的结果。`native.json` 与解释器结果都用 `resultTypes` 和 `values`。浮点数按十六进制位模式比较，错误按具体类型和消息比较，nil 容器与空容器分别记录。观察器支持基本标量、`[]int`、`map[string]int` 和错误，其他结果会显式报告不支持。共享写入语义由独立的宿主测试验证。

## 复测

需要 Python 3、Go 1.26.12 和 Node.js。使用单独的空输出目录。以下命令从本目录运行。

```sh
python3 gate.py ../.. "$(mktemp -d)" --ixgo ../../../ixgo
```

默认对照 `bench/ixgo/go.mod` 固定的 ixgo，`--ixgo` 增加一套本地参考。默认测原生和 JS/Wasm，`--native-only` 仅测原生。七种宿主签名都必须能直接调用。可用 `GOTOOLCHAIN` 覆盖默认版本。

用 `--xgo` 为两个解释器同时指定一份本地 XGo 模块，便于单独验证前端变更。加上 `--require-all` 后，所有路径都必须成功执行。

```sh
python3 gate.py ../.. "$(mktemp -d)" --ixgo ../../../ixgo --xgo ../../../xgo --require-all
```

`gate.py` 使用临时模块文件和 Go overlay，不写入被测仓库。`testdata/probe_test.go` 复用仓库的 `compatibility_test.go` 观察器。原生 Go 测试源码写入输出目录的 `native`，原生预期值保存在 `native.json`。

## 判定

每个平台和参考版本各有一份 `summary.csv`、`counts.json` 和完整 `results.json`。每个样例都从同一份脚本开始。

| 列 | 执行路径 |
| --- | --- |
| `ixgo` | ixgo 执行 Go 源码 |
| `go`、`host` | ixgo2 执行 Go 源码，其中 8 个 `bridge` 宿主样例单列为 `host` |
| `ixgo_xgo` | 注册 `ixgo/xgobuild` 后，ixgo 的 `Context.ParseFile` 直接读取原始 `main.xgo` |
| `lowered` | ixgo 执行 ixgo2 的 `xgofront.Config.Generate` 生成的 Go 文本 |
| `xgo` | `xgo.Host.Compile` 接收 `main.xgo`，将前端语法树交给 ixgo2 |
| `go_loaded`、`xgo_loaded` | 成功执行的 ixgo2 程序保存字节码后，重新绑定宿主并在全新实例中重复输入序列 |
| `front` | 三条 XGo 路径的前端拒绝一致 |

测试先用只有 XGo 能解析的列表字面量验证 ixgo 的语言入口。三条 XGo 路径共用同一份样例。对照还覆盖嵌入方法值跨宿主回调、空接口与 typed nil、短路返回、可变参数、闭包、递归、容器别名、接口键迭代、具名通道、异常恢复后的容器身份、具名接口切片和数组比较短路。每一项执行结果都要与原生 Go 的返回值和类型一致。

XGo v1.8.0 上有 4 项前端限制记录在 `allowed.json`，只有 ixgo 直接读取原文也拒绝，且三条路径的诊断一致时才记为 `matched_rejection`，单列且不计入成功数。比较时只去掉 ixgo2 添加的阶段和虚拟目录前缀，保留行列号与后续诊断。运行错误、崩溃、额外编译拒绝或跨平台分类不一致均会让命令失败。

其中三项的分支语句直接以 `}` 结束，换行或显式分号可以区分分支和 XGo 命令。另一项涉及在 XGo 源码中声明包级泛型函数。测试始终传入原文。升级默认前端后，应同步移除已能执行的例外。

这组对照覆盖 Go 和 XGo 脚本及宿主函数。SPX 类、事件和浏览器运行效果需要在消费方项目中单独验证。

## 宿主和标准库对照

独立的 [contracts](../ixgo/contracts) 测试按行读取原生 Go 的带类型预期结果和脚本。覆盖语言、标准库、复合值及宿主边界，具体用例见 [cases.tsv](../ixgo/contracts/cases.tsv)。各组有交叉，不能用来估算任意项目的兼容率。库测试启用 common、extended 和 jsonv1。宿主测试使用普通 Go 函数，并单独注册可见类型及接口。

测试在独立进程中通过 ixgo 的公开接口执行原始脚本，再检查 ixgo2 源码和字节码重载。类型或返回值不同、编译拒绝、链接失败和执行错误分别报告。要复测单个场景，可以追加 `-run TestContracts/host/pointerFast`。

```sh
cd ../ixgo
go test -count=1 -tags contracts ./contracts
GOMAXPROCS=1 GOOS=js GOARCH=wasm go test -count=1 -tags contracts \
  -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./contracts
```

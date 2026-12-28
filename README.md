# ixgo2

ixgo2 是可嵌入 Go 应用的 Go 和 XGo 脚本解释器，支持原生平台和 WebAssembly。两种语言共用寄存器虚拟机和宿主绑定。需要在线编辑时可以在应用中编译源码，发布时也可以只带运行时，加载预编译的 `.ixb` 字节码。

[快速开始](#快速开始) · [性能与体积](#性能与体积) · [嵌入示例](#嵌入示例) · [使用范围](#使用范围) · [文档与示例](#文档与示例)

## 快速开始

使用 Go 1.26，在仓库根目录运行以下命令。

```sh
go run ./cmd/ixgo2 -func Run testdata/images/main.go
go run ./cmd/ixgo2 repl -xgo -e 'println [1, 2, 3]'
```

第一条命令调用 [Go 示例](testdata/images/main.go)中的 `Run`，输出 `42`。第二条用 XGo 打印列表。直接运行 `go run ./cmd/ixgo2` 可进入交互环境。

要将编译与运行分开，可以先生成字节码，再用独立的 `ixgo2run` 执行同一个函数。

```sh
go run ./cmd/ixgo2 build -o app.ixb testdata/images/main.go
go run ./cmd/ixgo2run -func Run app.ixb
```

执行源码或字节码时，首个输入路径作为 `os.Args[0]`。在输入文件后用 `--` 传递脚本参数，例如 `ixgo2run app.ixb -- -verbose "two words"`。脚本在初始化或执行期间调用 `os.Exit(n)` 时，两个命令都以该状态退出，不额外打印错误。宿主也可以用 [InstanceConfig](docs/embedding.md#管理实例和函数句柄) 指定参数、环境变量和预算。

## 性能与体积

[ixgo `a7944415`](https://github.com/goplus/ixgo/commit/a79444159e5bb1526677fce6f8d2c3b1bf38083e) 和 ixgo2 运行同一组 Go 脚本。ixgo 分别测试默认模式（SSA）和字节码模式。**ixgo2 始终执行字节码**，可以在宿主内编译源码，也可以直接加载预编译镜像。

实测环境为 Intel Core i7-10700K、macOS amd64、Go 1.26.5 和 Node.js 26.5.0。

### 执行耗时

每项取五轮中位数，单位为 **µs/次**。ixgo 列按平台和负载选取[两种模式中更快的结果](bench/README.md#各模式执行耗时)。加速比为 ixgo 耗时除以 ixgo2 耗时，按未取整的中位数计算。

| 负载 | 原生 ixgo | 原生 ixgo2 | 原生加速比 | Wasm ixgo | Wasm ixgo2 | Wasm 加速比 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 源码启动 | 141.30 | 74.40 | **1.90×** | 854.94 | 467.94 | **1.83×** |
| 镜像启动 | 76.07 | 10.12 | **7.52×** | 344.70 | 58.49 | **5.89×** |
| 单帧更新 | 0.625 | 0.218 | **2.86×** | 2.62 | 0.654 | **4.01×** |
| 数值循环 | 88.78 | 13.25 | **6.70×** | 450.52 | 40.19 | **11.21×** |
| 宿主调用 | 98.61 | 10.31 | **9.57×** | 377.94 | 36.20 | **10.44×** |
| 遍历整数 map | 246.10 | 73.55 | **3.35×** | 1,034.64 | 319.69 | **3.24×** |
| 遍历切片 map | 350.95 | 124.42 | **2.82×** | 1,428.09 | 417.72 | **3.42×** |
| 比较结构体数组 | 207.92 | 156.76 | **1.33×** | 1,036.09 | 859.88 | **1.20×** |
| 比较含数组的结构体 | 311.85 | 79.66 | **3.92×** | 1,274.65 | 433.22 | **2.94×** |

启动测试包含初始化、绑定与首次调用。其余负载复用已预热的实例，循环、宿主调用、遍历和比较每次各处理 1,024 项。单帧更新只模拟坐标变化，不含渲染和物理，不能据此推算游戏帧率。

在 Wasm 上，调用 Go 宿主 1,024 次，ixgo 默认模式分配 2,819 次，字节码模式分配 1,027 次，ixgo2 分配 **0 次**。在原生和 Wasm 上，ixgo2 的单帧更新、数值循环和结构体数组比较也都实现了[零堆分配](bench/README.md#堆分配)。

### 宿主体积

两组最小 Go 宿主都执行同一个函数并校验结果。体积不含外置源码、镜像、游戏引擎和资源。缩小比例按[原始字节数](bench/results/size.txt)计算。

#### 在线编辑与运行

宿主包含编译器，可以直接运行修改后的源码。最后两列给出 ixgo2 相对两种 ixgo 宿主的体积降幅。

| 体积（MiB） | ixgo 默认 | ixgo 字节码 | ixgo2 字节码 | 较 ixgo 默认缩小 | 较 ixgo 字节码缩小 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 原生 | 9.16 | 14.43 | **8.39** | 8.4% | 41.9% |
| 原生 gzip | 3.33 | 4.65 | **3.16** | 5.1% | 32.0% |
| Wasm | 18.17 | 31.33 | **15.14** | 16.7% | 51.7% |
| Wasm gzip | 3.67 | 5.36 | **3.44** | 6.2% | 35.8% |

#### 离线编译与发布

宿主只加载并执行外置字节码镜像。两列缩小比例均以 ixgo 字节码宿主为基准。ixgo2 裁剪版额外启用 `ixgo2_noreflect,ixgo2_nomemo`。

| 体积（MiB） | ixgo 字节码 | ixgo2 字节码 | ixgo2 裁剪版 | ixgo2 缩小 | 裁剪版缩小 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 原生 | 14.43 | **6.42** | 6.31 | 55.5% | 56.3% |
| 原生 gzip | 4.65 | **2.32** | 2.27 | 50.1% | 51.1% |
| Wasm | 31.33 | **11.11** | 10.89 | 64.5% | 65.2% |
| Wasm gzip | 5.36 | **2.49** | 2.44 | 53.6% | 54.6% |

本次构建中，ixgo 的镜像宿主仍依赖 `go/parser`、`go/types` 和 SSA，体积与源码宿主几乎相同。ixgo2 的镜像宿主只需导入 [`ixgo2/runtime`](runtime/)，省去编译前端后，Wasm 从 **15.14 MiB** 降到 **11.11 MiB**。

### SPX Web 构建

支持源码编辑与运行的完整 `ispx.wasm` 在基础版和 AI 版中分别缩小 **18.6%** 和 **17.3%**。下表单位为 MiB。SPX 上游 `dev` 使用 ixgo v1.2.12，接入分支使用 ixgo2。差异包含宿主绑定和构建选项的变化。

| 版本 | ixgo | ixgo2 | 缩小 | ixgo gzip | ixgo2 gzip | 压缩后缩小 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 基础版 | 47.62 | 38.76 | 18.6% | 9.48 | 8.43 | 11.0% |
| AI 版 | 47.87 | 39.59 | 17.3% | 9.53 | 8.54 | 10.4% |

[测量方法、分配数据和复现命令](bench/README.md) · [性能原始记录](bench/results/frames.txt) · [宿主体积](bench/results/size.txt) · [SPX 构建记录](bench/results/spx.tsv)

## 嵌入示例

在宿主项目的 Go 模块中添加依赖，然后按输入选择需要的包。根包仅提供文档。

```sh
go get github.com/joeykchen/ixgo2@latest
```

从旧模块路径迁移时，请同步更新导入和 `go:generate` 命令，重新生成宿主绑定与类型归档。若字节码引用了旧路径下的宿主符号，请重新编译脚本。

| 应用需求 | 包 | 入口 |
| --- | --- | --- |
| 编译 Go 文件或语法树 | [compiler](compiler/) | `Compile`、`CompileFiles`、`CompileAST` |
| 从文件系统读取 Go 模块 | [fsys](fsys/) | `Compile` |
| 运行或复用单个 XGo 脚本 | [xgo](docs/xgo.md#运行普通脚本) | `Run`、`Compile` |
| 编译 XGo 脚本或类项目 | [xgo](xgo/) | `Host.Compile`、`Host.CompileFS` |
| 加载预编译字节码 | [runtime](runtime/) | `LoadBytecode`、`LoadOptions.LoadBytecode` |

编译和加载入口返回可复用的 `Program`。运行主程序可直接调用 `code, err := program.RunMain()`，每次都会创建新实例并执行初始化。只运行一次的 [XGo 项目](docs/xgo.md) 可用 `host.Run(files)` 或 `host.RunFS(dir)`。独立播放器可用 `PublicationHost.RunBytecode(data)` 执行可信裸镜像，带清单的镜像应先用 `Load` 核对。

下面的宿主编译一个 Go 函数，创建实例并调用它，输出 `42`。

```go
package main

import (
	"fmt"
	"log"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func main() {
	const src = `package main
func Double(n int) int { return n * 2 }`

	p, err := compiler.Compile("main.go", src, nil)
	if err != nil {
		log.Fatal(err)
	}
	instance, err := p.New()
	if err != nil {
		log.Fatal(err)
	}
	double, err := instance.Bind("Double")
	if err != nil {
		log.Fatal(err)
	}
	v, err := double.Call(ixgo2.Int(21))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(v.Int())
}
```

高频调用可以复用 `double`。需要独立的脚本全局变量时，重新调用 `p.New()`。宿主通过 [`Bindings`](docs/bindings.md) 控制脚本可用的函数、变量、类型和包。

## 使用范围

- **语言与标准库**　支持多文件包、闭包、方法、接口、泛型实例化、`defer` 和 `recover` 等。部分语言特性和标准库 API 有限制，接入前请核对[支持范围](docs/embedding.md#支持范围与限制)和[可选标准库](stdlib/README.md)。
- **并发与预算**　多个 goroutine 可以共享 `Program`。同一实例需要串行访问，`Abort` 可跨 goroutine 调用。脚本任务协作运行，可按[指令预算](docs/embedding.md#预算暂停与恢复)暂停和恢复。
- **信任边界**　只运行可信脚本和字节码。指令预算不限制编译、宿主代码耗时或内存。镜像格式见[字节码版本](docs/bytecode.md)，发布时请匹配编译器、运行时和宿主绑定。ixgo 与 ixgo2 的字节码格式互不兼容。

## 文档与示例

| 任务 | 指南 | 示例或工具 |
| --- | --- | --- |
| 管理脚本实例、暂停和调试 | [在 Go 中嵌入脚本](docs/embedding.md) | [可重启的事件宿主](examples/session/) · [运行时测试](tests/runtime/) |
| 绑定对象、方法和回调 | [宿主绑定与对象](docs/bindings.md) | [已有 Go 对象](examples/objects/) |
| 接入 XGo 框架 | [嵌入 XGo](docs/xgo.md) · [ixgo2gen](cmd/ixgo2gen/README.md) | [原生类宿主](examples/classhost/) · [自动生成绑定](examples/autobind/) · [多文件类项目](examples/workflow/) |
| 部署 Wasm、检查字节码和执行计划 | [命令行、字节码与部署](docs/bytecode.md) | [ixgo2 dump](docs/bytecode.md#查看宿主的执行计划) |
| 阅读源码、运行回归测试 | [执行模型与开发指南](docs/internals.md) | [兼容性对照](bench/parity/) · [基准复测](bench/README.md) |

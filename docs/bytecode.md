# 命令行、字节码与部署

[返回首页](../README.md) · [运行源码](#运行源码) · [发布字节码](#发布字节码) · [查看字节码](#查看字节码) · [查看宿主的执行计划](#查看宿主的执行计划) · [格式与解码限制](#格式与解码限制)

用 [`ixgo2`](../cmd/ixgo2/) 编译源码、运行脚本或检查字节码。仅需部署预编译程序时，使用 [`ixgo2run`](../cmd/ixgo2run/) 或直接调用 [runtime](../runtime/)。示例命令均在仓库根目录执行。

只运行可信来源的脚本和字节码。普通程序和类项目统一使用 `.ixb` v1，发布清单的 `schema` 和 `format` 均为 1。读取时检查格式版本、整数位宽和内容校验和。校验和可以发现损坏，无法验证来源。ixgo 与 ixgo2 的字节码格式互不兼容。

文件头由 `IXG`、一个二进制版本字节（`0x01`）、一个字节的整数位宽（32 或 64）和正文的 SHA-256 校验和组成。浮点与复数字面量分别保存完整的 IEEE 754 位模式。类项目在正文中保存方法入口、实例类型、字段槽和分组原型。裁剪入口时会保留并重排这些方法。旧格式或字长不匹配时，请用目标运行时对应的编译器从源码重新生成镜像。

## 运行源码

命令行支持目录、`.txtar` 归档和同包源码文件。目录和归档默认加载 Go 包，`-xgo` 选择 XGo 入口。显式列出文件时，用扩展名选择语言，`.xgo` 和 `.gop` 可以混用。

```sh
go run ./cmd/ixgo2 run -xgo -tags demo path/to/module
go run ./cmd/ixgo2 build -xgo -o app.ixb path/to/module.txtar
go run ./cmd/ixgo2 main.xgo helper.gop
```

目录和归档中的 Go 文件按目标平台和 `-tags` 筛选，跳过测试文件。同一次编译的本地依赖沿用这些标签。显式列出的 Go 文件按清单编译。

默认执行 `main`。用 `-func` 指定其他无参数函数。`-budget` 分别限制包变量初始化、每个 `init` 和入口函数的字节码数。

```sh
go run ./cmd/ixgo2 -func Run testdata/images/main.go
go run ./cmd/ixgo2 repl -xgo -e 'println [1, 2, 3]'
```

无参数启动 Go 交互环境。用 `:xgo`、`:go` 在同一会话中切换语言，`:inspect 名称` 查看符号，`:source` 查看 Go 声明，`:reset` 清空会话。XGo 模式用官方前端处理表达式、语句和普通函数，类型和导入沿用 Go 语法。已有变量不会随输入重新初始化。类项目仍从宿主入口加载。

## 发布字节码

编译工具和运行时可以放在同一 Go 模块的不同入口中。部署端只需导入 `github.com/joeykchen/ixgo2/runtime`，无需构建标签，也不会引入 `compiler`、`go/parser`、`go/types` 或 XGo 前端。

```sh
go run ./cmd/ixgo2 build -o app.ixb testdata/images/main.go
go run ./cmd/ixgo2run -func Run app.ixb
go run ./cmd/ixgo2 run -func Run app.ixb
```

两个运行命令都应输出 `42`。`ixgo2run` 与 `ixgo2 run` 共用字节码加载、预算检查和调用逻辑。

### 编译、保存与加载

代码中的 `ixgo2` 指 `github.com/joeykchen/ixgo2/runtime`。对已编译的 `*ixgo2.Program` 调用 `ixgo2.MarshalBytecode`。加载时直接链接寄存器字节码，保留源码位置、初始化函数和闭包描述。缓存中不包含脚本源码或实例的运行状态。

新编译的镜像只保存保留函数和调试引用用到的文件，按首次引用顺序分配位置。复用 XGo 导出缓存不会带入其他项目的文件表。保存前后的文件名、行列号和行指令保持一致，跨镜像比较位置时使用解析后的源码位置，原始 `token.Pos` 数值可能变化。完整重存已加载的镜像会沿用原文件表。

镜像按首次引用顺序存储调试签名，同一声明的后续调用点只写入序号。记录支持基础类型和参数、结果均为基础类型的定长函数签名，保留参数名、位置和 `byte`、`rune` 的拼写。按入口裁剪时只写入保留函数的记录。查询名称或寄存器无需构造 Go 类型对象，首次通过 `compiler.Object` 查询某项声明时才恢复该对象。

```go
data, err := ixgo2.MarshalBytecode(program)
if err != nil {
    return err
}
loaded, err := ixgo2.LoadBytecode(data)
if err != nil {
    return err
}
instance, err := loaded.New()
if err != nil {
    return err
}
// 在 instance 上 Bind 脚本入口。再次调用 loaded.New() 可独立初始化。
```

若脚本使用外部绑定，用 `ixgo2.LoadOptions` 传入当前宿主配置。也可沿用编译时的 `compiler.Options.LoadBytecode`。

```go
options := ixgo2.LoadOptions{ExecutionTracker: tracker}
loaded, err := options.LoadBytecode(data, bindings)
```

`LoadOptions` 还支持 `ScalarType`、`StructType` 和 `ScopedExits`。具名结构体需要保留原有包路径、类型名、导出字段顺序、类型和标签。宿主可以更换函数实现、输出目标和变量地址，须保留符号名、签名和 `Procedure.MaxArgs`。加载时采用新绑定声明的 `HostEffect`。普通选择器和 `go:linkname` 别名分别使用 `LinkBinding.Default` 与 `Target`。缺少必要绑定或签名不符会在加载时报错。每次 `New` 独立初始化脚本，显式传入的同一宿主变量仍会共享。

加载时还会核对宿主函数与回调中具名标量的底层类型、具名结构体的字段顺序、名称、类型与标签。仅更换同签名、同布局的函数实现无需重新编译。

加载时会重新绑定宿主并验证记忆化计划。运行中的协程、迭代器进度、宿主对象地址和记忆化结果不会写入文件。跟踪器和 REPL 状态可能阻止导出，此时仍可继续使用原程序。

### 在多个宿主间复用编译结果

同一个宿主需要独立的脚本状态时，重复使用 `program.New()` 即可。若宿主函数捕获了具体对象，可以用 `ixgo2.NewTemplate(program)` 一次性保存私有镜像。模板可并发使用，不保存原宿主的闭包。每次 `Link` 都检查新的绑定并创建独立的 Program，直到调用 `New` 才执行初始化。

```go
tmpl, err := ixgo2.NewTemplate(program, "Step")
if err != nil {
    return err
}
for _, obj := range objects {
    p, err := tmpl.Link(ixgo2.LoadOptions{}, ixgo2.Bindings{"move": obj.Move})
    if err != nil {
        return err
    }
    inst, err := p.New()
    if err != nil {
        return err
    }
    if _, err := inst.CallOnce("Step"); err != nil {
        return err
    }
}
```

不指定入口名称时保存完整程序。编译后的常量值保持不变。项目应按源码、平台、构建选项和绑定声明复用模板，常量或声明变化后重新编译。

### 裁剪入口与运行时

入口固定时可调用 `ixgo2.MarshalEntryPoints(program, "main", "Tick")`。列出宿主会按名称调用的所有入口，缺少指定函数时返回错误。导出会保留初始化函数、可达代码、闭包、动态方法、反射和宿主可见类型表引用的函数。反射表可能保留没有直接调用的函数。需要开放任意入口时继续用 `ixgo2.MarshalBytecode`。`ixgo2.BytecodeImports(data)` 可在构建期列出外部符号，类型注册和可选优化所需的额外绑定仍由宿主提供。

`MarshalEntryPoints` 和 `Publish` 同时裁剪 `Instance.BindCallback` 使用的签名表，保留可达函数和闭包的回调参数，以及这些参数依赖的嵌套签名。例如，只有 `Install(f func(int) int)` 声明了这个回调参数时，单独发布不依赖 `Install` 的 `Run` 后，宿主无法再绑定 `func(int) int`。需要这个签名时，将 `Install` 一并列为入口，或用 `MarshalBytecode` 保存完整程序。

[账单示例](../examples/objects/) 只发布 `Attach` 和 `Bill`。镜像、绑定和加载选项相同时，宿主只需加载一次，再用 `ixgo2.Instantiate` 为每个客户创建独立实例。`Attach` 只调用一次，`Bill` 绑定后可以重复调用。示例中的 `BenchmarkInvoiceStartup` 对比三种方式下处理首笔账单的成本。

用 `ixgo2.ExplainEntryPoints` 查看每个函数首次被保留的原因。它复用发布时的遍历，不执行脚本或编码镜像。需要统计方法包装函数及其来源时，可以按根分类。

```go
rows, err := ixgo2.ExplainEntryPoints(program, "main", "Tick")
if err != nil {
    return err
}
roots := make([]string, len(rows))
wrappers := make(map[string]int)
for id, row := range rows {
    roots[id] = row.Reason
    if row.Parent >= 0 {
        roots[id] = roots[row.Parent]
    }
    if row.MethodWrap {
        wrappers[roots[id]]++
    }
}
```

报告下标对应裁剪后的函数编号，`OriginalID` 对应输入程序的函数编号，`Name` 可能重名。`Instructions` 统计原始指令条数，镜像还包含类型和调试信息。`Parent` 为首次引用它的函数在报告中的下标，根节点为 -1。先按传入顺序记录入口，再记录初始化和类型元数据，最后逐批扫描指令与字面量。改变入口顺序可能改变首次归属。一个函数可能存在其他引用，因此某类函数的数量不能直接预测删除该类引用后的裁剪效果。

| `Reason` | 首次引用来源 |
| --- | --- |
| `entry`、`init` | 指定入口、包初始化 |
| `export.method`、`export.listed`、`export.site` | 宿主类型的方法、列出的方法包装函数、函数结果绑定 |
| `receiver.method`、`receiver.listed` | 可见接收者的方法或包装函数 |
| `reflect.invoke`、`reflect.factory`、`reflect.wrapper`、`reflect.target` | 反射调用、函数工厂、方法包装函数和目标 |
| `instruction.call`、`instruction.defer`、`instruction.go`、`instruction.closure` | 直接调用、延迟调用、任务、闭包指令 |
| `literal.closure`、`literal.dynamic`、`literal.listed`、`literal.method`、`literal.reentry`、`literal.factory` | 函数字面量、动态类型方法、包装函数、方法、回调、工厂 |

嵌入浏览器时，在自己的入口中从 JS 或资源取得字节并调用 `options.LoadBytecode(data, bindings)`。用 [ixgo2gen host -runtime](../cmd/ixgo2gen/README.md#ship-a-bytecode-runtime) 将源码声明和运行时绑定生成到独立的包中，可单独选择 `ixgo2_noreflect`。

| 构建标签 | 作用 | 使用条件 |
| --- | --- | --- |
| `ixgo2_noreflect` | 关闭宿主反射调用和原生类型的方法枚举，保留脚本方法表。生成器根据镜像选择反射查询和常量解码器 | 函数表工厂使用 `BindTable`。混合回调等宿主函数需要内置或[静态适配器](bindings.md#绑定函数) |
| `ixgo2_nomemo` | 移除递归记忆化缓存和快照 | 未启用 `Memoize` 且镜像不含活动缓存计划 |

两个标签可以组合。启用 `ixgo2_nomemo` 后，运行时会拒绝带有效记忆化计划的镜像，避免改变指令预算。

手写 `ixgo2_noreflect` 播放器加载含脚本反射查询的镜像时，需导入 `_ "github.com/joeykchen/ixgo2/runtime/scriptreflect"`。如果编译时启用了 `ExposeMethods` 且镜像向宿主公开常量声明，还需为这些声明导入 `_ "github.com/joeykchen/ixgo2/runtime/exactconst"`。普通字面量不需要解码器。生成的播放器、编译器和 `ixgo2run` 已自动处理这些依赖。

```sh
go test -run '^Test(PackageBoundaries|BytecodeRuntime)$' .
GOOS=js GOARCH=wasm go build -tags ixgo2_noreflect -trimpath -ldflags="-s -w" -o ixgo2run.wasm ./cmd/ixgo2run
```

## 查看字节码

`dump` 直接读取可信的 `.ixb` 文件，列出入口、外部符号、源文件、函数、指令和字面量。查看时无需源码或宿主绑定，也不会运行初始化函数或脚本。

```sh
go run ./cmd/ixgo2 dump app.ixb
go run ./cmd/ixgo2 dump -func Run app.ixb
go run ./cmd/ixgo2 dump -func '#0' app.ixb
go run ./cmd/ixgo2 dump -html app.ixb
```

`-func` 按函数名片段区分大小写筛选，也可以用 `'#编号'` 精确定位函数或闭包。`PC` 是函数内从零开始的指令序号，`Wire` 是镜像中的操作码编号，`D A B` 是原始操作数。右侧标注调用目标、跳转位置、有符号立即数和可用的源码位置。

文本默认输出到终端。`-html` 在镜像旁生成 `app.ixb.html`，可离线搜索函数、文件和指令，点击调用目标跳转。两种格式都可用 `-o 路径` 指定文件，或用 `-o -` 写到标准输出。

## 查看宿主的执行计划

`build -plan` 用命令行宿主重新加载刚生成的镜像，保存静态执行计划。`dump -plan` 可将同一份计划叠加到文本或离线 HTML 报告中。

```sh
go run ./cmd/ixgo2 build -o app.ixb -plan plan.json testdata/images/main.go
go run ./cmd/ixgo2 dump -plan plan.json -func '#0' app.ixb
go run ./cmd/ixgo2 dump -plan plan.json -html app.ixb
```

嵌入方应使用目标宿主的绑定和优化选项加载最终发布的字节码，再导出计划。整个过程无需创建实例或运行脚本。

```go
func exportPlan(w io.Writer, image []byte, opts ixgo2.LoadOptions, bindings ixgo2.Bindings) error {
    p, err := opts.LoadBytecode(image, bindings)
    if err != nil {
        return err
    }
    snapshot, err := ixgo2.SnapshotPlan(p, "my-host")
    if err != nil {
        return err
    }
    return json.NewEncoder(w).Encode(snapshot)
}
```

按入口发布可能会裁剪函数并重新编号。计划按镜像中的函数编号排列，查看器先核对镜像标识、编译目标和函数表，再筛选函数。镜像正文保存编译时选源的 GOOS/GOARCH，目标随镜像重载、裁剪和再次保存。更换宿主绑定后重新导出计划。改变选源平台需要重新编译。

HTML 的 Overview 显示当前报告内的静态重写数量。搜索 `word` 或 `slot` 可以筛选帧类型，也能搜索 `closure captures` 等原因。实际执行次数和耗时需要运行时采样。

[`p.ExplainPlan()`](../internal/engine/optimize.go) 返回各函数的静态执行计划。调试回调和指令预算可能影响实际执行路径。

| 字段 | 如何读 |
| --- | --- |
| `Frame` | 作为入口时使用 `word` 标量帧或 `slot` 通用帧 |
| `SlotReason` | 影响帧选择的条件。遇到被调用函数名时，可沿调用链继续检查 |
| `EntryGuard` | 保留标量帧的入口条件，`panic` 或 `literal_host`，未命中时为空 |
| `FastPath`、`LeafReason` | 调用方可用的快捷路径，以及未能匹配[叶函数](../internal/engine/leaf.go)的原因 |
| `Memoized` | 链接时是否启用递归记忆化 |
| `DirectHosts`、`HostChains`、`GuardCalls` | [宿主直调](../internal/engine/host_optimize.go)、[调用链与守卫](../internal/engine/host_chain.go)命中的静态调用点数量 |
| `ReflectedHosts`、`ReflectedSites` | 普通 HOST 指令中使用反射调用的站点数、PC 和绑定名。与 `DirectHosts` 可以重叠，不包含回调和异步适配器。重新绑定后按当前适配器计算 |

详见[执行模型与优化条件](internals.md#执行模型)。

## 格式与解码限制

所有程序使用相同的文件头和字段布局。通道方向使用结构化字段。如果编译器或运行时的格式发生不兼容变更，请从源码重新生成字节码。

单个镜像最多 64 MiB，文件位置和程序数据共用 8,388,608 个节点和 512 层嵌套限制。解码按字段、切片及字符串的逻辑存储计费，上限取 256 MiB 与 `1 MiB + 64 × 镜像字节数` 的较小值。实际内存还包含链接和实例化开销。这些限制不能代替来源校验。

关于文件布局、生成器和测试样本，参见[维护字节码格式](internals.md#维护字节码格式)。

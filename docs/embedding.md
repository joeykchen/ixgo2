# 在 Go 中嵌入脚本

[返回首页](../README.md) · [编译和调用](#编译和调用) · [文件、资源和依赖](#文件资源和依赖) · [连续求值](#连续求值) · [管理实例和函数句柄](#管理实例和函数句柄) · [预算、暂停与恢复](#预算暂停与恢复) · [调试和跟踪](#调试和跟踪) · [支持范围与限制](#支持范围与限制)

Go 源码由 [compiler](../compiler/) 编译，[XGo 项目](xgo.md)由 `xgo.Host` 编译。[加载字节码](bytecode.md)可以跳过源码编译。三种入口都返回同一种 `*ixgo2.Program`，可以复用下文的实例管理、调用和调试代码。

本文用 `ixgo2` 作为运行时包的别名。

```go
import (
    "github.com/joeykchen/ixgo2/compiler"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
```

## 编译和调用

下面的代码演示如何从一组源码文件编译包，再调用其中的 `Double` 函数。

```go
p, err := compiler.CompileFiles(map[string]string{
    "main.go": "package main\nfunc Double(n int) int { return n*2 }",
}, nil)
if err != nil { return err }
instance, err := p.New()
if err != nil { return err }
double, err := instance.Bind("Double")
if err != nil { return err }
result, err := double.Call(ixgo2.Int(21))
if err != nil { return err }
fmt.Println(result.Int()) // 42
```

`Compile` 编译单个 Go 文件，`CompileFiles` 按文件名排序后编译整个包。已有语法树时，用 `CompileAST` 编译单文件，或用 `CompileASTFiles(fset, files, bindings)` 按传入顺序编译同一包的多个文件。可以复用同一个 `token.FileSet`，编译器会单独记录导入文件的位置。

一个 `Program` 可以由多个 goroutine 共享。每次 `New` 都创建独立的 `Instance` 并初始化脚本全局变量。外部变量和回调的共享范围由[宿主绑定](bindings.md)决定。

`Bind` 返回可复用的函数句柄。单返回值可通过 `Int()` 等访问器读取，多返回值用 `Value.Results()`。同一实例返回的非空函数值可以直接传给签名相符的 `Call` 参数。宿主和脚本共享闭包的捕获状态。

### 在编译与加载之间共享宿主配置

`ixgo2.NewHost` 校验并保存私有的基础绑定表。重复符号和格式不正确的直接方法名会返回错误。`With` 返回添加了新绑定的独立宿主。

```go
host, err := ixgo2.NewHost(ixgo2.LoadOptions{}, ixgo2.Bindings{
    "twice": func(n int) int { return n * 2 },
})
if err != nil { return err }
opt, bindings, err := compiler.FromHost(host)
if err != nil { return err }
p, err := opt.CompileFiles(map[string]string{
    "main.go": "package main; func Answer() int { return twice(21) }",
}, bindings)
if err != nil { return err }
data, err := ixgo2.MarshalBytecode(p)
if err != nil { return err }
loaded, err := host.LoadBytecode(data)
if err != nil { return err }
return use(loaded)
```

XGo 宿主可用 `source, err := xgo.NewHost(host)`。两种编译入口都继承手写宿主的 `Target`，各自持有可编辑的绑定表、源码包和作用域退出规则。生成的纯播放器只携带源码指纹，需要编译框架项目时请使用生成器输出的源码包。原生变量、回调与跟踪器仍由宿主共享。若在编译副本上添加了补丁或替换了绑定，请用该副本的 `LoadBytecode` 保持配置一致。

`compiler.Options.LoadBytecode` 和 `xgo.Host.LoadBytecode` 会检查显式指定的脚本目标。XGo 的 `Frontend.Target` 和 `Options.Target` 同时设置时必须一致。未指定目标时可跨平台加载，脚本仍使用镜像中的平台常量。

## 文件、资源和依赖

### 从文件系统加载

[`fsys.Compile(root, bindings)`](../fsys/) 可从 `fs.FS` 编译 Go 项目。根目录有 `go.mod` 时，按模块路径加载实际导入的子包，各包的 `//go:embed` 相对包目录解析。子目录中另有 `go.mod` 时，该目录及其子包属于独立模块。可通过 `SourcePackage` 或 `compiler.Options.ImportSource` 提供外部源码，外部包使用自身的语言版本。没有 `go.mod` 时只加载入口包。该接口不下载外部模块。

对于内存中的文本归档，用 `fsys/txtar` 包的 `txtar.SplitFiles(data, "prog.go")` 切分文件，检查错误后再用 `files.FS()` 取得文件系统。没有文件头的起始内容会放入 `prog.go`。XGo 项目可把同样的文件系统交给 `xgofront.Config.ParseModule`，获取入口包并通过 `pkg.AST()` 查看依赖。入口需要 XGo 文件，入口和依赖目录都可混用 Go 与 XGo。

需要自定义编译参数时使用 `fsys.CompileWithOptions(root, bindings, opt)`。显式注册的源码包优先于模块目录。如果导入的显式源码包没有文件，编译器会报告该包缺少 Go 文件。入口目录缺少 `go.mod` 时，普通编译保留调用方通过 `WithModule` 提供的加载器。外部源码可由 `opt.ImportSource` 返回源码和该包的资源目录，返回三个 `nil` 让内置加载器继续处理。

命令行工具需要向磁盘写入字节码和诊断文件时，可用 [`fsys.GuardOutputs(root, paths...)`](../fsys/outputs.go) 先检查输出路径，再把返回的文件系统交给编译器。显式列出源文件时用 `fsys.CheckOutputs(inputs, paths...)`。两者都会检查已有文件的身份，防止经硬链接或符号链接覆盖输入。用 `fsys.PlanOutput(planPath, linked, host)` 准备可选的执行计划，再把计划、镜像、清单一起传给 `fsys.WriteOutputs`。写入前会按实际文件身份检查整批路径，包括新文件因大小写折叠或 Unicode 规范化造成的重名。写入期间应保持路径稳定。I/O 失败时，已有文件可能已部分更新。

用 `fsys.CompileTests(root, bindings, opt, driver)` 加载根目录的包内测试和外部测试包。依赖包只加载普通源码。`driver` 接收包内、包外两个导入路径并返回入口源码，缺失的路径为空字符串。传 `nil` 只初始化包。宿主负责选择测试入口，加载器不会自动发现 `testing.T` 测试。

脚本里的 `//go:embed` 由 `CompileFilesWithEmbed(files, bindings, assets)` 解析。显式传入以包目录为根的 `fs.FS`，普通 `Compile` 和 `CompileFiles` 不读取本机文件。包级字符串或字节切片可用类型定义和别名，所有模式合并后须恰好匹配一个文件。`embed.FS` 及其别名可以匹配多个文件和嵌套目录，支持 `ReadFile`。编译时保存内容，不保留输入文件系统。每个实例的字节切片和每次读取的结果都可独立修改。

### 导入内存中的包

用导入路径注册 `SourcePackage`。键为包内文件名，值为完整源码。编译器只加载入口可达的包。显式注册的源码包仍会完整进行类型检查。普通函数和方法在被引用时才编译成字节码，初始化代码和原生替换仍会完整处理。每个实例按依赖顺序初始化共享的包变量，脚本调用和宿主调用沿用同一套指令预算规则。

将具体值传给 `any` 时，编译器按接口调用、类型断言和宿主回调所需的名称与签名选择方法，包括嵌入字段提升的方法。脚本使用反射、启用 `ExposeMethods` 或在 REPL 内运行时，编译器会保留完整方法集，支持按名称查找。

```go
bindings := ixgo2.Bindings{
    "example.com/counter": ixgo2.SourcePackage{
        "counter.go": `package counter
            type Counter int
            func (c Counter) Double() int { return int(c) * 2 }`,
    },
}
p, err := compiler.Compile("main.go", `package main
    import "example.com/counter"
    func Run() int { return counter.Counter(21).Double() }`, bindings)
```

## 连续求值

```go
r := compiler.NewRepl(nil)
for _, line := range []string{"n := 20", "f := func() int { return n*2 }", "n++"} {
    if _, _, err := r.Eval(line); err != nil { return err }
}
tok, values, err := r.Eval("f()")
if err != nil { return err }
fmt.Println(tok, values) // IDENT [42 int]
```

`Eval` 接收一段 Go 声明、语句或表达式，返回开头的词法标记、按顺序排列的值与类型名，以及错误。每次输入都会重新编译已有声明。旧变量、闭包、已初始化的包和宿主绑定保存在同一会话里。脚本结构体和结构体指针通过打印逻辑显示，不会导出底层存储。无类型整数超出当前平台的 `int` 范围时保留精确值。

`r.Budget` 限制初始化和当前输入的执行。编译失败不会改变已有声明。初始化失败会丢弃新声明，已写入的旧变量和宿主副作用仍然保留。用 `r.Instance()` 访问当前状态。用 `r.Program().New()` 从声明创建新实例，只执行包初始化。首次成功求值前这两个访问器都返回 `nil`。同一会话的操作需要串行执行。

导入源码包后，可直接用 `f, err := r.Instance().Bind("repllib.Add")` 获取导出函数，再用 `f.GoFunc()` 转为 Go 函数。后续求值保留已取得的函数及其全局状态。遇到同名包时，用完整路径限定，例如 `"example.com/repllib.Add"`。

设置 `r.Options.ExposeMethods = true`，求值后用 `decl, v, ok := r.InspectSymbol("N")` 查询声明和当前值。常量返回 `constant.Value`，类型返回 `ixgo2.Type`，可用 `ixgo2.FieldType(t, 0)` 读取首字段类型。变量返回指针，函数返回可调用的 `*ixgo2.Func`。未实例化的泛型以及已撤销绑定的外部声明仍有 `decl`，此时 `v == nil` 且 `ok == false`。

## 管理实例和函数句柄

`Program.New()` 直接返回初始化完成的实例。需要在初始化前取得函数句柄或安装钩子时，先用 `i, err := p.Instantiate(cfg)` 分配全局存储，再调用 `Instance.RunInit()`。初始化代码只执行一次，遇到异常也不会重复执行已发生的副作用。

使用 `p.NewWithConfig(cfg)` 配置实例并立即运行初始化。两个配置入口都会在返回前复制参数和环境变量。显式空切片会保留空参数列表。环境变量的键不能为空或含等号，键和值都不能包含 NUL。配置只作用于实例，不写入镜像。

需要在运行中读取变化的值时，可设置 `InstanceConfig.LookupEnv`。脚本调用 `os.LookupEnv` 或 `os.Getenv` 时先查询实例的私有环境，只有键不存在时才调用宿主。私有环境中值为空的键也会遮蔽宿主值。回调返回的值不会自动缓存，返回 `false` 表示不存在。初始化代码同样遵循这套规则。

`os.Setenv`、`os.Unsetenv`、`os.Clearenv` 和 `os.Environ` 只操作私有环境。删除私有键后可再次读到回调提供的值。宿主可以只开放所需的键。未配置回调时，脚本不会读取宿主进程环境。显式替换的原生函数仍使用其注册实现。

仅需接管 `os.Getenv` 时，设置 `InstanceConfig.Getenv` 即可。这个函数也接管实例私有键的读取，`os.LookupEnv` 仍按私有环境和 `LookupEnv` 的顺序查询。显式注册的 `os.Getenv` 优先级最高。此前把 `os.Getenv` 作为普通原生函数导入的镜像也可使用实例配置。

```go
var output, diagnostics bytes.Buffer
cfg := ixgo2.InstanceConfig{
    Args: []string{"worker", "-verbose"},
    Env: map[string]string{"MODE": "demo"},
    Stdin: strings.NewReader("example\n"),
    Stdout: &output,
    PrintToStdout: true,
    Stderr: &diagnostics,
    Budget: 50_000,
    InitBudget: 200_000,
    MaxTasks: 256,
}
i, err := p.NewWithConfig(cfg)
```

脚本可以用 `io.Copy(os.Stdout, os.Stdin)` 复制输入，也可以用 `fmt.Fprintln(os.Stderr, "ready")` 写入诊断信息。未配置时，读取标准输入返回 `io.EOF`，标准输出和标准错误丢弃写入的数据。`ixgo2 run` 和 `ixgo2run` 会把命令行的三个标准流传给脚本。默认情况下，内建 `print`、`println` 和 `fmt.Print` 系列沿用程序的输出设置。

设置 `PrintToStdout: true` 后，从初始化开始，内建 `print`、`println` 和 `fmt.Print`、`fmt.Println`、`fmt.Printf` 会写入本实例的标准输出。该设置优先于 `PrintBindings` 和 `PrintAnyBindings` 的输出目标，保留它们的结构体格式化规则。宿主显式替换的函数和脚本自定义函数仍按原定义执行。标准错误不受影响。短写会返回 `io.ErrShortWrite`，`fmt` 函数返回已写字节数和错误，内建打印遇到写入错误会触发 panic。

实例直接使用宿主提供的 `io.Reader` 和 `io.Writer`，多个实例共用同一对象时由宿主协调访问。脚本的 `Close` 只关闭当前实例的对应标准流，宿主仍负责释放底层资源。同一文件的副本共享关闭状态，关闭后再次操作会返回 `os.ErrClosed`。对零值文件、空指针或错误方向的操作会返回 `os.ErrInvalid`。

同一实例的多个句柄共享全局变量，宿主需串行访问。`Abort` 可以跨协程调用。执行期间再次对同一 `Func` 调用 `Call`、`Resume`、`Cancel` 或 `Release`，以及对活动实例调用 `RunInit` 或 `RunMain`，都会返回 `ErrBusy`。宿主函数可以同步调用该实例的其他句柄。

只调用一次的工厂函数可以用 `v, err := i.CallOnce("NewGame")`。每次调用都会执行函数，参数、返回值和 `os.Exit` 行为与 `Func.Call` 一致。遇到 `ErrYield`、`ErrBudget` 或 `ErrWouldBlock` 时，`CallOnce` 先取消挂起的调用，再返回原错误。需要恢复执行时用 `Bind`。

用 `f.Release()` 解除空闲句柄对实例和闭包的引用。重复释放安全，所有指向同一句柄的引用再调用或恢复都会得到 `ErrReleased`。其他绑定和已存入脚本的回调独立有效。正在执行或暂停的调用会返回 `ErrBusy`，需要先完成或取消调用。

## 由宿主驱动重复事件

能在当前调用中等待下一帧或输入的宿主可以使用 `Runner.Bind`。它在注册时验证入口和签名，返回的函数保存绑定时的设置，可反复调用。每个事件在首次触发时分配调用栈，之后保留一个空闲栈供复用。等待或执行宿主方法时可同步重入，重叠调用各用独立栈。仍需串行访问同一实例。

```go
runner := ixgo2.Runner{
    Instance: i,
    Budget: 50_000,
    Wait: func(reason error) error {
        if reason == ixgo2.ErrWouldBlock {
            return reason
        }
        return waitNextFrame()
    },
}
step, err := runner.Bind("Step")
if err != nil {
    return err
}
value, err := step(ixgo2.Int(1))
```

示例里的 `waitNextFrame` 由宿主提供，返回 nil 时继续执行，返回错误时取消本次调用。省略 `Wait` 会取消挂起的调用并返回原始暂停错误。若调度器需要先返回事件循环、稍后显式恢复，请用 `Instance.Bind` 取得独立句柄。参见 [SPX 事件接入示例](../examples/spxv4/attach.go)。

## 预算、暂停与恢复

`InstanceConfig.Budget` 设置每次调用和恢复的默认指令数，零值使用 `DefaultBudget`。`InitBudget` 分别限制包变量初始化和每个 `init` 的指令数，零值沿用 `Budget`。两个字段都不接受负数。给 `Func.Budget` 赋值后，每次 `Call` 或 `Resume` 最多执行相应数量的字节码。这个预算只统计解释器指令，无法限制编译时间、宿主函数耗时或内存占用。

如果事件循环在多次调用间共享一个时间片，可以传入同一截止时间 `f.CallUntil(deadline, args...)` 或 `f.ResumeUntil(deadline)`。每个调度分片开始前检查时间，截止时以 `ErrBudget` 挂起。已经开始的分片和同步宿主调用可能超时。指令预算仍生效，通道阻塞会返回 `ErrWouldBlock`。下次恢复时可传入新的截止时间，也可直接使用 `Resume`。

| 函数返回 | 含义 | 宿主的下一步 |
| --- | --- | --- |
| `err == nil` | 入口正常返回 | 读取结果，检查是否还有协作任务 |
| `ErrBudget` | 本次指令预算耗尽或已到达分片截止时间 | 分配下一个时间片并调用 `Resume` |
| `ErrYield` | 脚本调用了 `runtime.Breakpoint` 或宿主提供的 `ixgo2.Yield` | 在宿主就绪后调用 `Resume` |
| `ErrWouldBlock` | 所有任务都在等待 | 提供数据后恢复，或使用带上下文的调用 |
| `ErrBusy` | 句柄或实例仍在使用 | 等当前操作结束后再访问 |
| `ErrReleased` | 句柄已释放 | 需要再次执行时重新绑定 |

挂起期间栈帧仍然有效。决定放弃本次调用时，用 `Cancel` 释放它。

同一实例的调用仍需串行执行。原生宿主可在挂起后换线程，或调整 `runtime.LockOSThread` 的锁定层数，再调用 `Resume` 或 `Cancel`。支持脚本重入的宿主函数可能在独立的 goroutine 中执行，不保证继承调用方的 OS 线程。依赖引擎主线程的操作请交给主线程队列执行，避免主线程阻塞等待同一脚本返回。放弃挂起的调用前必须执行 `Cancel`，它会等待宿主的 `defer` 完成并释放对应的 goroutine。`Abort` 后仍需对挂起的句柄调用 `Resume` 或 `Cancel`。

用 `var stats runtime.ExecutionStats` 和 `i.SetExecutionStats(&stats)` 可按实例累计调度统计。每次派发前后复制统计值并求差。读取、清零和停用（`i.SetExecutionStats(nil)`）应在两次派发之间进行。

`SliceTime` 统计执行分片（含普通宿主调用），`WaitTime` 统计上下文等待，`CallbackYieldTime` 统计回调让出钩子。同步重入的时间只计入最内层，`stats.Total()` 返回三项之和。耗时在阶段结束时记入，单次派发的增量可能包含较早启动的工作。

若一次调用跨越多轮派发，交还控制权时可调用 `stats.SetTimingPaused(true)`，下次派发前调用 `stats.SetTimingPaused(false)`。暂停只影响三项耗时，计数、指令预算和执行截止时间继续生效。调用方必须串行操作，重复设置相同状态没有副作用。

要等待外部信号，可以用 `CallContext(ctx, args...)` 和 `ResumeContext(ctx)`。每次恢复都要重新传入上下文。虚拟机在时间片边界、宿主交回控制权时和返回结果或暂停前检查取消。上下文无法中断正在执行的普通宿主函数。如果宿主调用了取消函数，虚拟机在宿主返回后停止，不再执行脚本中的下一次宿主调用。已有写入和宿主副作用会保留。

检测到取消或超时时，调用返回相应错误，丢弃本次调用的执行栈和所有脚本任务。即使此时预算刚好用完，也无法再恢复。同步回调沿用当前调用的上下文，独立调用和后续恢复使用各自传入的上下文。

取消会等待已经挂起的同步宿主执行完自己的清理。如果宿主在此期间通过本次调用的回调再次请求执行脚本，运行时会跳过脚本，按回调的声明返回各结果的零值。宿主返回后，已保存的回调仍能以独立调用的方式运行。

用 `ixgo2.Await(start)` 将 `func()` 绑定到一个返回完成通道的宿主操作。`Await` 现在返回 `HostSpec`，曾将 `Await` 用作类型的代码需要相应调整。

### 带参数和返回值的异步调用

用 `HostAsync` 注册能交还控制权的宿主函数。下例让脚本以 `fetch(name)` 取得 `([]byte, error)`。宿主提供 `read`，在独立 goroutine 里完成工作，关闭通道后由解释器写入结果。

```go
bindings["fetch"] = ixgo2.HostAsync[func(string) ([]byte, error)](func(f ixgo2.CallFrame) {
    name := f.String(0)
    var data []byte
    var err error
    ready := make(chan struct{})
    go func() {
        data, err = read(name)
        close(ready)
    }()
    f.Suspend(ready, func(out ixgo2.CallFrame) {
        ixgo2.SetHostSlice(out, 0, data)
        out.SetError(1, err)
    })
})
```

登记 `Suspend` 后即返回。脚本收到信号或通道关闭时，完成函数在同一调用栈上执行，能读取原参数、写入结果、调用脚本回调，或再登记一次等待。每个阶段最多登记一次。等待期间其他脚本任务仍可执行。取消只丢弃尚未执行的完成函数，后台操作的取消和资源释放由宿主负责。后台 goroutine 不可保留或访问 `CallFrame`。

### 协作任务

`go` 创建协作任务，共享本次调用的预算。每个任务的调用栈默认最多容纳 8,192 帧，包括入口帧。`InstanceConfig.MaxCallFrames` 可设为 1 到 32,768，零值使用默认上限。`iter.Pull` 和 `iter.Pull2` 挂起的调用方仍占用当前任务的帧数。调整帧数不会提高寄存器或指令预算。

每个调用组的存活任务数由 `InstanceConfig.MaxTasks` 限制，包含仍在运行的入口。零值采用默认上限 1024，显式设置至少为 2，给入口和清理回调留出位置。增加任务上限不会提高寄存器和指令预算。默认在入口正常返回时清理未结束的任务。设置 `f.KeepWorkers = true` 后，入口按常规交付结果。若 `f.WorkersPending()` 为真，宿主可用 `Resume` 推进剩余任务，或用 `Cancel` 释放它们。等待宿主恢复期间，脚本不会在后台运行。同一实例中，不同调用可通过无缓冲通道交接数据，支持 `select`。交接后仍需宿主对挂起的调用执行 `Resume` 或 `Cancel`。

丢弃任务时，运行时会释放内置环境表、`sync.Map`、`sync.Pool` 和 ABI 类型缓存的内部锁。已认领的 `sync.Once` 视为完成，等待者可继续，回调即使只执行了一部分也不会重试。任务丢弃保留已经发生的写入，不执行脚本的 `defer`，也不释放脚本显式持有的锁。

### 终止与退出

`Instance.Abort()` 可从其他 goroutine 终止整个实例。运行中的脚本在宿主调用返回或下一次轮询时停止。已挂起的调用用 `Resume` 或 `Cancel` 释放。终止后，动态结果保留返回值个数，各槽为 `nil`，`GoFunc` 按签名返回零值。待活跃调用返回后，用 `RunInit()` 恢复同一实例，保留全局变量、已绑定的函数和闭包，旧的挂起任务仍会被清理。需要全新状态时调用 `Program.New()`。

直接运行程序可用 `code, err := program.RunMain()`，或用 `program.RunMainWithConfig(cfg)` 指定进程环境和预算。每次调用都创建新实例，依次运行初始化和主函数。任一阶段遇到未捕获的 `os.Exit(n)` 都会返回 `n, nil`，初始化时退出会跳过主函数。其他执行错误返回状态码 2 和错误。

需要在包初始化前安装钩子时，可将程序和配置组合成 `ixgo2.Execution{Code: program, Config: cfg, Setup: installDefaults}`。每次调用 `exec.RunMain(setup...)` 或 `exec.RunSession(setup...)`，都会先应用 `Config`，再调用 `Setup` 和本次传入的非空钩子，最后运行包初始化。前者在主函数正常返回后保留回调，后者会在返回时停用回调。设置钩子、初始化或启动失败时，已导出的回调都会停用。生成的构造器 `Instantiate(exec, setup...)` 使用相同的初始化顺序，只调用项目工厂。初始化时退出会返回 `*ixgo2.ExitError`，包括退出码为零的情况。

手动管理实例时，先调用 `inst.RunInit()`，再用 `code, err := inst.RunMain()` 执行 `main`。两者遇到 `os.Exit(code)` 都会展开 `defer`。未捕获的退出会暂停实例并设置 `inst.Exited()` 和 `inst.ExitCode()`，直到下次 `RunInit()`。即使退出码为零，`Exited()` 也会返回 `true`。正常返回、`Abort()` 和绑定调用返回的 `ExitError` 均不设置退出状态。`Instance.RunMain()` 不会隐式执行初始化，使用默认指令预算，挂起时返回错误并释放调用帧。

`Func.Call`、`Program.New` 和 `NewWithConfig` 中的 `os.Exit(code)` 立即结束当前调用，跳过 `defer`。宿主可用 `errors.As` 提取 `*ixgo2.ExitError`，其 `Code` 保留零和负数。

启用 `Func.PropagateHostPanics` 后，如果同一次调用中的任务正在展开宿主异常，其他任务执行 `os.Exit` 时也会优先向宿主传回该异常。若多个任务同时有宿主异常，优先传回最早创建的任务的异常。

脚本调用 `runtime.Goexit()` 时先逆序执行 `defer`，再结束当前任务。入口因此退出且没有可继续的任务时，宿主收到 `ixgo2.ErrGoexitDeadlock`。两项操作均由虚拟机处理，不能替换为宿主函数。初始化期间也可用 `errors.As` 和 `errors.Is` 识别退出。如果 Go 宿主回调直接调用 `runtime.Goexit()`，当前宿主 goroutine 退出时会释放未完成的解释器调用帧，允许后续复用绑定。

## 调试和跟踪

用实例的 `SetDebug` 和 `SetPanic` 观察指令和异常，用 `nil` 取消。`SetFuncHook(enter, leave)` 在进入和离开脚本帧时报告函数声明。暂停和恢复保留原帧，取消会从内到外报告退出。回调在运行脚本的调用方执行，不要重入实例。

调试位置对应 ixgo2 的虚拟程序计数器。`DebugInfo.Register()` 返回当前变量读取的帧内寄存器编号，缺少操作数或直接引用函数时返回 -1。寄存器可复用，编号只对本条指令有效。

异常回调可在出错的指令处把 `Value` 换成非空值。失败的双返回值断言会报告 `CommaOK`，不改变分支。算术错误在未被恢复时报告。[观察接口](../internal/engine/observer.go) 定义回调时机，[PanicInfo](../internal/engine/panic.go) 保存异常值和位置。

运行时直接提供指令位置、名称和寄存器查询。要读取 Go 声明，可在调试回调中调用 [`compiler.Object(&d)`](../compiler/debug.go)、`compiler.AsVar(&d)` 或 `compiler.AsFunc(&d)`。从字节码加载后，首次查询时才恢复相关的 `go/types` 对象。`d.String()` 返回名称，`compiler.DebugString(&d)` 格式化声明或表达式。

在当前任务的调试回调中或暂停后，`f.Stack()` 返回从内到外的独立快照。栈顶指向下一条指令，调用方指向调用点。任务结束或取消后快照为空。`PanicInfo.Message()` 和 `PanicError.Message()` 只给出异常文本。`PanicError.Value` 保留脚本传入的原值，包括 `panic(nil)` 的 `nil`。此时脚本中的 `recover()` 仍会得到非空的 Go 运行时错误。

### 跨实例跟踪

在 `compiler.Options` 或 `ixgo2.LoadOptions` 中设置 `ExecutionTracker` 可以跨实例跟踪源码位置。字节码只保存源码位置，不保存跟踪器或回调。加载时指定的新跟踪器会逐次观察递归调用，即使原程序启用了记忆化。用 `NewExecutionTracker(notify, ExecutionOptions{TrackStack: true})` 创建跟踪器。默认按文件和行去重，`ReportRepeated` 保留同一行的连续指令。`Filter` 决定哪些源码位置进入快照，`Stack` 按最内层在前排列。

事件的 `GoroutineID` 标识逻辑任务。同步嵌套调用共享标识，暂停后换线程恢复也保留原标识。并发或重入时，按任务忽略 `Sequence` 小于等于已处理序号的事件，收到 `Clear` 后移除当前位置并保留序号。跟踪器的 `Close()` 清空活动位置并永久停止跟踪，脚本和宿主回调仍然可以执行。未配置跟踪器时无需查询协程标识。

## 支持范围与限制

### 类型和语言特性

Go 入口支持跨包和同包多文件、初始化、多返回值、闭包、结构体与方法、接口断言、部分指针和泛型实例化，以及 `defer` 和 `recover`。切片和映射可以嵌套或递归引用。映射支持不同宽度的数值、非空接口、结构体、函数和通道值。以 `reflect.Type` 等接口为键时，实际键值须可比较。包含脚本引用的容器保留在脚本中。直接返回的结构体、脚本指针和非空接口仍保留在脚本中。通过 `any` 的具名结构体绑定见[类型绑定](bindings.md#具名类型)。具名标量默认导出底层 Go 值，按需通过 `ScalarType` 绑定宿主类型。

默认按当前工具链检查 Go 源码。迁移旧模块时，可使用 `compiler.Options{UseModuleVersion: true}` 调用 `fsys.CompileWithOptions`、`fsys.CompileTests` 或配置 `xgo.Host.Options`，也可运行 `ixgo2 build -modversion -o app.ixb .`。目录或 `.txtar` 内的 `go.mod` 决定本地包的语言版本。没有模块或 `go` 指令时仍使用当前工具链。内置库和显式 `SourcePackage` 使用自身的语义。

启用后，Go 1.21 及更早版本的 `for` 和 `range` 在不同迭代间共享 `:=` 声明的变量。Go 1.22 起每次迭代各有一个变量。使用 `=` 的循环总是复用原变量。文件级 `//go:build go1.22` 可在旧模块里启用新语义。重新构建镜像后，加载时保留编译选定的语义。

使用 Go 1.27 或更高版本构建解释器后，可使用提升字段的字面量初始化、更多泛型函数推断情形，以及具体类型上的泛型方法。泛型方法支持显式或推断类型参数、方法值和方法表达式。

`go` 启动的任务默认在单次宿主调用内协作运行，共享指令预算。`runtime.Gosched` 将执行权让给就绪的脚本任务，`runtime.NumGoroutine` 统计当前任务组中尚未结束的任务，包括阻塞中的任务。脚本支持 `select`、`sync.Mutex`、`sync.RWMutex`、`sync.Map` 和 `sync.WaitGroup`。脚本通道可传递标量、指针、接口、切片、映射、结构体、函数和通道。

`sync/atomic` 支持 `Int32`、`Int64`、`Uint32`、`Uint64` 和 `Uintptr` 的方法及对应的包级函数，也支持 `Bool`、`Pointer[T]` 和 `Value`。这些操作的原子性限于同一任务组中的脚本协程。宿主线程之间的同步仍由宿主负责。

`iter.Pull` 和 `Pull2` 可以在产出值时单独保存执行栈，后续的宿主调用可继续迭代或停止。普通后台任务不会随迭代器保留。

对局部的 `next, stop := iter.Pull(seq)` 或 `iter.Pull2(seq)`，建议紧接着写 `defer stop()`。两个函数都只在本函数直接调用时，编译器可以确认生产者属于这个调用。消费者被取消时，运行时会清理停在交值处的宿主和内部锁，跳过脚本的延迟调用。局部 `var` 声明也支持这种用法。

把任一函数存入其他变量、传给其他函数、交给新任务或在闭包中捕获时，运行时会保留停在交值处的生产者。跨调用持有迭代器时，请保存并显式调用 `stop`，或将序列读取完毕。

### 内置库和标准库

宿主可通过 [Bindings](../runtime/host.go) 注册函数、常量、变量和源码包。导入时按需加载已注册的符号和 [内置脚本库](../internal/stdlib/)，包括 `io.ReadAll`、`io.ReadFull`、`io.ReadAtLeast`、`bytes.Equal`、`bytes.Buffer`、`bytes.Reader`、`strings.Builder` 和 `strings.Reader` 的部分读写方法。内置 `hash/maphash` 可对可比较的脚本值做哈希。内置 `math/rand/v2` 支持 PCG、脚本自定义的随机源及有界整数采样。

`fmt` 的 Print、Sprint、Fprint 系列和 `Errorf` 支持动态格式、索引、宽度、精度和 `[]any...`。脚本顶层参数的 `Error`、`String` 和 `GoString` 在原调用栈上执行，受指令预算控制。展开参数不会被改写。`%T` 保留脚本类型，`%p` 使用进程内的标识值。嵌套结构按可投影的字段布局输出，暂不支持自定义 `fmt.Formatter`。要让内建 `print`、`println` 输出结构体，可显式使用 `PrintAnyBindings(w)`。

`time` 提供实时时钟、日期解析与格式化、时长运算、`After`、`Sleep`、`Tick`、`NewTimer` 和 `Timer.Stop`。`Tick` 的间隔非正时返回 nil 通道。

`context.WithValue` 可包装脚本自定义的父上下文。`context.WithoutCancel` 保留父上下文的值，清除截止时间、取消信号和错误。`WithCancel`、`WithDeadline` 和 `WithTimeout` 支持内置上下文、`Done()` 返回 nil 的父上下文，以及将 `Done` 和 `Value` 委托给同一内置上下文的包装器。父上下文若自建非空的取消通道，直接派生取消会触发 panic。宿主定时器不会回调脚本。

默认情况下，每个实例的 `os.Args` 初始为 `[]string{"main"}`，环境变量初始为空，读写只影响该实例。标准流支持 `(*os.File).Read`、`Write` 和 `Close`，默认不继承宿主进程的标准流。脚本不能通过 `os.Open` 打开本机文件。`log.Fatal`、`Fatalf` 和 `Fatalln` 经脚本的 `fmt.Print` 输出消息，再以退出码 1 终止脚本。

编译目标默认为执行编译器的宿主平台。切换目标时设置 `compiler.Options{Target: compiler.Target{GOOS: "js", GOARCH: "wasm"}}`，命令行使用 `ixgo2 build -goos js -goarch wasm -plan plan.json -o app.ixb .`。目录选源、Go 和 XGo 中的 `runtime.GOOS`、`runtime.GOARCH` 与构建报告使用同一目标，不随进程的 `GOOS`、`GOARCH` 环境变量切换。目录构建关闭 cgo，跳过导入 `"C"` 的 Go 源文件。`CompileTests` 遇到导入 `"C"` 的测试文件会报错。可使用 `BuildTags` 或 `-tags` 加标签。显式文件列表仍按调用者给定的文件编译。

目标不改变脚本的 64 位字长、镜像格式或原生绑定的运行环境。镜像保留编译时的目标平台及常量，构建报告和 `dump` 从镜像读取目标。加载时不能切换目标。`runtime.NumCPU` 反映执行宿主信息。`GOMAXPROCS` 的值只在实例内读写，初始为 1。调整该值不会改变宿主调度器，脚本仍按协作方式执行。

### 内存和回收

有多个存活任务时，脚本调用 `runtime.GC` 会先让出执行权，使其他任务有机会释放引用。调用者恢复时完成回收，再执行下一条指令。回收并不保证终结器已执行完毕。

`runtime.ReadMemStats` 读取宿主 Go 进程的整体统计，无法用于单个脚本的内存计费。字节切片长度上限为 32 MiB。字节数组的长度受 24 位编码限制，最多为 16,777,215。

`weak.Make` 和 `weak.Pointer.Value` 可弱引用脚本对象。支持对部分脚本分配的对象、字段及非空数组使用 `runtime.AddCleanup`，通过 `Cleanup.Stop` 停止尚未调度的清理。回收时间由 Go 决定，宿主回调只发送通知，脚本清理由实例继续运行时调度。宿主原始指针和部分数组内部地址仍受限。

脚本可对同一实例内独立分配的局部变量、`new(T)` 和 `&T{...}` 创建的对象调用 `runtime.SetFinalizer(p, fn)`，支持普通对象和有独立、非零大小存储的标量数组。回调只接受一个类型严格匹配的 `*T` 参数，返回值会被丢弃。传入 `nil` 可取消注册，带有函数类型的 nil 仍会注册。宿主的 GC 回调只把对象送回实例，脚本回调由虚拟机按预算执行。完整数组经弱引用恢复后，与原指针共用同一份终结器注册，可通过任一指针取消。注册外部指针、字段地址和不支持的存储会报错。

对有终结器、清理回调或弱引用的结构体和记录数组，取出内嵌数组的切片或元素地址后，虚拟机会保守地保留外层对象，直到本次调用结束或取消。跨调用继续使用切片或元素地址时，请同时保留原结构体指针。释放时机由回收器决定，宿主停止推进实例后不保证回调继续执行。

### 反射和指针

Go 脚本可用 `runtime.Caller` 和 `Callers` 查看虚拟调用栈。`runtime.Stack(buf, true)` 还会列出当前任务组中其他存活的脚本任务。`runtime/debug.Stack()` 只返回当前任务的栈。任务编号在组内有效，栈中省略实参值和宿主调用帧。

`reflect.ArrayOf`、`MapOf` 和 `StructOf` 会复用程序中的无名类型。涉及脚本自定义类型时，需要编译时已有对应的布局。其余可用原生反射构造的类型，每个实例最多登记 1,024 种，达到上限后可复用已登记的类型。动态数组和结构体的单个值大小上限为 32 MiB，动态切片和映射还会按元素大小检查容量。

反射支持部分类型、字段和方法查询，可按名称或索引路径更新可设置的字段。支持标量写入、`SetBytes` 和 `SetZero`。脚本序列支持创建、切片、追加、复制和交换。可对可设置的切片使用 `SetLen`、`SetCap` 和 `Grow`，扩容仍受元素数和存储槽位上限约束。映射支持读写、删除和遍历。可用 `reflect.Value.SetIterKey` 和 `SetIterValue` 将当前键值写入可设置的变量。`DeepEqual` 可比较带循环引用的脚本对象。反射通道收发与 `Select` 复用脚本调度。

`Convert` 和 `CanConvert` 共享类型判定，支持仅字段标签不同的结构体、兼容指针和函数签名、切片到数组或数组指针等转换。转换切片时还会检查实际长度。脚本结构体与动态原生结构体之间转换时，私有字段及无法共享底层存储的引用仍受限。宿主可以直接绑定 `reflect.TypeOf`，也可提供返回 `reflect.Type` 的无参函数或单个 `any` 参数的函数。可查询原生方法元数据，未开放任意原生方法的反射调用。`reflect.Value.Call` 和 `MakeFunc` 共用脚本指令预算。实例间不能借用反射值改写对方的脚本对象。

`unsafe` 仅处理能验证来源和范围的脚本存储。支持同一表达式内的指针往返转换、`int` 和 `byte` 切片视图及字符串视图。数值或布尔字段的类型和顺序一致时，结构体可以通过指针共享底层存储，字段名和标签不影响转换。`unsafe.String` 保存文本快照。指针运算超出可证明的范围会失败。

单独转换为 `uintptr` 时，脚本获得与 `%p` 一致的不透明标识。标识不保活对象，也不表示宿主地址或对象间的字节距离。常量 `uintptr(0)` 可转换为空指针。其他整数或保存后的标识不能还原为指针。

### 在脚本初始化前核对发布清单

发布端和加载端各自用本地绑定配置 `runtime.Host`。发布时 `Inspect(data)` 返回已链接的程序和可用 JSON 保存的 `Manifest`。加载时解析清单，调用 `Load(data, manifest)`。两步都不会执行脚本初始化。加载端应独立指定入口与目标，避免从清单推断宿主要求。

```go
host, err := runtime.NewHost(runtime.LoadOptions{}, bindings)
if err != nil { return err }
host.Contracts = adapterRevisions
host.Entries = []string{"main"}
host.Target = "js/wasm"
program, err := host.Load(data, manifest)
```

用 `ixgo2gen host -runtime` 生成的子包提供 `NewHost()`，自动配置目标、绑定、退出规则、适配器版本和默认入口。`Inspect` 和 `Load` 优先使用显式指定的 `Entries`，否则由本地的 `DefaultEntries` 根据已链接的程序确定入口。用 `host := player.NewHost(ext.ExtensionSpec())` 安装生成的运行时扩展。手写适配器用 `map[string]uint64` 指定版本。链接时显式版本优先，零值可屏蔽默认版本。生成的 `BindingContract(name)` 对只读表执行二分查找。需要完整副本时可用 `maps.Collect(BindingContracts)`。清单的 JSON 编码用十进制字符串保存非零版本，避免 JavaScript 将 64 位整数舍入。每次 `Inspect` 或 `Load` 对同一符号最多查询一次 `DefaultContract`。下次加载会根据当前宿主重新查询。

同一份绑定用于多个项目时，使用生成的 `publisher := player.NewHost()`。默认配置复用只读绑定。扩展按 `Extensions`、`Registrations`、`Contracts` 的顺序应用于私有配置。发布端调用 `pub, err := ixgo2.Publish(program, publisher)`，保存 `pub.Data` 和 `pub.Manifest`，执行计划取自 `pub.Linked`。播放器使用自己的配置调用 `publisher.Load(data, manifest)`。发布和校验都不会启动脚本。

将 `pub.Manifest` 保存为 JSON 后，播放器可直接从可信的 `fs.FS` 读取两个文件。下面的 `bundle` 指 [runtime/bundle](../runtime/bundle/)。

```go
reader := bundle.NewJSONReader(publisher.Load)
program, err := reader.Open(dir, "report.ixb", "manifest.json")
```

默认同时要求镜像和清单。允许单独加载当前格式的镜像时，设置 `reader.LoadBytecode = publisher.LoadBytecode`。需要支持源码项目时，另设 `reader.OpenSource`，仅在两个文件都不存在时调用。文件读取、清单解析或链接失败会直接返回错误。自定义清单或需要同时核验目录的宿主可直接构造 `bundle.Reader[T]`，在 `Load` 中使用目录和两个文件的原始字节返回自己的程序类型。

采用标准发布目录时，使用 `spec := bundle.Spec{Name: "queue", RequiredTools: []string{"renderer"}}` 和 `loader := spec.Loader(publisher)`。`loader.Open(dir)` 校验 `program.ixb`、`program.ixb.json` 及约定的资源。`loader.OpenProject(dir, source)` 允许独立镜像，仅在镜像和清单同时缺失时才调用源码入口。自定义返回类型的宿主可使用 `bundle.Loader[T]{Host: publisher, Spec: spec, Wrap: wrap}`。

若外部已验证资源，使用 `loader.Load(image, sidecar)` 或 `loader.LoadFiles(files, pin)`。后者成功时从文件表移走镜像与清单。非空 `pin` 要求清单的 SHA-256 小写十六进制摘要一致，空值允许独立镜像。摘要只检测文件是否一致，发布来源仍需可信。详见 [XGo 构建示例](xgo.md)。

用 `r := bundle.Resources{Root: "templates", SkipHidden: true}` 选择资源目录。根目录的 `program.ixb` 和 `program.ixb.json` 不计入资源，子目录里的同名文件仍然校验。发布端调用 `r.Digests(dir)`，加载端调用 `r.Verify(dir, digests)`。只在外部已核对文件内容时使用 `r.Validate(digests)`，它只检查路径和摘要格式。清单格式、宿主身份和信任来源由应用决定。

每次链接都按扩展列表的顺序装配绑定。即使扩展没有提供包指纹，同一路径在列表中也只允许出现一次。`host.Clone()` 独立复制配置。要获得可编辑的选项与绑定表，用 `options, bindings, err := host.Snapshot()`，它会应用扩展并报告冲突。

直接方法的绑定和版本表共用规范名称，例如 `pkg.T.Read` 和 `pkg.(*T).Read`。同一方法重复绑定或给出互相冲突的扩展版本都会报错。清单按链接后实际生效的适配器记录调用方式，包括隐式安装的退出规则。若旧清单漏记了方法版本或把隐式适配器记成 `native`，请在发布端重新生成清单。

对可信的裸字节码，`host.LoadBytecode(data)` 检查目标平台和显式指定的入口，支持只导出库函数的镜像。`host.RunBytecode(data)` 还会在新实例中执行入口。这两个方法跳过清单校验和默认版本表的构建，带清单的镜像应使用 `Load`。

清单记录镜像格式、镜像 ID、脚本目标、入口，以及实际引用的外部符号、签名或布局、调用方式与适配器版本。手写适配器应在参数语义变化时更新对应的版本字符串。类型解析仍由链接器检查。未引用的新绑定和函数地址变化不会影响验证。应用可在外层保存工具版本、构建标签、源码与资源摘要。校验和只检查完整性，脚本和宿主绑定仍需可信。

# 执行模型与开发指南

[返回首页](../README.md) · [执行模型](#执行模型) · [源码导航](#源码导航) · [维护字节码格式](#维护字节码格式) · [复测](#复测)

本文面向解释器开发者。若要分析脚本为什么选择某条执行路径，可先[查看宿主的执行计划](bytecode.md#查看宿主的执行计划)。

## 执行模型

[XGo 前端](../xgofront/) 将独立的 `.xgo`、`.gop` 文件和类项目降为 Go AST，后续使用与 Go 文件相同的类型检查、字节码编译和执行入口。类项目通过 `xgo.Host` 进入同一编译器。框架决定构造对象、调用入口和分发事件的时机。

Go 编译器按首次遇到的顺序[加载依赖](../internal/gofront/packages.go)。多个文件、补丁和初始化列表可以重复导入一个包。每个包只入队一次，每个导入方仍保留自己的依赖边。例如 A 和 B 都导入 C 时，加载器只读取一次 C，初始化时 A 和 B 都要等 C 完成。仅含原生绑定的包也会标记为可达，供[宿主注册](../compiler/imports_reflect.go)筛选符号。

Go 和 XGo 框架共用 [短路条件编译](../compiler/stmt.go) 和 [寄存器虚拟机](../internal/vm/)。每条指令占 8 字节，包含操作码和三个 16 位操作数。编译器对类型已知的数值选择整数或浮点指令，动态值在运行时检查。寄存器保存在 Go 切片中，执行不依赖本机机器码生成。

源码编译和字节码重载都在绑定宿主、确定记忆化资格后进入 [planExecution](../internal/engine/optimize.go)。链接器先在调用图上传播帧布局并标记可合并的复制，再识别作用域退出、叶函数和宿主适配器，最后优化调用点。先确定所有被调函数的执行方式，调用者写在被调函数前面也能取得相同的计划。原始指令和调试位置保留在程序中，只有需要专用指令的函数才会分配额外的指令切片。

函数体与 `select` 分支直接保存 [VM 指令](../internal/vm/code.go)。[镜像链接层](../internal/engine/opcode.go)只接受基础指令与已注册的序列操作。仅用于执行计划的合并指令不能写入镜像。调整可发布指令的编号时须升级镜像版本。

### 寄存器与标量帧

编译器在表达式结束后回收临时槽。多重赋值、调用参数和返回值使用的连续整数槽按长度复用，保留嵌套调用中仍然有效的值。

ixgo2 在编译和重载时分析直接调用关系。若整条调用链都没有捕获或记忆化，且每个函数的参数、返回值、指令和宿主适配器均支持标量布局，`Bind` 使用 8 字节无指针槽。这包括多返回值、跨函数调用和互递归。各层有独立的寄存器区间，调用目标唯一时可复用其中的常量。需要通用布局的函数及其调用者使用 `Value` 槽。

在 64 位平台上，通用槽占 32 字节。整数与浮点数共用一个机器字，复数保留实部和虚部的全部位。字符串保存由 GC 跟踪的字节指针和长度。宿主需要稳定地址时，虚拟机才为浮点数、布尔值和字符串提供对应的 Go 存储。只有经链接器验证的私有变量才能跨调用复用这份存储，调用结束时会清空其中的值。

对函数入口的 `if n < 0 { panic(fmt.Errorf("bad argument %d", n)) }` 这类检查，失败分支可以直接触发 `panic`，或先调用一次宿主构造异常值。链接器确认没有其他跳转进入这段代码，且其余路径都支持标量布局后，`ExplainPlan()` 会显示 `Frame == "word"` 和 `EntryGuard == "panic"`。只有走到失败分支时才为当前帧构造通用槽。即使在宿主调用后耗尽预算，恢复时也会沿用已构造的异常值。

[取消调用](../internal/engine/scheduler.go)时先清空通用寄存器，再缩短深调用留下的活动窗口。入口和小型内联调用保留所需空间，后续递归可以复用底层切片。需要释放峰值容量时，在调用结束或取消后使用 `Func.Release`。

对于入口处的 `if n < 0 { report("negative") }`，当 `report` 是只接收一个字符串常量且无返回值的宿主函数时，链接器可以让其余标量代码继续使用 `word` 帧。此时 `EntryGuard == "literal_host"`。各实例共享只读参数，每次条件成立都会调用宿主。动态参数和有返回值的日志函数沿用原有执行路径。

### 立即数、复制与叶函数

普通 `int` 表达式 `x ± 常量` 的净偏移量在 −32768 到 32767 之间时，可直接编码到指令的 16 位操作数中，省去常量槽。记忆化分析和缓存重放都按有符号立即数读取这个偏移量。整数分支和计数循环也能将同一范围的常量直接编码到比较和回跳指令。

扩展指令时，在 [VM 操作数定义](../internal/vm/code.go)中标明每个字段的含义。规划器用 `HasRegisterB` 判断是否重映射 B。立即数和用“寄存器编号加一”保存的复制提示都不能直接当作寄存器编号。判断能否投影到叶函数时，还要检查 [`LeafOperand`](../internal/vm/leaf.go)。例如整数除法能在标量帧执行，但可能触发除零异常，不能投影到叶函数。

相邻的同类寄存器复制可以合并，省去被覆盖的写入或复制回原值的操作。跳转到第二条或预算只够执行第一条时，仍按各自的指令执行。

结构体切片的 `copy` 和容量足够的 `append(dst, src...)` 共用[按行复制](../internal/engine/storage/record.go)。先检查源和目标的全部字段。普通字段按重叠方向复制到原有字段地址，指针、切片和 map 保留引用。遇到嵌套记录或活动视图时，先把所有行的第一层字段复制到同一块临时存储，按值分离嵌套记录和视图，再逐行写回。即使两个切片通过不同视图指向同一个单元，写入也不会覆盖还未读取的值。

直接调用可以内联只读的小叶函数。重复字段加载和复制合并后，含返回在内至多 6 条指令，且不包含分支、捕获、延迟调用或可能触发异常的整数除法。预算不足或需要观察调用时按原字节码执行。用 `bench/leaf.sh` 对照原生和 Wasm 的复制、方法调用及递归开销。

### 循环内的调用与暂停

标量帧按目标函数编号查询[叶函数计划](../internal/vm/leaf.go)。一个循环里的多个直接调用可以分别匹配。每次调用先检查剩余预算，临时寄存器由本次求值独占。通用帧对只读接口方法还会检查接收者类型和方法签名。方法有分支时，按实际经过的路径扣费。

计数循环可以把计数器转为浮点数并沿前向分支连续执行算术指令。[浮点循环](../internal/vm/floatloop.go)在分支改变或预算不足时交回下一条指令的位置和剩余预算。调试器单步执行时仍能停在转换和算术之间。

[Map 遍历](../internal/engine/map_range.go)只在循环体的开销有上界且剩余预算足够时批量执行。允许展开能证明无副作用的标量调用。如果循环可能删除条目、调用宿主或暂停，仍逐项取值。

### 递归调用和记忆化

普通递归保留每层的独立寄存器和调用位置。编译器确认递归期间不会写入或泄露引用时，可以共享只读结构体。带写入的值接收者仍按值复制。普通路径上的调用和返回均计入指令预算，暂停时保留每层的位置和参数。

`compiler.Options{Memoize: true}` 在一次调用内复用纯递归结果和经过验证的状态更新，默认关闭。`MemoFields` 只记录入选方法的值接收者字段。只有通过分析的函数才安装带缓存的调用、返回和写入指令。记忆化返回在写回结果前读取调用者的参数，随后与普通返回共用退栈、写回和清理步骤。标量函数需要至少两个直接自调用点。对值接收者方法和指针更新，递归环内至少有一个函数要有两个回到环内的调用点。必要的辅助函数会一起保留，调用它们不计入分支数。编译、按入口裁剪和重载镜像使用同一套规则。裁剪会去掉失去递归调用者的辅助函数计划。若镜像请求为独立的线性递归启用记忆化，加载会报错，需要重新编译。

值接收者可以是实例化后的泛型结构体。接收者的标量字段与参数合计最多 4 项，返回值最多 2 项。无返回值的递归函数和方法可复用单个整数指针或单个字段的乘加、左移或按位更新。未读取的额外指针参数可以继续转传。只记录实际执行的操作，命中时作用于当前位置，保留暂停期间的外部修改。

缓存键按 IEEE 754 位模式比较浮点参数、接收者字段和状态快照。`+0` 与 `-0` 分开缓存，位模式相同的 NaN 可命中同一项，不同载荷互不混用。浮点加减仅在起点和增量均为整数且能证明所有中间结果都可精确表示时合并。遇到负零起点、小数、非有限值或超出精度界限时，按原顺序逐次舍入。连续八次命中但无法安全合并时，本次递归停止查询缓存。返回上层非递归调用或取消后，下一次递归会重新尝试。

分支递归可以把一个标量指针的值或同一接收者上最多四个标量字段的值加入缓存键。值结构体的嵌套字段支持最多四级选择。通过指针字段间接访问或路径过深时使用普通调用。所有调用都必须传递同一个地址。编译器从赋值或整数运算确定字段的存储类型，并把辅助方法访问的字段一并计入。

每个独立更新的字段可以选择一组操作，算术组支持加、减、乘、取负和左移，按位组支持与、或、异或、按位清除和取反。编译器按执行顺序合并每个字段的更新。同一字段跨组更新或参与其他计算时，必须保留其确切值。独立更新的字段最多四个，另有四个缓存键位置。辅助函数可接收一个只读整数指针，也可以只接收读出的值。指针所指的值使用该参数对应的键位。指向另一个字段或可能与目标重叠时，使用普通调用。

命中时按原顺序应用变换并按字段宽度截断，其他字段写回缓存的结束值，恢复至多两个标量返回值。任一组超限或无法证明安全时，使用普通调用。暂停期间若宿主改写任一字段，未完成的外层调用会放弃记录结果。多字段快照最多 8192 项，达到上限后新状态按原路径执行。

普通递归缓存最多 4096 项，命中计一条调用指令。`Resume` 保留缓存，返回、取消或异常时释放。调试、函数钩子、执行跟踪或多任务运行期间停用缓存。

## 源码导航

[compiler](../compiler/) 负责源码编译和 REPL。[runtime](../runtime/) 提供字节码加载、宿主绑定和实例调用。两条路径共用 [internal/engine](../internal/engine/) 的执行计划、调度和虚拟机。排查一次调用时，可从 `Bind` 进入 `CallContext`，再沿调度器找到 `ExecuteBatch`。若执行路径和源码不一致，先核对 `ExplainPlan` 和原始指令。

| 要查的行为 | 入口 | 独立模块 |
| --- | --- | --- |
| 源码解析、导入顺序和泛型实例 | [compile.go](../compiler/compile.go)、[imports.go](../compiler/imports.go) | [gofront](../internal/gofront/)、[typecheck](../internal/typecheck/) |
| 临时寄存器和参数窗口分配 | [registers.go](../compiler/registers.go) | [regalloc](../internal/regalloc/) |
| 寄存器活跃性与帧复用 | [opcode.go](../internal/engine/opcode.go) 为镜像校验和活跃性分析提供寄存器布局 | [plan/flow.go](../internal/engine/plan/flow.go)、[vm/flow.go](../internal/vm/flow.go) |
| 执行计划与调用条件 | [optimize.go](../internal/engine/optimize.go) 组织分析并提供 `ExplainPlan`，[leaf.go](../internal/engine/leaf.go) 判定叶函数和只读接收者 | [plan](../internal/engine/plan/) 分析调用图与指令序列 |
| 条件返回与作用域退出 | [call_guard.go](../internal/engine/call_guard.go) 判定提前返回，[scope_trace.go](../internal/engine/scope_trace.go) 追踪捕获的接收者 | [plan/host.go](../internal/engine/plan/host.go) 匹配转发与返回 |
| 槽位、数组视图与结构体快照 | [pointer.go](../internal/engine/pointer.go) 解析地址，[pointer_view.go](../internal/engine/pointer_view.go) 处理指针视图 | [storage](../internal/engine/storage/) 处理读取、写回和重叠复制 |
| Map 查询与遍历 | [map.go](../internal/engine/map.go) 处理键和更新，[map_range.go](../internal/engine/map_range.go) 计算遍历预算 | [storage/map.go](../internal/engine/storage/map.go) 执行循环体 |
| 弱引用与清理 | [finalizer.go](../internal/engine/finalizer.go) 调度清理任务，[gc.go](../internal/engine/gc.go) 在显式 GC 前检查活跃引用 | [storage/weak.go](../internal/engine/storage/weak.go) |
| 字节码读写与导入查询 | [image](../internal/engine/image/) 读写程序快照，提供离线符号查询 | [bytecode](../internal/bytecode/) 实现二进制格式 |
| 入口裁剪与保存 | [image/entries.go](../internal/engine/image/entries.go) 遍历可达函数，重排编号后只排序保留的名称 | [image_save.go](../internal/engine/image_save.go) 分批保存函数并重新检查缓存资格 |
| 镜像链接 | [image.go](../internal/engine/image.go) 组织装载，[image_symbols.go](../internal/engine/image_symbols.go) 恢复符号，[image_host.go](../internal/engine/image_host.go) 恢复宿主绑定 | [bytecode/metadata.go](../internal/bytecode/metadata.go) 校验元数据 |
| 调试事件与异常现场 | [observer.go](../internal/engine/observer.go) 分发事件，[debug.go](../internal/engine/debug.go) 生成快照，[panic.go](../internal/engine/panic.go) 保存异常现场 | [trace](../internal/engine/trace/) 管理虚拟 PC、异常栈历史和任务跟踪 |
| 实例生命周期和函数绑定 | [program.go](../internal/engine/program.go) 初始化实例，[globals.go](../internal/engine/globals.go) 扩展会话，[call.go](../internal/engine/call.go) 管理调用、恢复与取消 | [runtime](../runtime/) |
| 指令预算和任务切换 | [scheduler.go](../internal/engine/scheduler.go) 调度任务组，[channel_select.go](../internal/engine/channel_select.go) 协调多路等待 | [queue.go](../internal/vm/queue.go) 负责轮转 |
| 指令分派与调用 | [vm.go](../internal/engine/vm.go) 控制批次，[vm_calls.go](../internal/engine/vm_calls.go) 选择调用路径，[vm_slow.go](../internal/engine/vm_slow.go) 执行低频指令 | [vm/run.go](../internal/vm/run.go) 执行寄存器指令 |
| 退栈与暂停 | [stack.go](../internal/engine/stack.go) 切换协程，[frame_cache.go](../internal/engine/frame_cache.go) 处理返回和寄存器窗口复用，[defer.go](../internal/engine/defer.go) 展开延迟调用 | [trace](../internal/engine/trace/) |
| 宿主调用优化 | [host_optimize.go](../internal/engine/host_optimize.go) 分析单个适配器，[host_chain.go](../internal/engine/host_chain.go) 组合相邻调用，[host_invoke.go](../internal/engine/host_invoke.go) 执行计划 | [plan/host.go](../internal/engine/plan/host.go) |
| 宿主签名、切片共享与写回 | [host_adapter.go](../internal/engine/host_adapter.go) 绑定签名，[host_frame.go](../internal/engine/host_frame.go) 读写参数和结果，[host_window.go](../internal/engine/host_window.go) 确定重叠区间 | [host](../internal/host/) 校验签名、处理别名与元素转换 |
| 标准库适配器 | [编译器](../compiler/library.go) 维护类型和常量声明，按包索引[运行时](../internal/engine/library.go)提供的绑定和查询 | [libcall](../internal/engine/libcall/) 实现仅依赖寄存器和存储布局的适配器 |
| 反射函数签名与调用 | [编译器](../compiler/reflect.go) 收集各包的反射需求，按需生成调用和工厂适配器 | [reflect.go](../internal/engine/reflect.go) 直接读取函数签名 |
| 反射字段、访问权限和序列操作 | [reflect.go](../internal/engine/reflect.go)、[reflect_value.go](../internal/engine/reflect_value.go)、[reflect_sequence.go](../internal/engine/reflect_sequence.go) | [reflectx](../internal/reflectx/) |
| 递归调用与记忆化 | [memo.go](../internal/engine/memo.go) 决定缓存和命中行为，[memo_state.go](../internal/engine/memo_state.go) 记录和回放字段状态 | [memo](../internal/memo/) |

依赖方向由[架构测试](../architecture_test.go)检查。`image` 直接使用 `engine.ProgramImage` 的存储布局，读写时无需再复制一份记录。`engine` 负责构建快照和链接，`plan`、`storage`、`trace` 和 `libcall` 均不依赖 `engine`。需要访问实例、闭包或脚本动态类型的操作留在引擎内。

## 维护字节码格式

[镜像编解码器](../internal/bytecode/codec.go)按字段位图读写记录，保留原有类型表的索引与声明顺序。编译端通过 `go/token.FileSet.Write` 取得完整行号映射，仅在适配该私有快照时使用反射。字节码运行时使用生成的类型化代码读取文件位置和程序记录。

[迭代器使用分析](../compiler/pull.go) 会把局部且未逃逸的 `defer stop()` 标在 v9 的 `OpDeferIndirect` 上。普通零参调用的空实参窗口从 0 开始，局部停止函数从 [LocalStopArgs](../internal/engine/defer.go) 开始。该位置在旧解释器里也是合法的空窗口。运行时同时核对零参数和零返回值，避免误认普通的带参调用。标记从延迟调用记录转入执行帧，所以在 `stop` 刚入栈时耗尽预算仍可正确清理。变更调用窗口或寄存器分配时，请保留这一约定并运行 [逐指令取消测试](../tests/runtime/pull_cancel_test.go)。

[共享记录](../internal/bytecode/records.go)定义全局变量、调试引用、参数的存储布局。[生成器](../internal/cmd/imagegen/main.go)为共享记录和[程序镜像](../internal/engine/image/)分别生成独立的读写函数，让只加载镜像的程序可以裁剪写入代码，反汇编助记符由引擎提供。宿主调用只保存 `HostCall`。加载时先为所有函数建立调用表，保证工厂可以引用后面的包装函数，再按当前绑定恢复 `HostCallPlan` 的参数宽度和适配器。

同一函数中，来源相同的相邻调用可以复用宿主绑定。每个调用点仍会检查参数布局并保留自己的寄存器。不同符号分别绑定，只有 Go 函数类型和镜像签名都与前一个调用点相同时才省去再次生成签名。[解码器](../internal/bytecode/reader.go)用整数偏移量记录读取位置，避免为每个字段更新输入切片的指针。单次加载中复用最近两个字符串，字符串独立于输入缓冲区，每次读取都计入解码预算。

镜像在函数类型上保存一份反射签名，记录输入、输出和可变参数的元素类型。只查询 `NumIn` 等信息时无需生成包装函数。`Call` 和 `MakeFunc` 按需保留各自的函数体和源码位置，链接时从同一份签名构造参数和返回值的转换操作。

修改镜像字段后，在模块根目录运行 `go generate .`，用 `go run ./internal/cmd/imagegen -check` 检查生成物。只有持久化字段参与位图编号。布尔值为真和指针非空直接由位图表示，列表中的元素仍单独编码。若原有布局或指令编号发生不兼容变更，同步更新格式版本并重新生成样本。

[固定样本](../testdata/images/v10.ixb)来自[测试程序](../testdata/images/main.go)。在 64 位主机上用 `go run ./cmd/ixgo2 build -goos linux -goarch amd64 -o testdata/images/v10.ixb testdata/images/main.go` 重新生成。测试检查样本的执行结果、再次编码后的字节和按入口裁剪后的执行计划。

`FuzzUnmarshalImage` 检查数据记录的编解码往返。`FuzzLoadBytecode` 改变整数边界和宿主适配器，用编译器产生的镜像检查链接、入口裁剪和执行计划，不调用脚本入口。可分别运行下列命令。

```sh
go test -run '^$' -fuzz '^FuzzUnmarshalImage$' -fuzztime 30s ./compiler
go test -run '^$' -fuzz '^FuzzLoadBytecode$' -fuzztime 30s ./compiler
```

## 复测

`go test .` 运行跨包回归和架构测试。完整回归使用 `go test ./...`，其中 [tests](../tests/) 按前端、语言、运行时、宿主、标准库和字节码分组验证公开 API。单独运行一组可用 `go test ./tests/host`。

[架构测试](../architecture_test.go) 检查 `runtime`、`xgo/dynamic` 和 `stdlib` 在默认构建下的依赖。原生和 JS/Wasm 各用四种字节码 CLI 构建执行同一份镜像，覆盖 `ixgo2_noreflect` 和 `ixgo2_nomemo` 的所有组合。[CI](../.github/workflows/ci.yml) 还检查分配回归和两端的 [ixgo 对照用例](../bench/parity/)。

```sh
go test -race ./...
go test -run '^TestThreeWayParity$' .
go test -run '^$' -bench CostBindings -benchmem ./examples/autobind
go test -run '^$' -bench 'UnusedBindings|HostCallSites|CopyRecords|ShallowCancelAfterRecursion' -benchmem . ./internal/engine ./internal/engine/storage
GOMAXPROCS=1 GOOS=js GOARCH=wasm go test -p 3 -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./...
(cd bench/ixgo && go test -count=1 -run '^TestGoCompatibility$' -v .)
```

### 回放 ixgo 测试

[上游回放说明](../bench/ixgo/upstream/README.md) 列出输入来源、宿主注册和各类结果的含义。测试依赖在独立的 `bench/ixgo` 模块里。默认使用固定版本。切换到本地 ixgo 前，请确认其测试清单和解释器 API 符合回放要求。每次都会分别比较原生与 JS/Wasm 的源码和重载报告，并检查已通过的入口和编译基线。

```sh
unset IXGO_ROOT IXGO_SUITE
bench/align.sh
IXGO_ROOT=../ixgo bench/align.sh
```

设置 `SPX_ROOT` 可同时运行 SPX 仓库的原始项目编译、实例化和脚本校验。`SAND_ROOT` 启用固定种子的 Sand 轨迹对比。另设 `IXGO2_SPX_RUNTIME` 指向桌面引擎的绝对路径，可验证无窗口事件回调。脚本通过 `IXGO2_ROOT` 指定当前 ixgo2 检出目录，并在请求的测试被跳过时失败。

```sh
SPX_ROOT=../spx SAND_ROOT="$HOME/Downloads/sand" bench/align.sh
```

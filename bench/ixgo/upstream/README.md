# 从 ixgo 测试回放脚本

在 ixgo2 仓库根目录执行。需要 Go 1.26 和 Node。只使用可信的 ixgo 检出目录，脚本会运行其原生测试。

```sh
# 固定版本由 bench/ixgo/go.mod 指定
bench/align.sh /tmp/ixgo-pinned
# 同时切换测试输入和参考解释器，使用临时 modfile
IXGO_ROOT=../ixgo bench/align.sh /tmp/ixgo-local
# 本地分支基于固定版本，仍使用该版本的测试清单
IXGO_SUITE=pin IXGO_ROOT=../ixgo bench/align.sh /tmp/ixgo-branch
```

指定 `IXGO_ROOT` 时默认使用 `local` 清单，要求本地仓库包含 `TestScopedExit` 等新增测试。若分支沿用固定版的测试集，可显式指定 `IXGO_SUITE=pin`。此时脚本仍从本地分支加载解释器和测试源码，按固定版清单校验覆盖范围。`versions.txt` 同时记录所选清单和仓库版本。

先跑 ixgo 自己的运算符、宿主注册和 testdata 测试，再通过公开 API 分别执行两个解释器。输出目录包含版本、参考日志、原生和 Wasm 的源码与重载 JSON 及日志。每组报告在两个目标上必须完全相同。ixgo 依赖只在独立测试模块中。

每个平台的源码和重载回放都用互补的 `-skip` 和 `-run` 筛选器，将专项测试与主语料放进独立进程。源码入口为 `TestReplay`，重载入口为带 `instruction` 标签的 `TestReplayLoadedCorpus`。每个用例只运行一次。Wasm 主语料按原始顺序均分成四个连续区间，源码和重载各自使用独立临时文件。最后一个进程合并结果，校验全部脚本的数量、顺序和源码哈希，再核对覆盖基线并写完整报告。原生及直接运行单个测试时仍默认一次执行全部脚本。Wasm 源码专项会再分组，按测试名称拆成互斥的四批，每批在新进程中执行。最后一批排除前面已执行的测试，后续增加的测试也会参与回放。此前两种 ixgo 版本都曾在 Wasm 混跑中遇到 Go 堆扫描错误。进程隔离保留全部断言，底层原因仍待定位。

`test/patch` 各目录的 `TestPatch` 读取同目录的 `main.go`。扫描时按测试声明的最低 Go 版本选取原始输入。`reference-patch.log` 记录独立运行上游原生测试的结果。主报告按 `test/patch/` 路径列出这些脚本，按工具链分别使用 `testdata/required.txt` 和附加的 `testdata/required_go127.txt` 校验入口。Go 1.27 额外覆盖 JSON 文本、JSON v2、maphash 和 rand/v2。可选包按脚本导入路径独立绑定，编译和字节码重载使用相同的包集合。

运行 tpl 相关的三个补丁时，脚本通过当前模块图取得 XGo 源码路径。宿主按包提供官方的 ListOp、Eval 和 DelayValue 声明，分别验证原值传递、求值和延迟执行。

对没有入口的声明，回放可以给两个解释器附加相同的独立文件。结果名带有 `[host]` 标记。`BenchmarkExternalLayoutPaths` 和 `BenchmarkReceiverMemoLoad` 使用原测试的构造函数各生成三组完整输入，再检查每组的布局或方法调用结果。报告中的 `Raw` 保留原始片段的编译状态，`Assembled` 保存每组输入的哈希。

扫描器读取 `*_test.go` 的可解析源码常量，展开运算符、具名类型、类型转换和嵌入方法模板，读取 `testdataTests` 所列文件，按原文去重。一个测试可能对应多个脚本，同一脚本也可能被多次引用。动态拼接、测试外层断言及宿主环境无法从源码字面量完整推断。`TestReplayHost` 额外检查 5 项宿主调用轨迹。主回放为静态调用、覆盖和选择器、自定义内置函数、补丁包和子包导入恢复了测试注册环境。ixgo2 使用 `SourcePackage` 加载原始子包和包扩展，主程序及其依赖共享一次编译和同一个实例。此类结果只覆盖对应配置。原测试数、去重脚本数、入口探测数不能相加。

`TestReplayGeneratedDirectCalls` 用 ixgo 的生成绑定运行 `testdata/direct_call/cmd` 原目录，再在 ixgo2 中分别运行原始源码和绑定版本，核对加法、类型与常量检查、值和指针方法的调用次数。

`TestReplayDirectMethods` 对照五个静态与接口调用用例，核对返回值、通道写入和各方法的适配器调用次数。`TestReplayEmbeddedMethods` 还将嵌入方法的结果与 ixgo 的三种方法加载模式对照。

`TestReplayGoFuncs` 和 `TestReplayGoFuncWorkers` 用真实 Go 函数核对闭包的捕获、跨实例传递和独立任务。`TestReplayGoFuncAbort` 对照 32 种冷启动、预热和终止组合，检查已返回的元组、终止后的动态结果和类型化零值。`TestReplayDirectMethodAliases` 检查参考端的方法别名和 ixgo2 的规范键名，核对值接收者与指针接收者的调用结果。`TestReplayHostTypes` 用原测试的具名 map、带版本路径和异名包验证类型关系。以上专项与 `reference-calls.log` 中的 ixgo 原测试分开统计。

`TestReplayLinkErrors` 检查未导入 unsafe、未声明符号及重复定义的错误位置和完整文本。`TestReplayMissingSymbols` 检查缺失声明和函数体。负例保留 `rejected` 分类。`TestReplayLinkedHosts` 使用两组不同的绑定编译同一份源码，验证链接别名和普通选择器。普通回放为同一份源码选取一种注册环境。`TestReplayLoadedHostGlobals` 在两端导出后换一组函数和变量，验证普通访问、函数值和链接别名。

接收者测试沿用原测试的 `BASE` 类型替换表。5 个原始模板各保留一个源码 ID，展开成 30 个实例，共验证 5,417 组输入。单独的 `TestReceiverTemplates` 对比运算顺序、位宽、浮点位模式和 nil 异常。专项测试用 `compiler.Options.ScalarType` 和 `reflectx.NamedTypeOf` 独立创建具名类型，核对包路径、名称、底层种类和值，并检查同一程序内的类型对象复用。`TestReceiverSharedType` 显式共享宿主类型，额外要求两边的 `reflect.Type` 对象相等。`TestExecutionScalarDispatch` 验证具名接收者的接口派发仍然返回声明的普通整数。主回放只对具有可比签名的入口记录匹配。

`TestReplayPromotedInstances` 从 `interp_test.go` 的 `promotedWrapperSrc` 和 `TestInterpretedPromotedMethodSharing` 还原嵌入字段和多层指针接收者。宿主在同名类型的两个程序中分别绑定 `String`，验证相同布局、不同索引、不同偏移、正反加载顺序、并存和释放另一组方法后的结果。只对比公开的调用结果。

上游的加载参数有时来自多个源码片段。`TestAssembledInputs` 重建 `TestDescriptionPreservesFrameLayout` 的替换和追加，以及 `BenchmarkGenericUnsafeLayoutLoad` 的 1 和 100 两组循环参数。报告保留原始片段 ID，`Raw` 记录单独编译的诊断，`Assembled` 记录实际输入的哈希。匹配只说明入口行为相同，未测私有帧布局或加载速度。Go 1.26 运行 `TestReplayPreGo127`，核对结构体字面量中的提升字段和泛型函数赋值推断这两个输入的完整编译诊断。Go 1.27 起由 `TestReplayGo127` 对照执行结果。

`testdata/recover2.go` 的两个解释器都将环境变量读作空字符串，执行反射分支。若脚本请求 `runtime.Breakpoint`，测试绑定会触发异常。`TestBytecodeDeferredAndObjectEdges` 对单个标量上的视图只使用 -1、0、1 三种长度，并补测负下标、负容量和 8 层递归。两处会打印接口地址的入口逐次校验非零十六进制双字和周围输出，再比较结果。

### 常量传播测试输入

主回放逐目录读取 `transform/sccp/testdata/sccp/*/in.go`。对 15 份原始程序检查可观察行为，包括 20 项返回值、闭包、空切片遍历、接口、分支穿透与可变参数。整数、浮点和类型转换用额外的包内函数读取写入结果。整数除零、求余除零和负移位应触发相同异常。四路发送每次只让一路可写，核对每条路径收到的值和全部通道的关闭状态。这里不比较参考端的 SSA 文本。

### 动态生成与暂停行为

`sourceGenerator` 取出上游测试中构造脚本的语句，交给 ixgo 运行。两个解释器接收同一份生成结果。动态生成的函数按专项统计，不增加主回放的脚本数。

| 专项 | 核对内容 |
| --- | --- |
| `TestReplayOperatorMatrix` | 96 个一元和 2,616 个二元入口的类型与值，包括不同整数类型的移位。 |
| `TestReplayConstantMatrix` | 54 个一元和 940 个二元函数。额外文件调用原函数，并在合法的表达式中替换左右常量。无符号数取负保留动态计算。 |
| `TestReplayLayoutLoad`、`TestReplayExecutionLoad` | 每组 100 个泛型函数的两种实例化，以及 8 次和 1,100 次累加后跨 GC 存活的指针。 |
| `TestReplayLoadedFunctions` | 参考端用六种方式加载 10、100 和 500 个函数。ixgo2 从已编译的内存程序新建实例。需要 `-tags instruction`。 |
| `TestReplayLargeVariadicInitializer` | 8 组参数，最长 1,024 个。逐元素对照 Go 原生值、无类型 nil 和有类型的空指针。 |
| `TestReplayFieldAddrCache`、`TestReplayRuntimeNames` | 同一字段和交替字段的写回、旧指针别名，以及通过 `any` 返回具名结构体的值和字段信息。 |
| `TestReplayDescriptionRegisterLookup` | 读取变量寄存器不分配内存，快照稳定且不改变全局地址。 |

`testdata/required.txt` 以 `blocked:` 和 `budget:` 指定预期暂停原因。`TestReplaySuspension` 反复恢复无发送方的接收和无限循环，再取消并复用同一句柄。`TestRunContextDeadline` 单独验证超时。暂停状态不计入正常返回。

### 类型、方法与返回值

主回放使用原始声明调用普通、指针和提升方法。脚本私有地址留在 VM 内，另编译一个文件检查零大小全局的地址、字段别名和 `func(int) *int` 返回的内容。参考端直接读取返回指针。`nil` 与指向零值的指针分别比较。缺少可直接调用的包函数时，还会执行返回的 `func() int` 闭包。入口清单按套件检查重复脚本、重复入口和互相冲突的预期。

专项使用上游输入验证公开行为。以下结果单独统计，主报告保留每个源码片段的实际状态。

| 测试 | 验证范围 |
| --- | --- |
| `TestReplayTypeGraph`、`TestReplayGraph*`、`TestReplayGenericGraph` | JSON 和 Gob 类型声明往返、局部作用域、递归引用和方法绑定。此组仅检查类型声明。 |
| `TestReplayGenericMethodSet` | Go 1.27 的方法集、已实例化选择器和运行时可见性。 |
| `TestReplayMethodLifetime`、`TestReplayMethodAfterCompileError` | 释放和加载失败后的句柄与实例隔离。固定版缺少输入时跳过。 |
| `TestReplayReceiver*` | 对照方法副作用、缓存开关和原基准生成的 50、200、400 个方法。`BenchmarkReplayReceiverLoad` 单独计时加载。 |
| `TestReplayLayoutAST`、`TestReplayFieldPointer` | 对照布局值和字段写回，重复读取 AST 或暂停的调用栈，核对结果稳定性。 |
| `TestReplayXGoLookupClass`、`TestReplayXGoAutoLambdas` | 加载原项目类定义，执行 `MainEntry`。含无限循环的用例按指令预算比较输出和恢复、取消状态。 |
| `TestReplayHostTypeOf`、`TestReplayHostArrayType`、`TestReplayHostModeIdentity` | 检查宿主返回的 `reflect.Type` 和方法元数据。脚本方法仍由虚拟机执行。 |
| `TestReplayGCChannelSafepoints` | 按上游脚本生成四种通道阻塞操作，比较终结器通知及唤醒后的退出状态。 |
| `TestReplayLargeGCLivenessWork` | 复用原脚本生成循环，固定为 4,096 次加法，覆盖两种 GC 模式和两档预算。上游大函数阈值为私有常量。 |

这些专项不比较 ixgo 私有的 SSA 形状、缓存槽位和 GC 清理表。

### 多文件、回调和加载

目录加载对照 `TestRunDirAndTestPkg`、`TestLoadTestPackageXTestAndMain`，覆盖包内、包外、纯测试目录和显式入口。回调对照 `TestDeferContext`，验证挂起一个回调时其他入口能独立恢复。`TestReplayScopeBindings` 对照本地 `TestScopedExit`，检查默认绑定、关闭优化、钩子和显式替换路径。缺少原始用例的版本会记录跳过。

- `TestReplayTxtar` 对照测试表中的文件名、内容和错误。`TestReplayGoModule` 和 `TestReplayXGoModule` 读取原始归档，对照两个解释器的项目输出。`TestReplayEmbedData` 与 `TestReplayEmbedPackage` 在脚本编译和字节码重载后各跑正常预算及单步预算。
- `TestReplayCallbackFrames` 在脚本和宿主反复调用的过程中核对异常、退出和绑定复用。另由根包测试宿主 goroutine 真正退出时的帧清理。
- `TestReplayLoadedCompilerLifetime` 验证编译失败后旧程序仍可用。`TestReplayLoadedGCMetadataIsolation` 和 `TestReplayLoadedDescriptionModes` 检查生成的工作负载、闭包、不同加载选项及实例间隔离。临时指针规模固定为 1 和 4096，不依赖上游私有阈值。

### 交互输入与调用参数

`TestReplayRepl` 前缀的测试直接读取上游 `repl_test.go` 的输入表和单次求值语句，按顺序运行两个解释器。对于提供字面量结果的表，还对照原始期望值。`select` 输出的通道地址分别验证为非零十六进制。符号检查要求上游提供对应的公开接口。另有跟踪测试读取 `execution_test.go` 的开关序列。`context_test.go` 补充了会话创建和导入函数绑定。对每条输入，重新绑定的 Go 函数和首轮保留的函数都应返回原测试的结果。

主回放对可变参数、命名容器、数组、通道和宿主回调使用独立输入。可变参数覆盖 nil、空切片和多个值。回调另核对调用轨迹和异常。无法直接跨宿主边界的参数由辅助 Go 文件构造，例如数组指针的有类型 nil。原脚本保持不变。出现重复脚本 ID 或已锁定脚本中的重复入口名会使基线检查失败。

### XGo 原文对照

`bench/align.sh` 把依赖包的导出数据路径写到临时清单，原生和 Wasm 通过 `IXGO_XGO_EXPORTS_FILE` 读取同一份清单。手动运行时也可用 `IXGO_XGO_EXPORTS` 传入多行 `包路径=文件路径`。未设置时跳过 `TestXGoFrontend`。

`TestXGoFrontend` 直接读取原始 XGo、GOX 和 GSH 脚本。先逐字核对生成的 Go，包括行号指令。仅补上生成器的固定头部，并统一返回值中 `interface{}` 和 `any` 的写法。然后将独立生成的语法树交给 `compiler.Options.CompileAST`，按连续和单步两种预算与 ixgo 回放原始 Go 期望文件的结果比较。`TestIoxLines` 保留原脚本的空读取器，预期双方都触发相同异常。

`TestReplayXGoPackage` 和 `TestReplayXGoFS` 从原测试提取文件名和源码，核对包、语法树、文件和生成源码。磁盘目录仅移除 `//line` 中的临时目录前缀。枚举时对照含声明的文件，参考端会另列空文件。另测缺失文件、空包、编译失败后重试、导入缓存、独立包注册和项目类识别。自定义内建只在使用它们的回放上下文中启用。

`TestReplayTPLModes` 对照补丁导入和运行结果。静态加载使用内存中的导出数据，复用上下文连续编译运行十次。`TestXGoBuiltinTypeIdentity` 检查 `typeof` 的类型身份、种类和名称。

GSH 用例在编译时读取真实包类型和原始补丁声明，执行时双方都使用记录调用的宿主，不启动进程或读取系统环境。测试涵盖 `@patch`、合并到原包与未引用补丁的情况。

`TestReplayXGoDQL` 用两个前端分别编译原始查询，核对输出 `echo`、`print`。适配器使用真实 XGo 编码与 DQL 库，把有限节点集转换成切片。尚未检验无限迭代器的惰性行为。

### 指针、接收者和异常

普通回放用同一组输入生成值和指针参数。每次执行使用新的指针存储，核对返回值、调用后的指针内容和异常。切片和数组结果也参与比较。以下专项重现原测试的参数和宿主行为，独立于普通回放的状态。

- `TestReplayAccumulators` 检查重叠地址、同一参数的别名、字节溢出、浮点位模式和多参数递归。深度 4097 来自两套上游测试实际传入的参数。只核对可观察结果，未检查 ixgo 的内部缓存命中率或容量。
- `TestReplayRecursiveAccumulators` 读取原始 `testdata/fibish/uglyfib.go`，按上游的 4 个入口、100 组正常及别名输入核对所有指针写入，另测 4 组允许空指针的调用与 8 次重复异常。仅对照外部可观察的行为。
- `TestReplayIntegerLoads` 核对整数边界和原基准的两种输入。固定版本缺少对应测试文件。`TestReceiverPointerAndShift` 核对指针因子、动态移位和未执行的负移位。具名标量同时核对包路径、类型名和底层位宽。
- `TestReplayInstructionHooks` 和 `TestReplayPanicDelivery` 对照错误位置、异常替换、回调先后和恢复结果。两种解释器的内部指令不同，不要求单步事件数量或程序计数器相同。
- `TestReplayInstructionValues` 比较原始通道、映射、指针副作用及数组空指针。`TestReplayZeroSizeGlobals` 分别验证各全局变量的地址身份。`TestReplayAppendLengthOverflow` 使用真实的最大长度零大小切片。
- `TestReplayReflectionOnlyGenericMethod` 在宿主中查找并调用提升的泛型方法。固定版本没有这个用例。`TestReplayExternalLinkFunctions` 检查源码包、宿主覆盖、优先级及缺失符号的诊断。
- `TestReplayFibish` 读取 `testdata/fibish` 的整数、函数参数、float32、float64 四个原始文件。按上游 `TestInterpreterMemo` 的 0 到 20 共 84 组输入比较双返回值及其类型，对照两边开启和关闭记忆化的结果。另用 ixgo2 缓存路径核对 `TestInterpreterMemoInput40` 的四组预期双返回值。函数参数用例在 ixgo2 中单独编译上游的入口辅助函数，不计入大输入性能验证。

### 宿主和包的验证范围

- GSH 脚本在两端使用同一份记录调用的源码包，比较参数、调用顺序及补丁输出。不会启动命令或读取本机环境变量。`TestReplayGshPatch` 还单独调用补丁库。
- `TestReplayBigRat` 运行原测试生成的 Go 源码，使用实际的 `math/big` 和 `ng` 运算。`TestReplayTPLList` 使用 XGo 的 TPL 解析器，只适配原例的一条列表规则和 `Token.Lit`，回调在脚本栈上执行。
- `TestReplayLinknameWithoutObjectResolution` 在关闭 AST 对象解析时核对函数、变量和链接目标。原始输入缺少目标包。专项测试还会对照同一份 AST 的完整诊断，确认两端都在 `p.f` 的声明处报告缺少函数体。
- `TestRunContextDeadline` 单独核对一秒超时、参考退出码和取消后的栈状态。普通回放不阻塞宿主，因此将该脚本记录为 `blocked`。`TestConcurrentScriptDeadlines` 同时启动 20 个独立实例。
- `TestReplayOpenSession` 比较主函数返回后的回调结果和任务释放顺序。`TestReplayTrackerSession` 还检查主函数返回后的工作协程位置、保留回调的独立事件和关闭后的静默行为。
- `TestChannelAllocationLifetime` 使用原脚本的真实内存阈值。参考端在创建上下文时开启 GC 跟踪，任一方打印异常诊断都会使测试失败。
- 终结器用例检查字段取址后接收者可回收、小对象的独立值、切片仍存活时的大数组及清空后的回收。脚本必须正常结束。运行时不会在 GC 线程上执行脚本。

### 宿主可见行为

- 主回放为只含声明或未实例化泛型的脚本添加同包探测文件，入口带 `[host]`。原文件与脚本 ID 保持不变。两端执行常量与全局读写、按包路径引用同名常量、递归指针、提升方法和泛型类型断言。`TestReplayWireValues` 另核对预期元组，验证同名局部类型相互隔离。`TestBytecodeTypesUnsupported` 的探测仅执行合法的具体实例，未实例化声明的编码拒绝仍由 `TestReplayGraphValidation` 检查。
- `TestReplayNamedBindings` 和 `TestReplayConstantKinds` 核对根包常量、别名、全局写入、函数查询。`TestReplayGlobalAddress` 对照全局变量的地址查询与双向读写，`TestReplayRootCallers` 还检查运行前取得的切片指针能读取运行后的数据。`TestReplayPrivateMethodType` 和 `TestReplayEquivalentMethod` 覆盖未导出类型的导出方法与并发首次查找。`TestReplayMethodFrameReuse` 验证重复调用的结果，根包另测帧复用与清理。
- `TestReplayReplInspect` 逐条运行本地 ixgo 的三组 REPL 输入，核对声明、全局地址、常量、脚本与外部函数、开放泛型、具体别名及撤销宿主绑定后的查询结果。固定版缺少该接口。
- `TestReplayStackSnapshots` 在独立文件里构造可暂停的回调，检查两个同一行暂停的调用独立恢复、四层递归和快照生命周期。同时核对活动帧和过滤后的源码栈。
- `TestReplayPanicInfo` 从上游测试读取 Go 1.26 及以上版本的模板与输入表，核对 8 个动态样例的载荷和异常事件。非空复合对象只显示类型，省略地址。
- `TestReplayLoadedCorpus` 使用同一套输入、宿主配置和两档预算。ixgo2 导出成功后只运行重新链接的程序，既对照 ixgo，也逐入口核对原有源码报告。导出失败记为 `unsupported`，编译失败记为 `rejected`。任何编译成功的输入在导出或加载阶段失败，都会导致测试失败。`bench/align.sh` 逐字节比较源码、重载、原生和 Wasm 生成的四份报告。报告写入 `loaded-native.json` 和 `loaded-wasm.json`。脚本可展开为多个程序，程序数和脚本数分开统计。
- `TestReplayLoadedStreamReader` 对照读取结果和回调次数。`TestReplayLoadedStreams` 使用公开的默认适配器执行原脚本，未替换 ixgo 内部的私有方法表。
- 带 `instruction` 标签的重载专项在两端各自导出并加载，覆盖闭包、接口、三代重导出、调试位置、公开符号等。原生跨进程专项让独立子进程分别导出和加载，避免先前测试的 REPL 注册影响导出。加载进程只接收两份字节码。JS/Wasm 在内存中加载。方法释放等仍使用 ixgo2 内存程序作为对照。ixgo2 释放单个空闲句柄后返回 `ErrReleased`，ixgo 清除方法表后调用旧方法会 panic。两种字节码格式互相独立。
- `TestReplayReceiverScripts` 为原始方法构造接收者，检查结果、字段和打印。私有方法及泛型布局通过额外的同包文件调用，入口标记为 `[host]`。原脚本保持不变。`TestReplayPrivateMethodReflection` 使用原始跨包提升用例核对接口私有方法的反射签名和调用限制。ixgo 的反射路径可能返回两个同名方法中的任一包路径，ixgo2 单独断言接口声明所在包。`TestReplayLoadedDebugAndPositions` 核对赋值后变量的值及相对声明位置，原测试中依次读到 40、42、42。

调用栈回放覆盖 `runtime.Caller` 和 `runtime.Callers`。原脚本自行断言恢复后的函数名、次序、文件和行号。报告对两侧打印的栈执行相同的解析，校验 PC 和函数指针格式，保留所有帧名和脚本文件行号，省去进程地址、运行时内部源码位置和私有字段。`TestReplayRootCallers` 同时检查新 goroutine 的 `main.work` 只出现一次。

### 源码位置和任务生命周期

- `TestReplayTrackedPositions` 和 `TestReplayTrackingHosts` 对照 ixgo 的实际行序列、过滤和跨解释器恢复。`TestReplayExecutionStackWaitsForOwnPosition` 让同一宿主依次调用两个回调，核对尚未产生可见位置的帧不会进入源码栈。
- `TestReplayTrackerReentry`、`TestReplayTrackerInFlight`、`TestReplayTrackerConcurrentClose` 和 `TestReplayTrackerLateCallback` 按上游断言复现重入、延迟通知、多个同时活动的调用以及关闭期间的清理顺序。序号只在各自会话内比较。
- `TestReplayProgramEntry` 在源码和字节码实例上分别执行 7 段原脚本。比较连续调用 `RunMain`、`Abort` 后再次调用、`RunInit` 恢复后的退出码、错误状态和 `ExitCode`。
- `TestReplayTrackerUnwind` 比较五种退出路径的报错状态、退出码和最后两个事件。`TestReplayTrackerGoexit` 还检查清理函数的源码行、参数和最终清除。ixgo2 在最后一个脚本任务退出时向调用方返回 `ErrGoexitDeadlock`，宿主协程由调用方管理。
- `TestReplayInterfaceDiagnostics` 对照 nil 接口调用和类型断言的事件顺序及位置。`TestReplayEmbedPackage` 从测试目录读取完整的嵌入资源工程。

测试集中包含 `inspect` 包时，使用 ixgo 的 REPL 导入原包并核对 `Host` 和 `Double` 的实际返回值。

`TestReplayBuildTags` 从原始 `testdata/msg` 按默认标签和 `msg` 标签选取源文件，分别核对两个入口，再交叉标签核对失败路径。`TestReplaySliceToArrayPointer` 按原测试对当前 Go 版本适配错误文本，主报告仍保留未适配字面量的 panic。`TestReplayGCRecoveredNamedResults` 额外开启 ixgo 的 GC 模式检查恢复后的命名数组结果。

`TestReplayArguments` 通过额外的参数构造文件调用原脚本，核对 `strings.Reader` 和 `bytes.Buffer` 的读取结果、两组回调的参数序列，以及有值和关闭通道的接收结果。主回放另用真实宿主对象直接调用 `Read(io.Reader)`，`TestReplayExternalReader` 逐次核对读取的内容和 9 次方法调用。

`TestReplayFileMode` 单独调用两个原始脚本的 `New()`。ixgo 从宿主读取返回对象的 `String()`。ixgo2 的脚本结构体保留在虚拟机中，测试另编译一个只读文件，从脚本内断言接口并调用提升方法。两者均与标准库 `fs.FileMode(11).String()` 核对，不测宿主反射方法表或缓存使用量。

`TestReplayEmbedErrors` 对照原始 `embed_test.go` 中的六个编译负例，以选定测试目录为包根，逐项核对文件、行列和错误原因。这六例在主报告中仍属于 `rejected`。`TestReplayEmbedData` 单独对照字符串和字节切片的正向初始化。`TestReplayEmbedPackage` 在 ixgo 中运行原始 `testdata/embed` 项目，并将同一套源码和资源交给 ixgo2，按普通和单步预算对照 `embed.FS.ReadFile`、目录匹配和具名类型的反射操作。

通道接收测试先调用原脚本的 `Run` 来创建和关闭全局通道，再检查其他入口。另测未初始化时的挂起行为。对 `TestPanicPreserved`，参考端按原测试先调用 `transform.Transform` 再执行，校验除零和负移位的异常。

普通回放优先调用 `main`。库片段选用签名可构造的包函数，使用相同的标量、指针、切片、通道和读取器样本。每轮重建可变参数，检查指针、切片内容和通道剩余队列及关闭状态。每个入口都重新初始化，两次 ixgo2 调用分别使用普通预算和每次恢复一条指令，按顺序比较有类型的返回值、输出、panic 负载。初始化限制 20 万条指令。执行时分别按 20 万条和 1 条恢复，单次调用的累计上限均为 800 万条指令，以覆盖并发递归用例。仅编译、通道等待、参考端失败、预算耗尽、编译拒绝均不计入匹配。匹配 panic 表示样本触发了同一异常。

`testdata/required.txt` 用源文本 SHA-256 的前 20 位及入口名锁定已对齐行为，叹号标记 panic。单独的 `-` 表示只要求编译通过，覆盖没有可验证入口、等待通道、预算耗尽和参考端出错的脚本。新增执行对照后将其替换为实际入口。源码与字节码共用同一份清单。所有编译成功的脚本都要求可重载，清单不接受跳过导出的标记。两版本共享的用例用 `both`，各自特有的用 `pin` 或 `local`。更新脚本或增加已验证的入口时，核对两份报告的 ID、来源和结果再更新清单。运算符模板独立校验。新差异、已验证脚本消失或改为拒绝都会导致失败。设置 `IXGO_STRICT=1` 可要求所有脚本都取得可验证结果，当前仍有缺口。

### 迭代器

`TestReplayIterPull` 读取上游 `cmd/ixgotest/_data/iter/pull_test.go` 里的 12 项测试。脚本用简单的测试对象记录子用例，比较值、耗尽、停止、重入、panic 和 Goexit。脚本协程使用独立调用栈，宿主 goroutine 数量只在原生 Go 测试中检查，见 `reference-iter.log`。

`TestReplayIterProtocol` 另测已经启动的生产者、保留的 yield 和停止后的返回值。生产者调用自己的 stop 会使参考端的宿主 goroutine 挂起。这两项使用独立进程测得的结果，另外 8 项每次都与 ixgo 对照。

### 递归与记忆化

`TestReplayMixedState` 回放 `TestInterpreterReceiverMixedAdditive` 的 80 组负载。原脚本同时更新六个字段，覆盖窄整数溢出、普通赋值和复合赋值，逐项对照源码和字节码重载的八个返回值。`BenchmarkReplayMixedState` 使用同一脚本及深度 12。

`TestReplayBitwiseTree` 对照 11 种整数类型下的按位更新、只读指针转传和辅助函数调用，检查源码与重载后的结果。

`TestReplayPointerOperand` 使用 `TestInterpreterReceiverAffinePointerOperand` 的 9 组输入，对照带有只读整数指针和具名 `int16` 返回值的递归脚本。`BenchmarkReplayPointerOperand` 将递归深度提高到 12。

`TestReplayNestedState` 回放 `TestInterpreterReceiverFloat32AndNested`，逐位检查嵌套字段上的负零、NaN 及浮点数。另按 `TestInterpreterReceiverAffine` 的四种整数宽度回放互递归赋值表，涵盖负数、溢出及字节码重载。`BenchmarkReplayNestedState` 同时测量 ixgo、ixgo2 和重载后的深度 12 调用。

`TestReplayShiftTree` 对照 `interp_memo_test.go` 的左移、取负、动态移位计数和跨方法位运算。它覆盖 11 种整数类型、负移位异常及未执行的分支，检查深度 12 的四个脚本能在开启记忆化时以不超过 10,000 条指令完成。`BenchmarkReplayShiftTree` 使用同样的输入，计时前核对 ixgo、ixgo2 源码和重载版的所有返回值。

`TestReplayMemoReceiverOrder` 取自 `TestInterpreterReceiverFloatingArithmeticOrder`，逐项检查两个字段的浮点运算顺序。`TestReplayMemoStateMatrix` 组合记忆化开关、源码与重载、不同预算并检查连续调用。`TestReplayMemoConcurrent` 检查独立实例并发运行时状态隔离。

`TestReplayLoadedRecursiveOperands` 复用同一绑定，依次执行深度 300、2 和 400，保留不同奇偶输入的双返回值，核对复数、缓存开关和混合类型返回。6 个原始参考用例单独运行，日志为 `reference-recursive.log`。

`TestReplayReceiverFallback` 对照生成脚本里的别名和不能复用的递归更新。`TestReplayReceiverState` 和 `TestReplayNumericState` 覆盖标量写回、浮点位模式、双返回值和算术异常。重置状态的两个基准单独报告，避免将重复子树的收益外推到普通调用。

在仓库根目录执行以下命令。参考端仅在独立的 `recursion` 测试中导入 ixgo 的记忆化插件。不要把它与 `instruction` 的常规回放放在同一进程做性能对比。

```sh
cd bench/ixgo
export IXGO_TEST_ROOT="$(go list -m -f '{{.Dir}}' github.com/goplus/ixgo)"
export GOMAXPROCS=1
go test -tags recursion -run '^TestReplay(Recursion|MemoEffects|MemoByteOverflow|NumericState|ReceiverState|MemoStateMatrix|MemoConcurrent|MemoReceiverOrder|ShiftTree|NestedState|MixedState|PointerOperand|BitwiseTree)$' -bench '^BenchmarkReplay(Recursion|NumericState|ReceiverState|ReceiverOrder|ShiftTree|NestedState|MixedState|PointerOperand|BitwiseTree)$' -benchmem -count=3 ./upstream
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -tags recursion -run '^TestReplay(Recursion|MemoEffects|MemoByteOverflow|NumericState|ReceiverState|MemoStateMatrix|MemoConcurrent|MemoReceiverOrder|ShiftTree|NestedState|MixedState|PointerOperand|BitwiseTree)$' -bench '^BenchmarkReplay(Recursion|NumericState|ReceiverState|ReceiverOrder|ShiftTree|NestedState|MixedState|PointerOperand|BitwiseTree)$' -benchmem -count=3 ./upstream
```

七段原始脚本来自 `TestBytecodeMemoRoundTrip`，另取 `TestInterpreterMemoCacheBound` 和 `fibish.go`，补测尾递归与只读值接收者。每组在计时前对照 ixgo、ixgo2 源码和加载版的结果。`TestReplayRecursion` 还会为每种配置设置单条指令预算，检查源码与加载版返回值和执行步数一致。基准中的 `ixgo2` 和 `loaded` 分别表示源码编译和字节码加载之后的调用。计时包含 ixgo 的 `RunFunc` 或 ixgo2 预绑定的 `Func.Call`，不含编译、初始化和首次扩栈。参考端关闭时传 `DisableMemo`，开启时加载插件并使用默认模式。ixgo2 通过 `compiler.Options.Memoize` 切换。整数指针和指针接收者可以按执行顺序合并同一位置的整数乘加或按位操作。浮点更新仅在能证明所有中间值都精确时合并，其他情况保留逐次舍入。`TestReplayMemoEffects` 和 `TestReplayMemoByteOverflow` 检查源码与重载程序在 10,000 条指令内的返回值及指针写入，包含上游 `uint8` 累加溢出用例和输入为 80 的双返回值递归。`bench/align.sh` 会在单独的进程运行这些检查，分别写入 `recursion-native.log` 和 `recursion-wasm.log`。

从仓库根目录运行 `go test -run '^TestRecursivePredicate' ./xgo` 检查 XGo 回调重入、暂停和取消。

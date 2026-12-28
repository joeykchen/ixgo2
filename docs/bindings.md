# 宿主绑定与对象

[返回首页](../README.md) · [绑定函数](#绑定函数) · [传值和共享存储](#传值和共享存储) · [对象和方法](#对象和方法) · [导入和扩展包](#导入和扩展包) · [作用域退出优化](#作用域退出优化)

用 [`ixgo2.Bindings`](../runtime/host.go) 指定脚本可以调用的 Go 函数、访问的变量和可导入的包。文中的 `ixgo2` 指 `github.com/joeykchen/ixgo2/runtime`。把同一套声明用于[编译源码](embedding.md)和[加载字节码](bytecode.md)。

| 需要开放的符号 | 绑定键示例 | 绑定值 |
| --- | --- | --- |
| 入口包中的函数 | `"add"` | Go 函数或 `HostSpec` |
| 导入包中的函数 | `"example.com/math.Add"` | Go 函数或适配器 |
| 宿主变量 | `"example.com/math.Scale"` | 内建标量的可写指针 |
| 具名类型 | `"example.com/math.Index"` | `reflect.TypeFor[Index]()` |
| 源码包 | `"example.com/counter"` | [`SourcePackage`](embedding.md#导入内存中的包) |
| 方法 | `"example.com/counter.Counter.Double"` | `DirectMethod` |

表中也可声明常量。已注册的标量和扁平结构体保留声明时的包路径和名称。单独注册结构体不会开放方法。普通构建中，同时注册它实现的接口后，脚本可以调用该接口中解释器支持的方法。

## 从 ixgo 迁移入口

先对原入口调用 `Instance.Bind`，再单独验证包装函数。下表使用 ixgo v1.2.11 和默认构建，入口均无参数。已有 ixgo 字节码需要从源码重新编译。

| 原入口 | ixgo 的宿主结果 | ixgo2 的行为 | 迁移动作 |
| --- | --- | --- | --- |
| `Frame() int` | `int` | 可直接调用 | 用 `Bind` 和 `Call` |
| `Frame() map[string]int` | 宿主写入对脚本可见 | `Value.Interface()` 返回快照 | 共享写入用 `MapFromValue[string,int]`，另建实例验证隔离 |
| `Frame() ID`，其中 `type ID int` | `main.ID` | 默认返回 `int` | 需要具名类型时在编译和加载时提供匹配包路径和类型名的 `ScalarType` |
| `Frame() *int` 或 `Frame() Point` | 指针或具名结构体 | 脚本专用，绑定结果失败 | 增加 `Read() int` 返回解引用值或字段 |
| 使用 `abi.TypeFor[int]()` 的 `Frame() bool` | `bool` | 注册 `compat/abi.Bindings()` 后可调用 | 对已知类型使用 `TypeFor` |
| 使用 `abi.TypeOf(42)` 的 `Frame() bool` | `bool` | 编译拒绝 | 动态类型查询需独立适配 |

用 `go -C bench/ixgo test -mod=readonly -tags=contracts -run '^TestEntry' -v ./contracts` 复测原入口、包装函数和镜像重绑。这里的分类只用于迁移检查，运行时默认值保持不变。

## 绑定函数

批量绑定可用 [`ixgo2gen init -o bindings.json`](../cmd/ixgo2gen/README.md) 生成候选清单。删去不需要的名字再生成适配器，将 `Bindings()` 传给编译和字节码加载入口。脚本能调用的函数由宿主决定。完整的 XGo 类、嵌入和延迟事件示例见 [Pulse](../examples/pulse/)。

也可直接注册 Go 函数。内置适配器未覆盖的签名会尝试通用反射调用。它支持基础标量、`any`、`error`、部分数组、切片、map 和回调。命名类型、嵌套容器和多层回调通常需要包装。`-tags ixgo2_noreflect` 关闭通用反射调用和原生宿主方法发现。脚本的反射查询由 `runtime/scriptreflect` 单独提供，裁剪生成器会按镜像中的查询自动保留它。显式传入的宿主原生类型在裁剪构建中不提供方法表，`NumMethod` 返回 0，`MethodByName` 返回未找到。

手写静态适配器时，`GoFunc` 提供类型，`Invoke` 读写参数和结果。[`CallFrame`](../internal/engine/host_frame.go) 只在本次调用中有效。需要延迟调用时，保存回调或函数句柄，不能保存整个调用帧。`Effect` 默认未知，带脚本回调的绑定必须保持此默认值。

```go
bindings := ixgo2.Bindings{}
bindings["add"] = ixgo2.HostSpec{
    GoFunc: (func(int, int) int)(nil),
    Invoke: func(f ixgo2.CallFrame) {
        f.SetInt(0, f.Int(0)+f.Int(1))
    },
}
```

静态适配器也可写成 `ixgo2.HostFunc[func(int, int) int](invoke)`。输入寄存器只读，多个实例可能共享它们。只向结果寄存器写入数据。

Go 后端的 `Bindings` 支持 `func(...T) T`、`func(func(int) int) int`，以及 `func(map[K]V)` 和 `func(map[K]V) int`。这里的 T、K、V 可分别取 `int`、`float64`、`bool`、`string`。

### 实例宿主上下文

同一个 `Program` 的各个实例可以持有不同的宿主对象。用 `HostFuncWithContext` 声明适配器，脚本签名只包含脚本参数和结果。下面的 `score()` 会读取当前实例的分数。

```go
type Player struct{ Score int }
bindings["score"] = ixgo2.HostFuncWithContext[func() int](func(host any, f ixgo2.CallFrame) {
    f.SetInt(0, host.(*Player).Score)
})
// 编译或加载得到 p 后，每个实例单独传入玩家。
inst, err := p.NewWithConfig(ixgo2.InstanceConfig{Host: &Player{Score: 42}})
```

`Instantiate` 在运行 `init` 前安装 `Host`，省略时为 `nil`。示例要求每次实例化都传入非空的 `*Player`。宿主对象不会被复制或写入镜像。带上下文的适配器保持默认的 `EffectUnknown` 和 `Direct: false`。如需挂起，将返回的 `HostSpec.Async` 设为 `true`，并在传给 `Suspend` 的续调函数中捕获需要的宿主对象。

### 实例级原生函数

需要保留原生函数签名，并在实例之间替换实现时，可以用 `NewInstanceFunc`。多个实例可以共享同一份代码和绑定表，宿主上下文留给其他扩展使用。

```go
score := ixgo2.NewInstanceFunc(func() int { return 0 })
bindings["score"] = score
// 使用 bindings 编译或重新链接得到 p。
inst, err := p.Instantiate(ixgo2.InstanceConfig{})
if err != nil { return err }
if err = score.Set(inst, func() int { return 42 }); err != nil { return err }
if err = inst.RunInit(); err != nil { return err }
```

在初始化前或实例空闲时调用 `Set`。传入 `nil` 可恢复默认实现。复制同一个绑定仍指向同一个函数，分别创建的同签名绑定互不影响。未设置的实例使用默认实现。

默认函数须非空且具有内置的同步寄存器适配器，例如 `func(string) string`、`func(int) int` 和 `func()`。可以用 `NewHost` 提前检查。字节码保留普通原生函数的签名，实例数据和函数值留在宿主进程。重新链接时可改用同签名的普通函数，原绑定的 `Set` 不会影响它。需要脚本回调或挂起时，使用上面的 `HostFuncWithContext`。

### 直接适配脚本声明

[DirectFunc](../internal/engine/host_direct.go) 为脚本函数声明提供显式适配。函数接收自定义标量、部分切片与通道，或由这些字段组成的结构体及其指针。直接参数也支持 `reflect.Type` 和 `go/constant.Value`，可用 `FunctionCall.Arg(i).Interface()` 读取，脚本自定义的反射类型由 `ixgo2.Type` 表示。使用 `SourcePackage` 时，以 `"包路径.函数名"` 为键绑定导出的包函数。字段按声明顺序读取，只有指针参数允许写回。`FunctionCall` 只能在回调期间使用。可变尾参作为一个切片传入。对结构体及结构体指针返回值，用 `ixgo2.Record(...)` 按声明顺序提供字段。指针结果每次分配新对象，用 `ixgo2.Value{}` 返回空指针。

返回 `*T` 的无参宿主工厂可以提供同名的函数字段表。用 `ixgo2.BindTable(makeTable)` 注册，普通构建也接受直接传入的 `makeTable`。编译与加载时仅校验字段，脚本调用时才执行工厂。字段须为支持直接适配的导出函数。实例保存自己的副本，相同宿主指针在副本存活期间保持别名。脚本替换字段不会写回宿主。

### 回调

[`fn, err := entry.GoFunc()`](../internal/engine/host_function.go) 导出 Go 函数。它共享捕获变量和全局状态，有独立调用栈，沿用导出时的预算。挂起会取消本次调用并抛出相应错误。脚本异常以 `*PanicError` 抛出，宿主异常保留原值。

`GoFunc` 支持标量、公开切片和数组、原生通道、共享映射、`any`、`error`、可变参数和多返回值。输入还支持内置标量指针、`*any` 及 `io.Reader`、`io.ByteReader`、`io.Writer`、`io.StringWriter`。数组按值传递，通道保留方向。

用 `cb, err := inst.BindCallback(fn)` 在调用时传入 Go 函数。签名须与脚本的回调参数匹配，并有直接适配器或回调适配器。[按入口发布](bytecode.md#裁剪入口与运行时)时，只有被保留的回调签名可用于绑定。检查错误后，调用 `entry.Call(cb)`，也可通过 `cb.Func()` 直接执行。绑定只属于该实例，字节码仅保存签名。

宿主函数可以混用普通参数和多个脚本回调，支持变参和多返回值。比如 `func(string, func(int) (string, bool)) (int, error)`。回调参数可为 `nil`。同步回调共享当前脚本栈和剩余预算。宿主返回后再调用保存的函数会启动独立的有界调用。不要跨线程并发操作同一实例。

静态适配器可用 `f.Action(i)` 读取 `func()`，用 `f.Condition(i)` 读取 `func() bool`。固定一到两个参数、无返回值的事件回调可用 `ixgo2.HostListener(f, i, ixgo2.Int64)` 或 `ixgo2.HostListener2(f, i, ixgo2.String, ixgo2.Any)`，转换函数须按顺序返回与脚本参数匹配的值。事件回调复用参数存储，调用结束时清除引用。这些适配器保留空回调与同步重入语义，宿主可保存函数供后续调用。`ixgo2gen` 自动选择适配器，其他签名使用 `f.Callback(i)`。

当运行时正在取消挂起的宿主调用时，宿主清理代码再调用该次注册的同步回调会直接得到声明类型的零值，脚本不会重入。清理工作请在宿主中完成。回调进入脚本时若超过 `MaxCallFrames`，脚本仍可用 `recover` 捕获。即使打开 `PropagateHostPanics`，未恢复的栈限错误也按脚本异常报告。

事件循环需要暂停或恢复脚本时，在注册函数内用 `fn, err := f.BindCallback(i)` 取得独立的函数句柄。传入 nil 回调时返回 nil 和 nil。只接受可从 Go 直接调用的脚本签名。注册返回后按 `Func.Call` 的参数和预算规则串行调用，可在让出后 `Resume`，也可 `Cancel` 后 `Release`。句柄共享捕获变量，不使用 `SetCallbackYield`。需要同步重入或结构体转换时仍用 `f.Callback(i)`。

在 JS/Wasm 上，`SetCallbackYield` 注册的函数返回 true 时，脚本会继续执行。若要给 JavaScript 任务留出执行机会，可在独立句柄返回 `ErrBudget` 时结束当前回调，在下一次事件中调用 `Resume`。不要在同步 JavaScript 回调里等待定时器。[独立回调示例](../runtime/example_test.go)在预算耗尽后只排入一次恢复操作。连续调用多次 `Resume` 会延长同一事件的处理时间，频繁排队也会降低吞吐量。可通过 JS/Wasm 的 `BenchmarkCallbackTurn` 对比首次响应、单轮最长执行时间和总耗时。

同步回调的异常经过宿主原样传回时，外层脚本仍可用 `recover()` 捕获。未捕获时，`GoFunc` 抛出的 `*PanicError` 保留原始脚本位置和异常链。宿主若改抛另一个值，`GoFunc` 会把该值直接传给 Go 调用方。

[MethodCallback](../internal/engine/host_callback.go) 为声明为 `func(any)` 的入口选择一个导出的无参无结果脚本方法。找不到匹配方法时，宿主收到空回调。

## 传值和共享存储

`ixgo2.Pointer(&n)` 直接传递内置标量的地址。多个参数可以共用地址，脚本保存的引用在暂停和恢复之间仍然有效。用 `ixgo2.AnyPointer(&v)` 传入 `*any`。传空指针时指定元素类型，例如 `ixgo2.Pointer[int](nil)`。脚本可以在之后的调用中访问同一地址，宿主需与实例串行访问。

`ixgo2.Chan(ch)` 共享元素为 `int`、`float64`、`bool`、`string` 或 `any` 的双向通道，也能传给对应的单向参数。脚本定义的具名通道在接口断言、方法调用和反射转换中保留类型与方向。`ixgo2.EmptyStructs(items)` 直接传入 `[]struct{}`，包括长度达到平台上限的零大小切片。具名空结构体仍使用脚本的结构体存储。

用 `ixgo2.Any(r)` 把宿主对象传给 `io.Reader`、`io.ByteReader`、`io.Writer` 或 `io.StringWriter` 参数。也支持具有相同方法集的接口。读写共享原缓冲区，返回字节数和错误，传入不符合接口的对象会在执行前报错。

### 映射和切片

键和值均为 `int`、`float64`、`bool` 或 `string` 的原生映射可以共享修改。通过 `any` 传递时，匿名映射保留同一张表，具名类型保留脚本身份。将映射结果直接传给 `Func.Call` 的 `...any` 参数时，宿主可共享的标量映射仍指向原表。对类型为映射的返回值调用 `Value.Interface()` 仍会复制快照。

宿主函数直接接收原映射，增删对脚本及其别名可见。要从返回值取得共享映射，使用 `ixgo2.MapFromValue[K, V](v)`。

如果只需要长度或一行，优先在脚本端取出所需数据。要保留现有的 `map[K][]T` 函数签名，可以显式注册 `EffectReadOnly` 静态适配器。键和切片元素须为支持的非复数内建标量。该路径适用于同步调用，也可在 `ixgo2_noreflect` 下使用。

```go
size := ixgo2.HostFunc[func(map[string][]int) int](func(f ixgo2.CallFrame) {
    f.SetInt(0, f.MapLen(0))
})
size.Effect = ixgo2.EffectReadOnly
bindings["size"] = size
```

`MapLen` 直接读取表长。用 `row, ok := ixgo2.HostMapRow[string, int](f, 0, key)` 只复制指定行。不存在的键返回 `nil, false`，值为 nil 的键返回 `nil, true`。宿主可留存或修改行副本，脚本数据不受影响。不要用 `CallFrame.Any` 或 `HostMap` 取出这张表。需要向脚本写回修改时使用下方的反射绑定。

### 借用宿主存储

反射适配器支持具名标量、字段全为导出内建标量的非嵌入结构体、标量及此类结构体的指针、通道和部分嵌套容器。宿主返回传入的指针时保留别名。多次返回同一个结构体指针时，脚本中的指针比较和映射查询使用原始 Go 地址。结构体字段的地址也与宿主直接返回的对应标量指针相等。解引用后按值复制的结构体有独立存储。同步回调前后会同步指针更新。`[][]int`、`map[string][]int` 等借用形参不能与回调混用。不要在宿主中保留临时引用。禁用反射时请用静态适配器。

`CallFrame.WithNative` 借用可转换的结构体、序列、标量键映射和指针，保留字段标签并在调用结束时回写。`WithNativeArgs` 让可变参数共享同一次借用。同一调用中，底层存储重叠且宿主元素类型一致的切片[共享临时存储](../internal/engine/host_window.go)，各自保留长度和容量。回调前后同步修改，宿主不能在调用结束后保留临时切片。只读编码器可用 `NativeValue` 遍历嵌套的接口值，并提供自定义方法回调。需要保留不透明句柄时使用 `CallFrame.Any`。

### 具名类型

具名标量默认按底层类型导出。可用 `compiler.Options.ScalarType` 为包级非泛型具名标量绑定宿主 `reflect.Type`。回调接收包路径、类型名和底层类型，返回同路径、同名、同种类的具体类型，或返回 `nil` 跳过。根包路径取包名。函数结果、全局变量和通过 `any` 导出的标量调用 `Value.Interface()` 时会得到绑定类型，仍可按底层类型调用 `Int()` 等访问器。若同时启用 `ExposeMethods`，通过 `any` 返回且具有导出脚本方法的接收者优先保留给 `BindMethod`。绑定不改脚本内部的类型和方法。

`compiler.Options.StructType` 可为经 `any` 传递的包级非泛型具名结构体绑定宿主类型。脚本类型不能有方法，字段须全部导出、非嵌入且使用内建标量。返回的宿主类型须有相同的包路径、名称、字段顺序和标签，值和指针均不能有导出方法。返回 `nil` 保留脚本内部表示。绑定按值复制，不改变普通结构体参数和返回值的限制。

通过 `any` 或 `[]any` 返回的 `(*int)(nil)` 等内建标量空指针及 `(*any)(nil)` 保留原生类型，可与无类型 `nil` 分辨。

`NativeStruct(sample, named)` 用脚本结构体样本生成解码所需的 Go 类型和回填函数。导出字段保留名称与标签，私有字段回填为零值。可选的 `named` 负责为结构体恢复类型名。嵌入字段和递归布局会返回错误。非结构体返回三个空值。回填时传入该 Go 类型的值，得到可交给原脚本实例的值。

### 观察脚本字段

将脚本中 `any` 字段的地址传给适配器后，`ixgo2.WatchValue[T](f, i)` 返回地址稳定的只读指针。字段值无法断言为 `T` 时，读取结果为 `T` 的零值。使用前检查返回的指针是否为 `nil`。读写应与实例串行进行。

若要在写入时收到通知，可把结构体中的 `any` 字段地址作为 `any` 参数传入，在适配器中调用 `f.WatchAny(i, observer)`。首次注册立即调用一次 `observer.Store(value)`，之后通过指针写入、交换字段和整条记录赋值都会更新观察者。复制出的记录保留当前值，观察者留在原地址。重复注册返回最初的观察者。回调须同步执行，不可重入实例。该字段一旦通过 `ScalarPointer` 共享可写地址，就不能再注册观察者，反之亦然。无效注册返回 `nil`。

对于由单一原生类型持有的 `any` 字段，[`ixgo2.ValuePointer`](../runtime/host.go) 可以在传入转换函数后共享可写存储。复制外层结构体会生成独立存储。用这种方式保留的指针仍需与实例串行访问。

对整数、浮点数、布尔和字符串字段，类挂载和 `ScalarPointer` 都共享底层类型的原生指针。比如 `type Score int16` 的字段对宿主提供 `*int16`。同一字段再次取址时返回同一指针。显式的 `ClassFields.Named` 规则优先，空规则可以隐藏具名字段。

类挂载保留字段原有的访问方式。若初始化代码已用 `WatchAny`、`WatchValue` 或 `ValuePointer` 绑定了 `any` 字段，`ClassInstance.FieldPtr` 对该字段返回 `nil`，避免写入绕过观察者或类型转换。已通过 `ScalarPointer` 共享的 `*any` 地址保持不变。

使用 `ClassFields.Named` 的 `Clone` 方法时，VM 会在挂载工作对象之前保存分组模板，再从模板复制每个成员。这两次复制都只对非零字段调用 `Clone`。例如，全零的 `[4]int` 和 `nil` 切片会跳过调用，已分配的 `[]int{}` 和 `make([]int, 4)` 都会触发调用。含指针或切片的字段应在 `Clone` 中分离可变数据，避免模板和成员共享写入。`ClassInstance.Fork` 复制已挂载的对象，始终执行已注册的 `Clone`。如果挂载后字段仍可能为零值，方法也要能处理这种情况。

## 对象和方法

### 从脚本调用宿主方法

用 [ixgo2gen](../cmd/ixgo2gen/README.md) 导出已有对象时，生成器会根据方法签名选择共享适配器。无参读取用 `BindGetter`，单个标量参数和单个标量结果用 `BindQuery`，无返回值的方法可用 `BindCommand` 系列。支持的标量包括 `int`、`int64`、`bool`、`float64`、`string` 和底层类型相同的具名类型。需要改变宽度、校验枚举或回写接收者时，生成器保留显式转换。

[`NativeHandle`](../tests/host/native_handle_test.go) 声明的方法可直接读取已挂载的接收者。每次调用都读取当前对象，重新挂载或加载镜像后无需重建脚本方法。未挂载的对象、逐步调试和剩余预算不足时仍按原指令执行。

生成器会把可直接表达的方法放进 `NativeMethodSet`。其中 `Interface` 仅公开这组方法。接口可以引用自身，只有显式列出 `XgoNative` 才会公开该访问器。接口参数通过包内的 `Unwrap` 处理，保留空接口与包含空指针的接口之间的区别。含手写逻辑的接口仍可用源码声明。

回调也可以直接接收这些接口。假设宿主适配器签名为 `func(any, string, func(any))`，`Inputs: []string{"", "Peer"}` 会把脚本方法的第二个参数声明为 `func(Peer)`。VM 在每次调用时检查非空对象，空回调和空接口保持为 `nil`。同一个回调中所有顶层 `any` 入参共用这项授权。若需要不同接口或保留部分 `any`，生成器会为该方法保留逐项转换。

[`NativeRecord`](../tests/host/native_record_test.go) 按打包函数的参数顺序和类型声明标量字段。`Inputs` 从接收者之后的第一个参数开始，空项沿用宿主签名，记录参数可以写成 `"Point"` 或 `"*Options"`。适配器接收转换后的值，空指针仍传入 `nil`。`Result` 可将单个 `any` 结果封装为本包的 `NativeValueType`。这些声明供编译器使用，重载镜像只需相应的宿主适配器和原生类型绑定。

[DirectMethod](../internal/engine/host_direct.go) 在声明方法的接收者上注册宿主实现。普通调用、提升方法、方法表达式和接口调用都能找到原始声明。`go`、`defer` 和方法值仍需要脚本方法体。目前支持非泛型方法、固定参数和至多一个结果。

接收者类型可以未导出。结构体字段须导出，第一项允许用私有 `any` 字段和 `ixgo2:"handle"` 标签保存原生对象。`MethodCall.Handle()` 读取该对象，指针接收者可用 `SetHandle` 修改。复制结构体时会复制当前引用，之后重新赋值只影响本次接收者。原生对象不写入字节码。详见[代理用例](../tests/host/handle_test.go)。

值方法使用 `path.T.M`，指针方法使用 `path.(*T).M`。绑定表、契约版本和作用域退出规则都使用相同的完整键名。

```go
// 在 Compile 前加入 bindings
bindings["example.com/counter.Counter.Double"] = ixgo2.DirectMethod(
    func(c ixgo2.MethodCall) ixgo2.Value {
        return ixgo2.Int(c.Receiver().Int() * 2)
    })
```

### 从宿主调用脚本方法

编译时设置 `compiler.Options{ExposeMethods: true}` 后，脚本可以通过 `any` 返回带导出方法的值。用 `m, err := i.BindMethod(v.Interface(), "Add")` 从同一实例取得方法，检查错误后调用 `m.Func().Call(ixgo2.Int(2))`，也可以把 `m` 作为脚本回调参数。方法保留接收者，字段仍由脚本管理。对同一实例的扁平结构体接收者，用 `field, ok := i.ReceiverField(v.Interface(), "N")` 读取直接声明的导出标量字段快照，具名字段按底层类型返回。

同一选项还支持用 `p.GetSymbol("K")` 查询源码声明的名称、包路径和种类，未实例化的泛型也可以查询。用 `p.Const("K")` 读取精确常量，用 `p.Type("T")` 查找标量或扁平结构体类型和别名。用 `i.Named("T", ixgo2.Int(40))` 构造接收者，指针使用 `"*T"`，结构体传入按字段顺序排列的 `ixgo2.Record(...)`。值类型的空结构体字段用 `ixgo2.Record()` 表示，可用于嵌入空类型后提升方法。

对已导入的 `SourcePackage`，这些查询以及 `Bind`、`Global`、`SetGlobal` 接受 `example.com/lib.X` 或唯一的声明包名 `lib.X`。重名时使用完整包路径。已有 `go/types` 方法声明时，可用 `compiler.FindMethod(i, v.Interface(), decl)` 校验接收者与签名并取得方法。

启用 `ExposeMethods` 后，`i.GlobalAddr("Counter")` 返回标量或标量切片的原生指针和是否成功。具名类型按底层类型访问。指针与实例共享存储，读写需与脚本执行串行。

## 导入和扩展包

[可选标准库](../stdlib/README.md) 由宿主按需导入。用 `maps.Copy` 合并各包的 `Bindings()`，在编译和字节码重载时传入相同的绑定。常用工具和集合操作见 [common](../stdlib/common/)，JSON 编解码见 [jsonv1](../stdlib/jsonv1/) 和 [json](../stdlib/json/)。

[compat/abi](../compat/abi/) 为导入 `github.com/goplus/ixgo/x/abi` 的脚本提供 `TypeFor`、类型标识、种类、大小、对齐及 `Escape`。类型描述由脚本持有，不开放宿主内部类型指针。

为自定义源码包增加声明时，把基础源码放进 `Bindings`，把同路径的补丁源码放进 `compiler.Options.Patches`。补丁文件可导入自己的包路径，访问已经检查过的原包。静态绑定包（如 `fmt`）也可直接用同名源码包扩展。新增符号不能覆盖已有声明。已有内置脚本的包（如 `io` 和 `strings`）暂不接受源码扩展。宿主可以提供签名一致的函数覆盖内置脚本中的导出函数。编译器保留的操作不能覆盖。传入受支持的内建标量指针（如 `*int64` 或 `*string`）可绑定可写变量，这些宿主存储在实例间共享。

[compiler.ParseLinkname](../compiler/directives.go) 可在类型检查前按源码顺序提取 `//go:linkname local path.symbol`，需要使用 `parser.ParseComments` 读取源码。编译时只链接直接导入包中的已注册符号。当前支持函数、方法与变量别名。文件必须导入 `unsafe`，编译器会检查签名和字段布局。指令不会查询进程的原生符号表。

需要给普通访问和链接别名提供不同宿主对象时，使用 [LinkBinding](../runtime/host.go) 的 `Default` 和 `Target`。若只提供 `Target`，该函数只对链接别名生效，优先于源码实现。宿主仍需提供被导入的包。要按本地声明适配私有结构体，可用 `DirectFunc`。更多用例见[链接测试](../tests/frontend/linkname_test.go)。

## 作用域退出优化

只有宿主保证整个作用域内的纯退出回调没有可观察效果时，才可配置 [`compiler.Options.ScopedExits`](../internal/engine/scoped_exit.go)。`Scope` 使用源码包函数的完整名称，或由 `Invoke` 提供宿主函数。退出绑定可用 `Method` 提供指针接收者的 `DirectMethod`，也可用 `Host` 提供签名为 `func(any, int)` 的 `HostSpec`。同一作用域可声明不同的退出绑定。脚本作用域的规则都省略 `Invoke`，宿主作用域的规则复用同一个 `Invoke` 函数值。

解释器检查捕获变量、转发调用和常量退出码。只有指定退出码保证不会返回时才能设置 `Unconditional`，此时退出后的代码不可达。对于延迟初始化的句柄，解释器只在读取同一非空字段时跳过调用。可用无副作用的 `Valid` 进一步检查句柄。

已有绑定可通过 `DefaultScopedExits(bindings, dependencies, rules...)` 声明规则，省去手动移除和重新注册。ixgo2 在链接时核对默认实现、依赖与源码包，改写后按原路径调用。脚本作用域需要镜像中对应的规则摘要和当前宿主的重新授权。来源不匹配、覆写相关绑定或镜像缺少摘要时保留原调用。

在 `ScopedExit` 中直接提供默认绑定时，显式提供同名 `Scope` 或 `Exit` 绑定会禁用相应优化。空接收者、退出前有副作用、调试、异常钩子或观察相关函数时保留完整调用。命中时只计一条调用指令，参数求值仍按原顺序计入预算。加载字节码时需重新授权。示例见 [宿主退出测试](../tests/runtime/scoped_exit_test.go)。

# 嵌入 XGo 和接入框架

[返回首页](../README.md) · [运行普通脚本](#运行普通脚本) · [前端与宿主](#前端与宿主) · [从框架生成宿主](#从框架生成宿主) · [挂载 XGo 类项目](#挂载-xgo-类项目) · [选择示例](#选择示例) · [对象接口迁移](#对象接口迁移)

普通脚本直接使用 [`xgo.Host`](../xgo/host.go)。已有 Go 框架和 `gox.mod` 时，可用 [`ixgo2gen`](../cmd/ixgo2gen/README.md) 生成宿主。两种方式都能复用 [Go 的实例调用和调试接口](embedding.md)。

## 运行普通脚本

单文件脚本可以直接调用 `xgo.Run`，文件名默认为 `main.xgo`。下例只导入一个解释器包，脚本通过宿主的 `report` 打印 `42`。

```go
package main

import (
	"fmt"
	"log"

	"github.com/joeykchen/ixgo2/xgo"
)

func main() {
	_, err := xgo.Run("report 6*7", map[string]any{
		"report": func(n int) { fmt.Println(n) },
	})
	if err != nil {
		log.Fatal(err)
	}
}
```

多次运行同一段代码时，用 `p, err := xgo.Compile(source, bindings)`，检查错误后调用 `p.RunMain()`。每次运行都有新的脚本全局变量，Go 函数捕获的宿主状态仍然共享。没有绑定时可传 `nil`。两个入口都使用普通 `xgo.Host` 的包访问规则。需要自定义文件名、类或目录时再配置 `Host`。

普通函数可直接注册。需要按寄存器读写时，用 `ixgo2.HostFunc[func(int) int](invoke)` 生成静态适配器。宿主传入的函数、变量和回调只属于当前绑定表。脚本可以在多个实例间复用编译结果。

## 前端与宿主

`xgo.Host` 将 [XGo 前端](../xgofront/README.md) 和 Go 解释器连接起来。`Compile` 接受内存文件，`CompileFS` 读取目录并按 `go.mod` 解析本地包。两者通过 `compiler.FuncSignatures(bindings)` 推导入口包的函数签名。宿主无需自己构造 `go/types` 声明或复制导入包。显式 `SourcePackage` 优先于前端选中的源码，即使绑定的是 `SourcePackage(nil)` 或空文件表，也不会回退到同名目录。其余导入交给 `Options.ImportSource`。示例见 [Pulse](../examples/pulse/)。

`SourcePackage` 直接提供已选定的 Go 文件。XGo 在降级前按导入路径选取它们，目录的构建标签只作用于从目录读取的文件。补丁使用 `Options.Patches`，补丁内自导入可访问原包。来自目录的包保留原目录供 `go:embed` 使用。框架归档和自定义导入器继续提供原生包的类型视图。

链接时会核对原生包与源码实现（含补丁）中同名公开常量的值和类型。生成器的 `literals` 可将常量转成相同值的无类型常量。框架仅绑定部分 API 时可以省略未提供的成员。即使 XGo 将数组长度等常量表达式折叠成字面量，宿主仍按原包的显式导入关系初始化依赖。模块源码、`SourcePackage` 和 `Options.ImportSource` 提供的实现遵循相同顺序。冲突时请使用同一版本的类型归档和实现重新编译。

用 `host.RegisterExtensions(spec)` 注册公开声明和实现。包路径已在声明、源码目录或绑定表中注册，或绑定键重复时，返回错误并保留原配置。检查不读取归档或调用导入器。需要覆盖时用 `AddPackage`。链接可达源码包时会核对公开常量、类型、函数和方法，以及公开签名和泛型约束引用的包内私有类型。未被公开声明引用的私有实现可以不同。

要检查或改写语法树，先用 `cfg, err := host.FrontendConfig()` 合并显式声明和绑定签名。声明冲突时会返回错误。用 `cfg.AST(files)` 获取语法树，再调用 `host.CompileAST(src)`。`CompileAST` 在类发现和 `OnSource` 回调前检查显式设置的 `Frontend.Target` 和 `Options.Target` 是否与语法树的目标平台一致。若绑定的文件或补丁与已降级的依赖冲突，链接会报错。更新依赖后需要重新降级脚本并生成新镜像。复用 `ExportCache` 时在 `WithAST` 回调内完成编译。字节码由 `host.LoadBytecode(image)` 用当前绑定重新链接。

[xgofront](../xgofront/README.md) 使用 XGo 官方前端做解析、类型检查和重载解析。框架通过 `gox.mod` 配置文件扩展名和类定义，导入类型来自宿主传入的 `types.Importer` 或 Go 导出数据。`api.zip` 内各包的 `.ixapi` 条目使用 `x/tools/go/gcexportdata` 的索引格式，保留导出声明位置。生成器和前端应使用兼容的 x/tools 版本。在线编译无须调用外部 Go 工具链。需要按编译任务决定类扩展名时，设置 `xgofront.Config.LookupClass`。它优先于 `GoxMod` 和 API 档案中的类映射，档案中的类型仍可用。

[typegraph](../typegraph) 保存具体 Go 类型的声明。`image, err := typegraph.Encode(t1, t2)` 生成可用 JSON 或 Gob 保存的表。`roots, err := image.Decode()` 按原顺序还原类型，一次解码内共享具名声明。具体方法和接口方法统一使用 `Receiver` 保存接收者，旧签名格式的类型表需要重新生成。别名解析为目标类型，泛型实例保存为具体声明。未实例化的泛型和类型约束会报错。还原的方法声明可用于 `compiler.FindMethod`，函数体和运行状态需由程序本身提供。

对 `Box[int]` 这样的包级实例，归档会将类型实参编码到具体声明的名称里。`Decode` 还原的 `*types.Named` 没有独立的 `TypeArgs`，复杂实参的名称可能包含包路径和签名编码。展示源码时请保留原始类型信息。依赖函数局部声明的实例沿用独立作用域，无法仅靠归档名跨编译匹配。旧归档若因别名或嵌套实参无法通过 `FindMethod` 匹配，请用源类型重新生成归档。

## 从框架生成宿主

[Ledger](../examples/autobind/) 是一个没有解释器依赖的 Go 框架。脚本 `credit Cost(6, HourlyRate)` 使用框架的接收者、包函数和常量，结果为 42。下列命令从仓库根目录执行。

```sh
go generate ./examples/autobind
go run ./examples/autobind
```

标准 XGo 类项目可以直接从 `gox.mod` 生成宿主。在 Go 宿主包里加入下列指令并执行 `go generate .`。

```go
//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen host
```

`host` 从宿主目录向上查找最近的 `gox.mod`。相对包路径以框架目录为基准，生成物默认写入宿主目录。生成器默认按 `js/wasm` 选择源码。需要原生平台的 API 时可指定 `-goos linux -goarch amd64`。生成的 `NewHost` 将目标与 `-tags` 传给脚本编译器。手动创建的宿主默认使用当前平台，可通过 `Host.Options.Target` 或 `Host.Frontend.Target` 指定。两者都指定时必须一致。运行 `IXGO2GEN_CHECK=1 go generate -run=ixgo2gen .` 可校验生成物。

直接调用 `code, err := NewHost().RunFS(scripts)` 即可运行 `fs.FS` 中的项目。要重复运行，先用 `NewHost().CompileFS(scripts)` 编译一次，每次调用 `program.RunMain()` 都会创建独立实例。生成器会选择支持的公开包函数、常量和类方法，并适配 `XGot_T_Main(interface{ MainEntry() })`。脚本改动时直接重编项目。框架 API 变化后再运行生成命令，检查新增导出。

宿主应用只需要调用生成的 `NewHost`、`NewBuilder` 和运行时的 `ixgo2.Publish`。`CallFrame`、参数槽位、回调转换、类挂载和 ABI 指纹都由生成物维护。应用侧保留生命周期、取消、资源和发布策略即可，不需要手写适配器。

### 复用生成的宿主

对于单个入口包，可复用生成的 `NewBuilder()`。每次编译先应用宿主选项，再按配置选择文件。需要从本地模块解析依赖时请使用 `NewHost().CompileFS`。

```go
builder := host.NewBuilder()
editor := builder.NewEditor(host.WithExtensions(ledger.ExtensionSpec()))
app, err := editor.Compile(files)
if err != nil { return 2, err }
return app.RunSession()
```

`builder.Compile(files, opts...)` 直接编译内存文件。`builder.Open(dir, opts...)` 从 `fs.FS` 读取入口包。每个编辑会话固定一组选项，串行调用 `editor.Compile`。变更框架或依赖后创建新的编辑会话。

`editor.Matches(files)` 只比较选中的源码。只改资源时，`editor.Compile` 仍会用已配置的 `builder.Check` 校验传入的全部文件，通过后复用上次的程序。校验或编译失败都会清空缓存。

要分离编译器和播放器，可让两端共用一个 `bundle.Spec`。下例中 `host` 是生成的源码包，`player` 是它的 `runtime` 子包，`bundle` 来自 `github.com/joeykchen/ixgo2/runtime/bundle`。目录 `dest` 已创建。

```go
spec := bundle.Spec{Name: "queue"}
loader := spec.Loader(player.NewHost())

// 离线构建端，dest 是已有的输出目录
pin, err := xgo.Write(host.NewBuilder(), src, loader, xgo.ReleaseDir(dest))
if err != nil { return err }

// 播放端只需要 player 和 bundle
app, err := loader.Open(os.DirFS(dest))
```

`xgo.ReleaseDir(dest)` 使用默认文件名 `program.ixb` 和 `program.ixb.json`。自定义路径、只写镜像或需要执行计划时，传入 `xgo.Outputs`。构建端和播放器可以使用不同的程序类型。`Write` 不会调用两端的 `Wrap`。

资源清单由 `bundle.Spec.Resources` 选择。`&bundle.Resources{}` 覆盖整个项目，但保留根目录的 `program.ixb` 和 `program.ixb.json` 给发布器。其他输出（包括计划）请放在选中的资源范围外，避免发布改变资源清单。`nil` 表示不检查资源。

`xgo.Write` 与 `xgo.Publish` 按播放器目标平台选择源码，源码宿主和播放器显式指定不同目标时会报错。`xgo.Write` 会链接最终字节，记录源码钩子运行之前选中的文件和 API 归档的 SHA-256，并返回清单摘要 `pin`。只需要内存镜像时用 `xgo.Publish(builder, src, player.NewHost(), opts...)`，可直接访问 `Data`、`Manifest`、`Linked` 和两项输入摘要。两条路径都不执行脚本初始化。附带资源时两端约定相同的 `spec.Resources = &bundle.Resources{Root: "forms"}`，调用方负责把资源复制到发布目录。

默认构建结果为 `ixgo2.Execution`。对于声明了工厂的类项目，可调用生成的 `Instantiate(app)` 创建项目，再由宿主启动。加了 `-runtime` 时，这个函数在播放器子包里。需要自己的程序类型时，使用 `host.NewBuilderFor(wrap)`，由 `wrap` 将编译后的 `*ixgo2.Program` 转成 `T`。生成的类宿主默认检查项目入口或普通 main 文件。若要编译库包或尚未补齐入口的项目，在首次使用前设置 `builder.Check = nil`。

需要独立播放器时加上 `-runtime`。编译端用生成的 `MarshalBytecode(program)` 保留主入口和项目用到的工厂函数。运行时子包的 `NewHost()` 自动提供目标平台、绑定和入口规则。对可信裸镜像可直接调用 `RunBytecode(data)`。带清单的发布包用 `Inspect(data)` 生成清单，播放器用 `Load(data, manifest)` 核对后再运行，见[字节码发布](embedding.md)。

用 `host -o internal/hostgen -classpkg ../projects` 将宿主绑定和类型归档写入 `hostgen` 包，将动态类写入 `projects` 包。两个输出路径都相对命令的工作目录解析。

### 开放包和扩展

在扩展自己的适配包里运行 [`ixgo2gen ext example.org/ledger`](../cmd/ixgo2gen/README.md#extend-an-existing-xgo-host)，用生成的 `ExtensionSpec()` 获取包声明和绑定。默认发现支持的公开声明，路径后可列出需要开放的具体名称。扩展的类型声明和绑定独立于框架归档。

需要额外的包或脚本源码时，用 `--` 分隔选项和路径，例如 `host -xgolib -- ./extra ./internal/lib/run.go`。`-xgolib` 提供一组常用脚本函数。生成器会检查泛型函数和使用文件内自定义接口的包函数，能安全绑定依赖时自动把整个文件放进脚本包。

宿主可以把额外开放的包（如 `//ixgo:package example.org/tools`）、源码选择、排除和参数透传规则写在生成命令所在的 Go 文件中。`go generate` 会通过 `GOFILE` 指明该文件。直接运行生成器时，用 `-hints generate.go` 指定规则文件。详见[可选包与声明注释](../cmd/ixgo2gen/README.md#optional-packages-and-declaration-hints)。

在生成的宿主中，用 `host.WithExtensions(ledger.ExtensionSpec(), units.ExtensionSpec().As("metrics"))` 同时安装一组扩展。类项目会自动给项目和工作类添加隐式导入。包路径、绑定或别名冲突会取消本次注册。手写宿主可调用 `h.RegisterExtensions(specs...)`，或用 `h.With(xgo.WithExtensions("main.flow", specs...))` 获取带隐式导入的副本。

发布时，`-runtime` 生成的扩展包同时提供编译和播放所需的适配器。用同一份列表配置两端。列表为空时返回的两组参数都为空，构建器复用默认宿主。传入多个扩展时，一个编译选项负责整批注册。

```go
opts, extensions, err := host.ProjectExtensions(ledger.Extension(), units.Extension().As("metrics"))
if err != nil { return err }
pub, err := xgo.Publish(host.NewBuilder(), dir, player.NewHost(extensions...), opts...)
if err != nil { return err }
return save(pub.Data, pub.Manifest)
```

独立播放器只导入对应的 `runtime` 子包，调用 `player.NewHost(ledgerRuntime.ExtensionSpec(), unitsRuntime.ExtensionSpec()).Load(data, manifest)`。别名只影响源码，播放器按包路径匹配。

省略类扩展别名时，使用扩展声明中的包名。例如路径为 `example.org/ledger/v2`、声明为 `package ledger` 的扩展，脚本可以直接调用 `ledger.Double(21)`。只提供原生函数绑定时也无需另附源码文件或指定包名。两个包即使路径不同，也不能在同一个项目中共用导入名。若 `gox.mod` 中的隐式导入要从归档或导入器读取包名，编译时会检查重名。`As` 只用于类项目中的隐式导入，导入名必须是有效标识符且不能为 `_`。普通脚本使用源码中的显式导入指定别名。

批量注册只复制要写入的表。若要直接编辑已有源码包、类型归档或编译选项，先调用 `host.Clone()`。框架的类型缓存、原生值、文件系统及回调仍然共享。

### 管理已有对象

需要固定开放名单时，先用 [ixgo2gen](../cmd/ixgo2gen/README.md) 的 `init -o bindings.json` 创建候选清单，选好 API 后使用 `host -require bindings.json` 生成宿主。`-require` 表示这份清单已经审核，不会触发额外的可调用 API 自动发现。发布前用同一条命令加 `-check` 校验归档、源码绑定和运行时绑定。

已有实例由宿主管理时，用 [`init -o bindings.json -objects`](../cmd/ixgo2gen/README.md#bind-existing-host-objects) 发现方法。`objects` 与包函数共用一份清单和同一条生成命令。把实例传给自动生成的 `XgoAttach` 即可。若传入的是外层对象，可用 `resolve` 指定一个取出接收者的 Go 函数。[已有账簿示例](../examples/objects/) 演示了实例隔离和字节码重新绑定。

```sh
go generate ./examples/objects
go run ./examples/objects
```

当包函数或方法返回宿主对象时，用 [`handles`](../cmd/ixgo2gen/README.md#returning-host-objects) 声明指针或接口，并在 `objects` 中开放具体类型的方法。一个脚本实例内，同一原生指针对应同一脚本对象。需要把宿主回调中的参数还原为已有脚本实例时，用 [`callback_inputs`](../cmd/ixgo2gen/README.md#returning-a-script-object-to-a-callback) 指定查找函数。

## 挂载 XGo 类项目

类项目依赖宿主提供与前端声明一致的类型和方法。可解析的外部包仍需有运行时实现。

当 `gox.mod` 声明一个项目基类和一个工作基类，且原生入口接收项目接口和可变数量的工作接口时，`ixgo2gen host` 会一并生成动态类包。支持具名工作接口和 `interface{ Main() }`。标准入口调用 `RunMain()` 即可。以项目基类 `Plan` 为例，`p, err := XgoNewPlan(instance)` 返回具体的项目指针。可在启动前配置项目，再调用 `p.Main()`。见[完整框架测试](../cmd/ixgo2gen/host_test.go)。

自动生成的宿主把 `XGot_<项目基类>_Main` 直接绑定到 VM。编译器按类型解析构造顺序、方法入口和字段位置，运行时校验项目与工作对象属于当前实例，再把 XGo 初始化过的对象挂到宿主上。克隆会复制直接父对象的当前状态，分组从挂载前的原型构造并一次性发布。宿主无需安装运行时回调表。

默认生成的类会按声明顺序把原始对象传给框架入口。已有存储和加载逻辑的框架可以直接按需声明 Go 接口。`XGoClassName` 返回类名，`XGoFieldPtr` 查询字段，`XGoCloneMain` 从直接父对象派生克隆，`XGoGroupClass` 和 `XGoSetGroup` 分别负责查询分组元素类型与发布完整分组。框架无需导入 VM，也无需生成额外的对象模型。见 [Plan 和 Task 示例](../cmd/ixgo2gen/host_test.go)。

### 按能力生成宿主

用 [任务队列](../examples/classhost/) 试跑一个只依赖 Go 接口的框架。原生包定义项目和工作对象的存储、启动顺序与所需接口。生成器把包装类型和绑定放进独立包。只修改脚本时，直接重新编译脚本即可。

```sh
go run ./examples/classhost
go test ./examples/classhost
```

用 `p.Original("Batch")` 取得原始任务，名称不存在时返回 `nil`。`p.NewWork(name)` 创建属于当前项目的原生对象。克隆时调用 `child.JobCloneMain(parent)` 继承父对象的当前状态。新成员通过 `p.JobSetGroup` 加入分组后得到独立的初始状态。原件索引和脚本实例由生成的类型管理。

生成器从项目和工作接口推断前缀与能力，只认签名完全匹配、基类还没有提供的方法。比如 [任务队列](../examples/classhost/) 的入口要求 `JobClassName`、`JobCloneMain` 和两个分组方法，生成时就省去了字段访问器。入口未要求任何钩子时，默认生成全套 `XGo` 方法，供可选接口断言使用。

前缀有冲突或还需要可选方法时，用 `-classhooks` 显式指定完整集合。`-classhooks APP` 开启全部能力，`-classhooks=:fields,groups` 使用默认前缀，`-classhooks=Job:name,clone,groups` 同时改名。只需要入口和对象身份时使用 `-classhooks=-`。

| 选项 | 由包装类提供的方法 | 宿主获得的能力 |
| --- | --- | --- |
| `name` | 工作类的 `XGoClassName` | 按脚本类名区分共享同一个 Go 类型的对象 |
| `fields` | 项目和工作类的 `XGoFieldPtr` | 取得当前实例中同一字段的稳定地址 |
| `clone` | 工作类的 `XGoCloneMain` | 从直接父对象的当前状态复制并启动，保留具名值的自定义复制方法 |
| `groups` | 项目的 `XGoGroupClass`、`XGoSetGroup` | 根据项目声明一次发布整组新对象，空切片清空旧组 |

需要兼容普通 Go 项目时，在框架使用处用小接口查询可选方法。专用框架也能在启动入口直接要求这些方法。生成器按实际包装类型检查参数、方法签名和被遮蔽的方法，失败时保留原有生成物。XGo 前端仅在检查这个启动入口时扣除由包装类提供的方法。脚本中的其他 API 仍按原始具名接口检查。

同一项目的分组更新由宿主串行调用。先从旧组移除对象，再把它放到另一组。`Group` 返回顺序快照，元素仍是原对象。发布回调能读取原顺序，也能用互不重叠的对象更新另一组。若回调发生 panic，当前组保留原有成员顺序，回调已经修改的对象和外部状态由宿主处理。

### 挂载计划与发布

运行 `ixgo2gen host -classpkg classes` 可从框架接口推导类计划。手写宿主通过 `host.WithLifecycle(xgo.ClassLifecycle{Factory: "Build"})` 指定工厂，用 [`runtime.ClassModel`](../internal/host/class.go) 创建、查找和注册原生对象。脚本基类提供 `XgoAttach`，项目基类还需提供 `XgoNative`。参见[启动、字段复制和分组示例](../xgo/mount_test.go)。

用 `WithLifecycle` 配置的宿主（含生成的类宿主）可以调用 `program, plan, err := host.CompileProject(files)`。成功后，`plan.Works` 按构造函数接收的顺序排列。`plan.Root.Fields` 和各工作类的 `Fields` 列出需要取址或复制的字段。只启用克隆时，具名值可以只有复制方法，`FieldPtr` 对它返回 `nil`。运行时将一份 `runtime.ClassInstance` 挂到每个原生对象上。同一程序的实例共享类名、字段索引和复制规则。计划可独立保存，不持有语法树或宿主回调。普通脚本继续使用 `Compile`。

请让编译端和播放器使用相同的前缀和能力集合。使用发布清单和 `runtime.Host.Load` 可以校验入口适配器版本。直接用 `LoadBytecode` 不校验清单。

在宿主模块里运行 `go generate`，让生成器和脚本编译器使用相同的 Go 工具链和 `golang.org/x/tools` 版本。出现 `unstable iexport format version` 时，检查 `go list -m golang.org/x/tools` 的结果，再在宿主模块内重新生成绑定和 `api.zip`。只加载字节码的播放器不读取这个类型归档。

需要在播放器中按工厂启动时，检查 `plan.Factory` 非空，再调用 `runtime.MarshalEntryPoints(program, plan.Factory)`。若还需独立启动主入口或其他事件，也要一并保留。类计划随字节码一并发布，加载后用 `program.Classes()` 或 `instance.Classes()` 读取独立副本。

框架有多种工作类时，可以在入口适配器中按调用顺序整理参数，再调用 `ClassRuntime.Mount`。详见[多工作类示例](../xgo/work_groups_test.go)。要直接检查或修改语法树，可在 `Host.OnSource` 中调用 `xgo.DiscoverClasses(src, src.Project)`。示例见 [TestDiscoverClasses](../xgo/classes_test.go)。使用 `WithLifecycle` 时，同一宿主的 `Compile` 复用类型缓存。

从项目根目录读取入口文件时可用 `host.ReadFiles(dir)`。预览工具可调用 `program, match, err := host.CompileSnapshot(files)`。编译成功后，`match(nextFiles)` 用本次解析的文件内容判断能否复用程序，忽略资源和未选中的文件。匹配器沿用同一目标平台、构建标签和类配置。依赖或宿主配置变化时请重新编译。仅需独立快照时仍可使用 `host.SourceMatcher(files)`。

## 选择示例

| 示例 | 演示内容 |
| --- | --- |
| [Ledger](../examples/autobind/) | 发现导出符号、生成静态绑定并重新加载字节码 |
| [Objects](../examples/objects/) | 将已有对象绑定到独立实例 |
| [Classhost](../examples/classhost/) | 从原生项目和工作接口生成宿主，验证原型、克隆和分组实例 |
| [Workflow](../examples/workflow/) | 向多文件项目注入 Go 方法，按顺序执行工作类 |
| [Pulse](../examples/pulse/) | 配合源码包、直接方法和延迟事件运行类项目 |

这些示例在各自的入口注册语言和宿主能力，不会被通用命令行工具、前端或运行时自动引入。

## 对象接口迁移

使用早期 `framework` 包的项目应保留原始脚本，重新生成绑定并编译源码。旧接口的对象、私有指令和字节码无法直接传给新入口。

| 旧宿主职责 | 现在的接入点 |
|---|---|
| `framework.Compile`、`CompileAST` | `xgo.Host.Compile`、`CompileFS` 或 `CompileAST` |
| 注册函数、常量和方法 | `ixgo2.Bindings`，可用 `ixgo2gen` 生成，按需补充 `SourcePackage` 和 `DirectMethod` |
| 构造根对象、读写成员 | 在框架的 Go 声明中实现构造与访问，使用宿主入口关联实际对象 |
| 调用、暂停与恢复 | `Program.New` 后用 `Instance.Bind` 获取函数，再用 `Call`、`Resume` 和 `Cancel` 控制执行 |
| 私有指令与操作数回调 | 把行为移到宿主函数或 Go 包声明中，保留脚本的调用顺序和类型约束 |

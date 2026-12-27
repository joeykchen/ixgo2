# 在 SPX v4 的精灵里执行 ixgo2 脚本

这个独立示例使用 Go 1.26 和 `github.com/goplus/spx/v4` v4.0.3。它把单个精灵的事件交给 ixgo2，保留 SPX 的场景加载、事件调度和绘制。主模块不依赖 SPX。

在已有的 Go 版 SPX 项目中，给每个需要脚本的精灵调用一次 `Attach`。下例假设项目已有嵌入 `spx.Game` 的 `Game` 类型，以及嵌入 `spx.SpriteImpl` 和 `*Game` 的 `Dot` 类型。

```go
import (
    "log"

    "github.com/joeykchen/ixgo2/examples/spxv4"
)

func (d *Dot) Main() {
    report := func(err error) { log.Print(err) }
    if err := spxv4.Attach(&d.SpriteImpl, &d.Game.Game, "Dot.spx", script, report); err != nil {
        report(err)
    }
}

const script = `onStart => {
    setXYpos 0, -40
    turnTo Right
    for {
        changeXpos 2
        if xpos() > 240 {
            setXpos -240
        }
        waitNextFrame
    }
}
onClick => { say "Click!" }
onKey KeySpace, => { broadcast "go" }
onMsg "go", => { say "Go!", 0.5 }
`
```

本地接入时，在已有 SPX 项目的 `go.mod` 中把 `github.com/joeykchen/ixgo2` 和 `github.com/joeykchen/ixgo2/examples/spxv4` 分别替换为本地仓库根目录和本目录。也可以把两个模块都加入开发用的 `go.work`。主工程需自行提供场景、精灵和资源。

## 多个精灵共用同一份脚本

在 `Game` 上添加字段 `dotScript *spxv4.Template`。首个精灵调用 `AttachFirst`，后续精灵调用模板的 `Attach`。下面的函数由每个精灵在自己的 `Main` 中调用一次。

```go
func attachDot(d *Dot, report func(error)) error {
    if t := d.Game.dotScript; t != nil {
        return t.Attach(&d.SpriteImpl, &d.Game.Game, report)
    }
    t, err := spxv4.AttachFirst(&d.SpriteImpl, &d.Game.Game, "Dot.spx", script, report)
    if err != nil {
        return err
    }
    d.Game.dotScript = t
    return nil
}
```

模板共享编译好的程序、事件表和解析后的按键。每个精灵用 `InstanceConfig.Host` 传入自己的精灵和游戏对象，独立执行初始化、保存全局变量和事件句柄。事件入口在注册时验证，首次触发时才分配调用栈。脚本或绑定声明变化时重新创建模板。单个精灵继续使用包级 `Attach`，直接绑定方法可降低频繁调用宿主时的开销。

`BenchmarkMultiSprite` 对照逐个编译（compile）、保存字节码后逐个重绑（rebind）和共享程序（shared）。每批 1、10、100 个精灵，计入首次编译、挂载和每个精灵的一次点击。`live-B/batch` 在计时外保留八批已安装的事件，按两次 GC 之间的堆增量估算每批存活字节。小批次容易受运行时缓存影响。

## 支持范围

- 事件支持 `onStart`、`onClick`、单键 `onKey`（含 `KeyAny`）和按固定消息名触发的 `onMsg`。回调均无参数。未知键名和不支持的事件在注册任何回调前返回错误。
- 位置和方向支持 `xpos()`、`ypos()`、`setXYpos`、`changeXYpos`、`move`、`step`、`turn`、`turnTo` 等。`turnTo` 只接受角度，包括 `Left` 等方向常量。可以写成 `xpos`、`heading` 或显式调用。
- `say` 接受字符串、数值等受支持的值和可选秒数。`touching` 和 `broadcast` 接受单个名称字符串。`setCostume` 支持名称、`Next` 或 `Prev`。
- `rand(a, b)` 选择 SPX 的整数端点重载，包含两端。浮点端点使用 `randFloat(a, b)`。完整绑定见 [bindings.go](bindings.go)。
- 这段代码不经过 `pkg/ispx`。它不负责把整个 XGo 项目转换成 Go，也不提供跨文件成员解析、克隆变量复制或热重载。请只在已初始化精灵的 `Main` 中注册一次，重复调用会重复安装回调。

## 调度和验证

同一精灵的事件共享全局变量。每个处理器复用一份调用栈，等待时发生重入则单独创建一份。所有回调都在 SPX 的脚本调度器中同步执行，宿主不应从其他 goroutine 并发访问同一实例。执行 `waitNextFrame` 或用满单次执行的 50,000 条指令预算时，调度器先调用 `Game.WaitNextFrame()`，随后从暂停处继续。预算只统计虚拟机指令，宿主方法耗时另计。编译或初始化失败由 `Attach` 返回，执行期脚本错误交给 `report`。宿主方法的 panic 保持原样向外传递，让 SPX 调度器能取消正在等待的脚本。

在本目录运行下列命令。WebAssembly 测试需安装 Node.js。

```sh
go test -bench=. -benchmem .
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" -bench=. -benchmem .
```

测试链接 SPX v4 并执行实际的精灵大小读取和按键解析。事件、等待和移动由测试记录器驱动，无需启动图形引擎。`BenchmarkClick` 只计事件回调自增脚本的开销，不包含输入分发、场景更新或绘制。

设置 `SPX_ROOT` 后还可直接验证本地 SPX 源文件。测试编译并绑定七份原始脚本，还会用记录器驱动 Weather 教程中两个精灵的对话，核对 7 条消息、17 句台词和 6 次造型切换。`BenchmarkDragonFrame` 使用 Dragon 教程原脚本，每帧固定与 Shark 碰撞，保留 SPX 随机数生成器，用计数器代替移动和音效并校验得分。

```sh
export SPX_ROOT=/path/to/spx
go test -run 'Test(SPXSources|Weather)' -v .
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" \
  -bench=. -benchmem -count=5 -benchtime=300ms .
```

## 单文件脚本

- [性能数据和复测方法](../../bench/README.md)
- [SPX v4 接入示例及验证](../spxv4/README.md)
- [脚本示例](../flight.spx)

在 ixgo2 仓库根目录执行，主模块需要 Go 1.26 或更高版本。

```sh
go test ./...
go run ./examples/spxscript/cmd -frames 5 examples/flight.spx
go run ./examples/spxscript/cmd -event onClick examples/flight.spx
```

CLI 对 Go 文件默认调用 `main()`，也能通过 `-func` 指定其他无参数函数。有返回值时会打印结果。对 SPX 文件默认运行一个 `onStart` 帧，支持 `-event`、`-key` 和 `-frames`。命令行的 `say` 只输出文字，忽略时长。需要图形或运动指令时，使用下方舞台或接入 SPX。

### 浏览器舞台

交付目录中的 `ixgo2-demo.html` 已内嵌解释器和脚本，在支持 WebAssembly、DecompressionStream 的现代浏览器中可离线打开。修改步长和转角，或编辑脚本后按 ⌘/Ctrl + Enter。舞台用 Canvas 绘制轨迹，显示最近 60 帧的平均脚本调用时间，包含 JS 与 Wasm 之间的调用，不含绘图。

以下命令从源码重建，并用 Node.js 22 或更新版本校验 648 帧的角度、每圈终点、报错、超时中断和重启。

```sh
./examples/spxscript/web/build.sh
node examples/spxscript/web/smoke.cjs
node examples/spxscript/web/standalone.cjs
node examples/spxscript/web/check-offline.cjs
```

生成的单文件在 `examples/spxscript/web/dist/offline.html`。也可以用 `python3 -m http.server 8080 --bind 127.0.0.1 --directory examples/spxscript/web/dist` 提供分离版页面，在本机打开 `http://127.0.0.1:8080/`。

## 在 Go 中驱动一个精灵

```go
package main

import (
    "fmt"
    "log"

    ixgo2 "github.com/joeykchen/ixgo2/runtime"
    "github.com/joeykchen/ixgo2/examples/spxscript"
)

func main() {
    const src = `onStart => {
        for {
            move 2
            waitNextFrame
        }
    }`
    var x float64
    p, err := spxscript.Compile("Dot.spx", src, ixgo2.Bindings{
        "move": func(dx float64) { x += dx },
    })
    if err != nil { log.Fatal(err) }
    sprite, err := p.New()
    if err != nil { log.Fatal(err) }
    tick, err := sprite.Bind(p.Events()[0].Func)
    if err != nil { log.Fatal(err) }
    tick.Budget = 50_000

    _, err = tick.Call()
    fmt.Println(x) // 2
    if err == ixgo2.ErrYield {
        _, err = tick.Resume() // 实际接入时放在下一帧
        fmt.Println(x) // 4
    }
    if err != nil && err != ixgo2.ErrYield { log.Fatal(err) }
    tick.Cancel()
}
```

- `spxscript.Compile` 编译一个精灵文件并返回带事件表的程序。编译阶段不会调用宿主函数。
- `Program.New` 分配独立全局变量，按依赖顺序执行初始化和 `init`。程序捕获的宿主函数会在实例间共享。绑定了具体精灵的方法时，各精灵需要各自的绑定。
- `Instance.Bind` 返回一份可复用的调用栈。一个实例的不同事件能交错执行，访问实例时应串行调度。重入同一事件需要再绑定一份栈。
- `Func.Call` 开始执行。正常返回后可再次调用。遇到 `ErrYield` 或 `ErrBudget` 时保留栈，宿主可用 `Resume` 继续或 `Cancel` 丢弃。取消不回滚已经发生的全局写入与宿主操作。
- Go 参数和结果使用 `ixgo2.Int`、`Float`、`Bool`、`String`、`Ints`、`Floats`。访问结果时使用对应的 `Int()`、`Float()`、`Bool()`、`Text()`、`Ints()`、`Floats()`，或在非热点路径用 `Interface()`。切片与调用方共享底层存储。可以用 `Global` 和 `SetGlobal` 读写全局状态。

## 多个精灵共享程序

多个精灵执行同一段脚本时，用 `HostFuncWithContext` 声明宿主操作。每次 `NewWithConfig` 把当前精灵传给 `Host`，初始化和暂停后恢复的调用都会读到对应精灵。适配器可以共享，宿主状态由调用方管理。

```go
type Dot struct{ X float64 }
p, err := spxscript.Compile("Dot.spx", "onClick => { move xpos + 1 }", ixgo2.Bindings{
    "xpos": ixgo2.HostFuncWithContext[func() float64](func(host any, f ixgo2.CallFrame) {
        f.SetFloat64(0, host.(*Dot).X)
    }),
    "move": ixgo2.HostFuncWithContext[func(float64)](func(host any, f ixgo2.CallFrame) {
        host.(*Dot).X += f.Float64(0)
    }),
})
if err != nil { log.Fatal(err) }
for _, dot := range []*Dot{{X: 1}, {X: 10}} {
    i, err := p.NewWithConfig(ixgo2.InstanceConfig{Host: dot})
    if err != nil { log.Fatal(err) }
    click, err := i.Bind(p.Events()[0].Func)
    if err != nil { log.Fatal(err) }
    if _, err := click.Call(); err != nil { log.Fatal(err) }
    fmt.Println(dot.X) // 3, 21
}
```

已有普通方法绑定时，也可以调用 `p.Template()` 保存字节码，再通过 `Template.Link` 绑定新接收者。这样每次链接生成独立程序，适合需要更换函数实现的场景。

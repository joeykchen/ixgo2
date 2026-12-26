# Go 官方语言测试

CI 固定使用 [Go 1.26.5 的 test 目录](https://github.com/golang/go/tree/go1.26.5/test)。PR 快测只选不带额外参数和构建约束的单文件 `// run` 程序。基础组使用内置库和打印绑定，扩展组还启用 common、extended 和 jsonv1。每个程序先执行源码编译结果，再用同一组绑定重载字节码，在新实例中重新初始化并执行。

PR 快测和[夜间回归](corpus.md)共用 [baseline.txt](baseline.txt)。两者在运行程序前都校验完整清单、源码和预期输出的 SHA-256。快测只运行行尾带 `pr` 的 162 项，其中 144 项使用基础绑定，18 项使用扩展绑定。夜间回归对全部 1,010 项分别测试两种绑定。

测试实例使用固定的 `PATH=/bin`，不继承宿主环境变量。为运行创建一万个协程或递归一万层的程序，每组任务数和每个任务的调用帧数上限均设为 16,384。宿主默认上限仍为 1,024 个任务和 8,192 帧。脚本的 `os.Stdout` 和打印绑定写入同一输出流，统一与官方 `.out` 文件比较。

在仓库根目录运行以下命令。若工具链缺少 `test`，将 `IXGO2_GO_TEST` 指向同版本 Go 源码树的 `test` 目录。Wasm 测试需要 Node.js。

```sh
export IXGO2_GO_TEST="${IXGO2_GO_TEST:-$(go env GOROOT)/test}"
go test -count=1 -tags=ixgo2_gotestdir ./tests/gotestdir
GOOS=js GOARCH=wasm GOMAXPROCS=1 go test -count=1 -tags=ixgo2_gotestdir \
  -exec="bash $(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./tests/gotestdir
```

新增程序时，先用原生 `go test -count=1 cmd/internal/testdir -run '^Test$/^switch\.go$'` 验证对应文件，再加入清单。只有适合在原生和 Wasm 上快速运行、且已通过两条路径的程序才加 `pr` 标记。比较输出时只将 CRLF 换成 LF。没有同名 `.out` 时要求输出为空。核对上游源码、执行指令、预期输出及两条执行路径后，才更新 [cases.go](cases.go) 中的 `digest`。普通 `go test ./...` 不要求安装固定版本的测试集。

# Go 官方语言测试

CI 固定使用 [Go 1.26.5 的 test 目录](https://github.com/golang/go/tree/go1.26.5/test)。只选无需参数和构建约束的单文件 `// run` 程序。基础组使用内置库和打印绑定，扩展组还启用 common、extended 和 jsonv1。每个程序先执行源码编译结果，再用同一组绑定重载字节码，在新实例中重新初始化并执行。

在仓库根目录运行以下命令。若工具链缺少 `test`，将 `IXGO2_GO_TEST` 指向同版本 Go 源码树的 `test` 目录。Wasm 测试需要 Node.js。

```sh
export IXGO2_GO_TEST="$(go env GOROOT)/test"
go test -count=1 -tags=ixgo2_gotestdir ./tests/gotestdir
GOOS=js GOARCH=wasm GOMAXPROCS=1 go test -count=1 -tags=ixgo2_gotestdir \
  -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./tests/gotestdir
```

新增程序时，先用原生 `go test -count=1 cmd/internal/testdir -run '^Test$/^switch\.go$'` 验证对应文件，再加入清单。比较输出时只将 CRLF 换成 LF。没有同名 `.out` 时要求输出为空。核对上游源码、执行指令、预期输出及两条执行路径后，才更新测试报告的 SHA-256 摘要。普通 `go test ./...` 不要求安装固定版本的测试集。

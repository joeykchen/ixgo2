# Workflow

This example runs an XGo class framework with Go callbacks. From the repository
root, use either the embedded scripts or a directory of your own.

```sh
go run ./examples/workflow
go run ./examples/workflow ./examples/workflow/scripts
```

Both commands print `42`. The host runs `main.flow` first, then each `.job`
class in name order. In the example, `main.flow` sets the shared total to 7.
`Double.job` calls `twice` from `helper.xgo` to get 14. `Report.job` calls the
Go method `triple` and sends the result to `emit`.

A custom directory needs a top-level `main.flow` with executable statements.
Add jobs as `Name.job` and helper functions as `.xgo` files in `package main`.
The framework definition lives in `host/gox.mod`.

## Register a method

Import `github.com/joeykchen/ixgo2/examples/workflow/host`. Each compilation
accepts its own exported method names with the signature `func(int) int`.
The host builds one in-memory source package for the XGo frontend and
`xgo.Host`. It imports `github.com/joeykchen/ixgo2/runtime` as `ixgo2` and
uses an `ixgo2.DirectMethod` adapter for each declared method.
When a job and a method share a name, the host uses XGo's `__0` overload
suffix to keep the method callable alongside the job field. No framework
archive is needed.

```go
h := host.Host{
    Emit: func(n int) { fmt.Println(n) },
    Methods: map[string]func(int) int{
        "Square": func(n int) int { return n * n },
    },
}
p, err := h.Compile(map[string][]byte{
    "main.flow": []byte("emit square(6)\n"),
})
if err != nil {
    return err
}
return host.Run(p) // prints 36
```

`Compile` returns an `*ixgo2.Program`. Each call to `host.Run(p)` creates
a fresh instance and runs its generated `main`. The framework launcher
calls `MainEntry` on the root, then `Main` on each job.

## Test on Go and Node.js

```sh
go test ./examples/workflow/...
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./examples/workflow/...
```

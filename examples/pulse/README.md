# Pulse

Run a two-class XGo project on the same compiler and VM as Go scripts.

```sh
go run ./examples/pulse
go test ./examples/pulse
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./examples/pulse
```

The program prints `42`, `15`, `51`, `19` on separate lines. The root
initializes a weighted counter to 13. For each pulse, the first handler
adds the key's weight, triples the result and defers incrementing a local
hit count. The second reads the updated counter plus that shared local.

## Following the call

1. [gox.mod](gox.mod) associates [main.flow](scripts/main.flow) and
   [Meter.job](scripts/Meter.job) with the Go types in
   [pipeline.go](testdata/pipeline.go). This proxy is script source.
   `SourceDirs` gives the XGo front end its declarations. `xgo.Host.CompileFS`
   carries the selected source and the lowered tree to the Go compiler. The generated launcher creates the classes and their links.
2. The meter calls `Advance` through its embedded root. The host binds
   `(*Workflow).Advance` on the declaring type and updates its `Count`
   field through `DirectMethod`. A typed `HostSpec` implements `Scale`.
3. `Program.RunMain` leaves both listeners active on a normal return.
   A startup error or an unrecovered `os.Exit` disables them. For an
   explicit exit, `RunMain` returns the exit code and no error.
   The host calls listeners serially and drops them on shutdown.

The tests interleave events on compiled and reloaded instances. Reloading
requires only the native bindings. On JS/Wasm a JavaScript timer also
fires the first handler and the second checks its shared state.

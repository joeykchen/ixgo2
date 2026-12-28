# Ledger

From the repository root, run the embedded `main.ledger` script.

```sh
go run ./examples/autobind
go test ./examples/autobind
```

The script calls `credit Cost(6, HourlyRate)` and the program prints `42`.
The [ledger package](ledger/ledger.go) has no interpreter dependency.
[The reviewed manifest](bindings.json) selects a constant, a Go function
and a pointer method. The host explicitly marks `Cost` as pure.

`xgo.Host.CompileFS` uses `api.zip` for type checking and `Bindings()` for
execution. The host supplies the launcher in [main.go](main.go). Its
`Attach` method associates the root proxy with an existing Go ledger
before `MainEntry` runs. Loading a bytecode image with a different host
attaches the new ledger.

## Updating the bindings

Run this command after changing the Go API, a constant or the manifest.

```sh
go generate ./examples/autobind
```

To inspect newly available capabilities, run the following command from
`examples/autobind` with a fresh filename. Review the candidates and copy
only the approved names into `bindings.json`.

```sh
go run ../../cmd/ixgo2gen init -o candidates.json
```

## Host call benchmark

```sh
go test -run '^$' -bench CostBindings -benchmem ./examples/autobind
```

Each iteration invokes `Cost` 64 times, directly or through a script helper.
The three modes measure an ordinary Go function, the generated adapter
with unknown effects and the same adapter marked pure.

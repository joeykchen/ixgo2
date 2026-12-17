# Bind an existing Go object

Run from the ixgo2 repository root.

```sh
go generate ./examples/objects
go run ./examples/objects
go test ./examples/objects
```

The [manifest](bindings.json) selects a package function, a constant and
a method from the [ledger package](../autobind/ledger/ledger.go). The
generator provides the script-side `Ledger` type and its handle methods.
This Go script needs no handwritten proxy or XGo type archive.

Each invoice embeds the generated ledger. The script calls
`invoice.XgoAttach(owner)` once to store the customer's opaque handle.
When it calls `invoice.Credit`, the generated adapter reads that handle
through `XgoNative()` and uses [bookOf](main.go) to find the customer's
actual ledger. Billing six hours at the package rate prints `42`.

[The test](main_test.go) interleaves three customers. Two share the same
compiled program and a third uses the saved bytecode with fresh bindings.

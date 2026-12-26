# Bind an existing Go object

Run from the ixgo2 repository root.

```sh
go generate ./examples/objects
go run ./examples/objects
go test -bench BenchmarkInvoiceStartup -benchmem ./examples/objects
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

[The test](main_test.go) publishes just the two names the host binds, `Attach`
and `Bill`. It loads the image once with fresh bindings. Two customers share
that linked program and a third uses the compiled program. Each call to
`open` creates a new instance and attaches a separate customer. Interleaved
bills verify that each credit reaches its own ledger.

The benchmark adds 128 unused quote functions to model a larger library. It compares
loading the full image, loading the selected image and reusing the linked
program. Each iteration opens a new instance and bills one customer.
Share a program only while its image, bindings and load options stay the
same. Host objects captured by bindings remain shared across instances.

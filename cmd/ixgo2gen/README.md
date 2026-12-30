# ixgo2gen

`ixgo2gen` is a standalone generator for ixgo2. Run
`go run github.com/joeykchen/ixgo2/cmd/ixgo2gen -h` to list its commands.
Use `host` to generate `bindings_gen.go`, `api.zip` and, when applicable,
`classes_gen.go`. Use `ext` to add a library to an existing host.
Use `trim` to specialize a split runtime for a single application.

```sh
ixgo2gen host -runtime -o host
ixgo2gen ext -runtime -pkg ledger -o ledger/bindings_gen.go example.org/ledger Open Read
ixgo2gen trim -image app.ixb -overlay overlay.json -o host
ixgo2gen trim -image app.ixb -overlay overlay.json -pkg ledger \
    -o ledger/bindings_gen.go -extension example.org/ledger Open Read
```

Place the command first. Run `ixgo2gen ext -h` for the extension options.
Use `init -o file.json` to create a candidate manifest. Review it, then
use `api -require file.json` to generate an archive and bindings. Use
`api fmt embed` for a types-only archive. Package names after `api`
are literal, including `host`, `ext` and `trim`.

The default target is `js/wasm` on every build machine. To select native
build constraints, pass both flags, for example `-goos linux -goarch amd64`.
The generated `NewHost` carries the same platform and optional `-tags` into
script compilation. Both source selection and export discovery disable cgo.
Place flags before positional arguments. Use `-check` to compare outputs
without writing files. With a `//go:generate` directive, run
`IXGO2GEN_CHECK=1 go generate -run=ixgo2gen .` to reuse its exact arguments.
Use the project's Go toolchain for this check. A different standard library
can change the set of exported functions and the contents of `api.zip`.
To check this repository's generated hosts from the module root, run

```sh
GOTOOLCHAIN=go1.26.5 IXGO2GEN_CHECK=1 go generate -run=ixgo2gen ./stdlib/... ./examples/... ./xgofront
```

## Ship a bytecode runtime

The generator imports `github.com/joeykchen/ixgo2/runtime` as `ixgo2` for host
bindings. The runtime package can load trusted bytecode with
`ixgo2.LoadOptions{}.LoadBytecode(image, bindings)` without a build tag.

Add `-runtime` to `host` or `ext` to generate two Go packages.
Keep the output directory in a Go module so the generator can derive
the subpackage import path. The compiler imports the output package.
A bytecode-only executable imports its `runtime` subpackage, which has
no dependency on the XGo frontend, script sources or type archive.

| Generated file | Contents |
| --- | --- |
| `bindings_gen.go` | Source bindings, `NewBuilder`, `NewBuilderFor`, `NewHost` and `MarshalBytecode` for hosts, or registration helpers for extensions |
| `runtime/bindings_gen.go` | Native adapters, fingerprints, `NewHost` and `EntryPoints` for hosts, or `ExtensionSpec` for extensions |

For a source project with a generated host, reuse a builder across builds.
The following example uses the host at `example.org/app/host` and imports
its runtime subpackage as `player`.

```go
builder := host.NewBuilder()
app, err := builder.Open(dir)
if err != nil { return err }
pub, err := ixgo2.Publish(app.Code, player.NewHost())
if err != nil { return err }
return save(pub.Data, pub.Manifest)
```

`Open` selects the root package using the configured target and classes.
Use `builder.Compile(files)` for in-memory sources or
`builder.NewEditor(opts...)` for a serial editing session. Each
`app.RunMain()` or `app.RunSession()` starts fresh. Setup functions passed to
either call run in order before package initialization. Use `RunSession`
when callbacks must stop on return.

`Publish` links the retained image once. Its `Linked` program is ready for
`ixgo2.SnapshotPlan`. A separate player can now call
`player.NewHost().Load(data, manifest)`. With a generated project and
work class, select both halves of each `ext -runtime` package once.

```go
opts, extensions, err := host.ProjectExtensions(ledger.Extension(), units.Extension().As("metrics"))
if err != nil { return err }
pub, err := xgo.Publish(host.NewBuilder(), dir, player.NewHost(extensions...), opts...)
```

With no extensions, both lists are empty and the builder reuses its base host.
Otherwise one option installs the whole batch atomically. A standalone player
only needs the extensions' runtime packages,
for example `player.NewHost(ledgerRuntime.ExtensionSpec(), unitsRuntime.ExtensionSpec())`.
The publisher shares its immutable base bindings. Registration callbacks see a
private copy. Existing resolvers and factories keep their names when
`NewBuilder` or `Instantiate` would collide. The generator
appends underscores to the new helper until its name is available.

Use `host.NewBuilderFor(wrap)` to return a custom program type. For a
generated class host both builders default to `CheckEntry`, which accepts
a project file matching `gox.mod`, `main.xgo` or `main.gop`. The generated
`ProjectFile` names the default entry for implicit imports. To compile a
library or an incomplete package, set `builder.Check = nil` before use.
Use `host.WithExtensions(ledger.ExtensionSpec(), units.ExtensionSpec().As("metrics"))`
to register a batch on a preview builder. Generated class projects make the
packages visible to the project and its work classes. Other scripts import
the packages explicitly. Set aliases in the script itself for explicit imports.
The `As` option requires a known class project and a non-blank identifier.

The source package calls the runtime package's `Bindings()` and replaces
fingerprints with declarations. Each call gets a private map. A split
host builds the native table once on first use. The publisher can read it
directly. Hosts with local adapter variables or a custom base package
rebuild their public tables so changes remain visible. Register
extensions from their source packages before compiling. The generated
`MarshalBytecode(p)` retains `main` and the class factory when present.
Use the runtime subpackages to link the same extensions for publication
and playback.

```go
import (
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
    host "example.org/app/host/runtime"
    ledger "example.org/app/ledger/runtime"
)

func load(image []byte, manifest ixgo2.Manifest) (*ixgo2.Program, error) {
    h := host.NewHost(ledger.ExtensionSpec())
    return h.Load(image, manifest)
}
```

The runtime subpackage's `NewHost()` returns an `ixgo2.Host`.
It sets the script target and captures the default bindings before extensions
run. Use `h.Inspect(image)` to create the manifest. Both `Inspect` and `Load`
derive the required entries from the linked program unless you set `h.Entries`.
Each link installs extensions and revisions in a private table.
Each extension owns its package path across calls, even without a fingerprint.
Conflicting registrations fail without changing the original. Direct method
bindings and revisions use the same canonical keys. Set overrides in the
returned host's `Contracts` using `path.T.M` or `path.(*T).M`. A zero
revision masks the default. For names without overrides, the linker
queries the generated table directly. For trusted images without a manifest,
`h.LoadBytecode(image)` checks the target and explicit entries without
consulting that table.
`h.RunBytecode(image)` also runs initialization and main once. Programs that
only compile sources can omit the table entirely at link time. Keep calls to
the runtime package's `NewHost` and `BindingContracts` out of global initializers
to preserve this separation.

Use `h.Entries = []string{"main", "Run"}` to select explicit roots.
`h.Clone()` copies editable configuration. `opts, bindings, err := h.Snapshot()`
applies the adapters and returns private copies for advanced use. Handwritten
hosts can start with `ixgo2.NewHost(opts, bindings)` to check the table.

One `go generate` directive updates both packages. A custom output filename
applies in both directories. Removing `-runtime` and regenerating removes
the paired runtime file. Use `-check` to detect stale files without
rewriting them.

### Compare generated binding policies

Generated hosts and extensions expose `BindingContract(name) uint64`.
It searches a sorted, read-only table and returns zero for unknown names.
Iterate with `for name, id := range BindingContracts` or use
`maps.Collect(BindingContracts)` to make an editable copy. A split host
shares the runtime table. A specialized player keeps only retained adapters.
`Inspect` records the revisions used by the image and `Load` checks them.
The JSON manifest quotes nonzero revisions to preserve all 64 bits in JavaScript.

The numeric revisions cover generated call conventions,
including direct dispatch, opaque `any` vs. `WithNative` write-back, argument
forwarding vs. unwrapping, callback conversions and extension identity.
They do not fingerprint ordinary Go implementations, mutable registrations,
base libraries, or the entire type archive. Use source fingerprints and the
loader's ABI checks alongside these values. Version custom behavior separately.
The digests detect drift in trusted builds and do not authenticate a release.

Local `HostFunc` and `HostAsync` initializers now use import paths in their
contracts. Renaming the runtime import leaves the contract unchanged.
When upgrading a host with these local adapters, regenerate its bindings
and publish a fresh manifest for images that use them.

### Specialize the runtime for one image

For a fixed application, save the entry points with
`ixgo2.MarshalEntryPoints`. After generating the normal files, run the
`trim` command with the same host options, or add `-extension path`
and the same export selection for an extension. Supply both `-image` and
`-overlay`. The command enables `-runtime` automatically. To reuse a
`go generate` directive, pass the image and overlay through the environment.
Run this example in a host package with a runtime entry point in
`./cmd/runtime`.

```sh
out=$(mktemp -d)
IXGO2GEN_IMAGE="$PWD/project.ixb" IXGO2GEN_OVERLAY="$out/overlay.json" \
    go generate -run=ixgo2gen .
go build -overlay="$out/overlay.json" -o "$out/app" ./cmd/runtime
```

Run the generation step for each extension with the same absolute image
and overlay paths before building. Use a fresh overlay for each image.
The overlay replaces only the generated runtime table for that build. It
retains the functions listed by `ixgo2.BytecodeImports`, package
initialization, type registrations, source fingerprints and custom base
bindings. It skips the optional `-xgolib` table when the image never
calls a preset package. Explicit package replacements stay in effect.
The generated runtime imports `runtime/scriptreflect` for script reflection
queries and `runtime/exactconst` for constant declarations exposed to the host
by `ExposeMethods`. Ordinary script literals need neither package.
Optional optimizations that need
an omitted host dependency fall back to normal execution. Keep the full table
for runtimes that load multiple applications.

## Extend an existing XGo host

Give each optional library its own adapter package. To discover the
supported exports, give the generator the library's Go import path.

```go
//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen ext example.org/ledger
```

Run `go generate .` in that package. The generated `bindings_gen.go`
contains public declarations and bindings. Use `h.RegisterExtensions(specs...)`
to add packages for explicit import. For a class project, pass a single
option to the generated builder or to `h.With`.

```go
opt := xgo.WithExtensions("main.flow", ledger.ExtensionSpec(), units.ExtensionSpec().As("metrics"))
configured, err := h.With(opt)
```

For an intentional replacement use `h.AddPackage(spec.PackagePath, spec.Declarations, spec.Bindings())`.

The import applies to the project containing `main.flow` and its work
classes. For an unknown project the package remains available for explicit
imports. An alias, package or binding conflict leaves the host unchanged.
An empty alias uses the name in the extension's package declaration.
If an unnamed import in `gox.mod` needs an archive or an importer to
determine its name, compilation checks for collisions when it resolves it.
Registration copies only the tables it updates. Use `h.Clone()` before
editing existing source packages, compiler options or the type archive.

By default the generator discovers compatible package functions, constants,
`error` variables and named structs with exported methods. It honors
`//ixgo:exclude` on package functions. Review the generated declarations
when updating a library. To restrict the public API, list the desired
names after the path, for example `ext example.org/ledger Account Closed Double`.
The generator still includes the package's XGo marker if present.
Use `-report-skipped` to see which signatures discovery rejected and why.

* Select structs whose zero value is usable. The first call allocates a
  native receiver. The generator skips methods with unsupported signatures.
* Script packages read error sentinels at initialization and preserve native
  identity. Assignments to the script variable stay local to the instance.
* For custom logic, place interpreted functions, including generic entry
  points, in `_script/*.go`. Put their Go helpers in `adapters.go` or
  `runtime/adapters.go` with `-runtime`. Discovery follows the target and
  build tags, skipping tests and files that import `"C"`. An explicit list
  such as `_script/events.go callbacks.go` replaces discovery and bypasses
  build constraints. With `-runtime`, `callbacks.go` resolves to
  `runtime/callbacks.go`.
* Public signatures use built-in types and declarations in this package.
  Implementation files can use imports and private helpers. The compiler
  can reuse the public types without retaining the implementation as
  part of the framework archive.

See [TestGeneratedExtension](host_test.go) for a complete example.

### Generic callbacks on extension objects

Selecting a receiver also discovers XGo generic methods that register a
callback using a sample struct. For example, the native package can define
the following entry and an exported helper with any name.

```go
func XGot_Bus_XGox_Watch[E any](b *Bus, handle func(E) error) {
    var sample E
    RegisterEvent(b, sample, handle)
}
```

The helper must have signature `func(*Bus, any, any)`. It receives the
native sample and a callback accepting `any` with the original results.
It can use the sample's type to decode a value and pass that value to
the callback. The adapter restores the script type before invoking
`handle`. The generated host uses `github.com/goplus/reflectx` for named
structs. Run `go mod tidy` in the extension module after first generation.

Discovery checks the two statements and argument order in the target's
Go files. It requires one unconstrained type parameter and a callback
with one input. Additional behavior in the body needs an explicit script
implementation. A matching `_script` entry takes precedence. The generator
adds the `__0` spelling for an unnumbered method when available. See
[TestExtensionCallbacks](host_test.go) for examples of the selection rules.

## Generate a runnable XGo host

For a framework with a `gox.mod` file and zero-value class receivers, add
one directive to a Go file in the host package.

```go
//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen host
```

Run `go generate .`. By default, `host` looks for the nearest `gox.mod`
in the current directory or its parents, even across a nested `go.mod`.
It uses that directory for `go list` and relative package arguments.
Each run reads native package files once and shares their syntax trees
among discovery passes. The target, build tags and file snapshots belong
to that run. Only files selected as script source enter the generated host.

Output stays in the host directory unless you specify `-o`. An explicit
`-dir` or `-gox` disables the search. A relative `-gox` uses `-dir`, which
defaults to the current directory in that case.

To keep generated bindings and class helpers out of a library's public
API, put them in a Go `internal` package and call `hostgen.NewHost()`
from the library.

```go
//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen host -o internal/hostgen -classpkg ../projects
```

Both output paths start at the command's working directory. Under
`go generate` this is the directory containing the directive. The example
writes `internal/hostgen/api.zip`, `internal/hostgen/bindings_gen.go` and
`../projects/classes_gen.go`. Generation creates missing directories.
`-check` leaves them untouched.

With `host`, an extensionless `-o` selects a directory. Its last component
supplies the Go package name unless you specify `-pkg` or a manifest.
Use `-o path/to/custom.zip` to choose an archive name.

The archive stores indexed type data in `<import path>.ixapi` entries.
Run the generator from the host module with the same Go toolchain and
`golang.org/x/tools` version as its compiler. A newer generator can write
an export format an older compiler cannot read. After a target, API or
toolchain change, regenerate the bindings and archive together. A frontend
that only understands the previous `.a` layout must be upgraded before
loading a new archive. Offline bytecode runtimes do not read the archive.

Set `GOWORK` to an absolute workspace path to include local
module overrides in the type archive. By default the exporter ignores
parent workspaces. The generated `NewHost` embeds the type archive and builds a
fresh binding table. The generated files can be committed together.

```go
func run(scripts fs.FS) (int, error) {
    return NewHost().RunFS(scripts)
}
```

With no manifest, `host` selects supported package functions, constants
and methods of the project and work classes. New compatible exports are
picked up when you regenerate.
For the standard `XGot_T_Main(interface{ MainEntry() })` contract, the
generated adapter invokes the real framework entry with a script callback.
See the [standalone integration test](host_test.go).

Use `-report-skipped` with `host` or `ext` to see why the generator
skipped functions, methods or constants. Reports go to stderr and include
source locations when available. The flag leaves generated files and exit
status unchanged. Combine it with `-check` to review omissions while
checking for stale output.

To require specific calls, list exact function and method names in a
`-require` manifest or name required package functions after the `ext`
path. Selecting an extension struct still skips unsupported methods.

### Optional packages and declaration hints

Start with `host`. Add arguments only when a script needs code outside
the framework packages listed in `gox.mod`. Put flags before the paths.

```go
//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen host -xgolib -- ./extra ./internal/lib/run.go
```

The optional `--` separates flags from package and file arguments.
This example exposes supported exports from `./extra` and interprets
`run.go` in the VM. The other files in `./internal/lib` stay private.
The paths `.`, `..` and paths beginning with `./` or `../` resolve
relative to the selected framework directory. Use specific directories,
files or Go import paths. Only files in the target build participate.

Use `-xgolib` to include the shared [XGo library](../../stdlib/xgolib/).
The framework module or workspace must resolve ixgo2. The generator reads
the [direct imports](../../stdlib/xgolib/imports/imports.go) with
`go list -mod=readonly` for the type archive. Local packages named by
import path share this query. Extra packages and patterns can require
another query when the index cannot resolve them. The framework needs no
separate list of XGo dependencies. The library is opt-in so a minimal
framework can keep its existing script API and its own module dependencies.

The preset provides the packages used by XGo syntax and the supported
functions from `strings`, `strconv` and `github.com/qiniu/x/stringslice`.
This covers calls such as `"2.5".float` and `words.capitalize.join(" ")`.
It also adds `stringutil.Capitalize`, `stringutil.Concat`, `json.Valid`,
`regexp.MatchString`, `regexp.QuoteMeta` and the typed sort and search
helpers in the [shared library](../../stdlib/internal/basic/bindings.json).

The generator skips functions already provided by the interpreter, such
as [`strings.Split`](../../internal/engine/library.go). Each host gets a fresh table
from `Bindings()` for both compilation and bytecode reload. Selecting
a package or even a single file from it explicitly replaces that package's
entire preset. For a fixed set of functions use `-require`.

Automatic `host` discovery checks exported generic functions and
functions taking a nonempty interface declared in the same file or
inline. It can run the whole file in the VM, including private helpers
and constants. Keep ordinary native functions, methods, package
variables and `init` in separate files. A candidate cannot rely on
private declarations in other files or imports for side effects.

For dynamic class projects a mixed file can also supply generic XGo
methods named `XGot_Class_XGox_Method`. The first argument must be a
local handle interface implemented by the declared project or work
base. Only those methods and their used imports enter the script.
They must pass the same dependency checks as an explicit function
selection. An explicit selection for the file takes precedence.

Fully selected packages can also supply synchronous higher-order functions
such as `Retry(n int, run func() bool)`. Each callback must be called
directly in the body, including by a direct `defer`. Nil checks are allowed.
The generator also follows a single call to an exported helper under the
package's own `internal/` directory. The command must forward all its
parameters in order and may then pass fixed package functions or the
results of `func() func()` factories. Each factory runs once on entry,
before any nil check or loop, even when the loop has no iterations.
The helper must use all callbacks synchronously. The generator
checks the specialized body in the original command's import scope.
Only the dependencies used by that body receive bindings. If the generated
package cannot import an internal dependency, discovery keeps the public
command native.

Other forwarding, closure captures, and goroutines keep the function
native. The signature must use supported slots and the
body must pass the same dependency checks as an explicit selection.
A function also stays native if omitting a private declaration would
change which code runs, such as a package-defined `recover` becoming
the Go builtin.
A file selection still takes precedence. Type archives and individual
file grants never enable discovery of sibling functions.

A native function that depends on private package state can still run
on the calling goroutine. The generator infers `EffectCallbackOnce` for
a single callback invoked directly at most once. It skips loops, jumps
back into the function body, compiler directives, platform-specific
implementations and callbacks that can escape. At runtime, small scalar
callbacks can use this path only if the remaining budget covers the call
and its continuation. Debugging, suspension and nested callbacks retain
the resumable path. A host must support both paths because a different
script callback or a shorter budget can change the decision.

The generator checks dependencies against the target Go build. It
accepts supported native calls within the package, builtins, selected
packages and bindable internal helpers. It respects exclusions and
single-file selections. If a file fails these checks, `skip source`
reports the reason and native discovery continues. This check determines
whether the VM can call the dependencies. A native helper can still
have side effects.

Keep package grants and framework rules alongside the generation command
in the host's `generate.go`.

```go
package host

//ixgo:package example.org/tools
//ixgo:source loops.go Lookup
//ixgo:exclude SetDebug ResetSession
//ixgo:forward Board.Send.payload

//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen host
```

During `go generate`, automatic `host` discovery reads directives from
the file containing the command (`GOFILE`). A file without directives
needs no special handling. To run the generator directly or select a
different file, pass `-hints generate.go`. This path is relative to the
working directory, takes precedence over `GOFILE` and must contain directives.
Directives use space-separated arguments. Package grants and instance
functions use Go import paths. The other directives target a single primary framework
package. Generation fails on missing targets or conflicts.

| Host directive | Effect |
| --- | --- |
| `//ixgo:package example.org/tools` | Expose supported exports from an additional package, just like a package argument. |
| `//ixgo:instance os.Getenv` | Bind one package function per instance using its Go signature. |
| `//ixgo:source loops.go` | Interpret a file from the target build, even if automatic discovery would skip it. |
| `//ixgo:source Lookup` | Interpret one exported package function from a mixed Go file. |
| `//ixgo:exclude SetDebug` | Keep an exported package function private to the host. |
| `//ixgo:forward Board.Send.payload` | Pass a native method's named `any` argument through with its script identity intact. |
| `//ixgo:scoped-exit Around Leave Done` | Authorize an unconditional class exit inside a selected script scope. |

Selecting functions by name includes just those declarations and their
used imports, in place of automatic discovery for that file. Other
declarations retain normal native discovery. Generation fails if a
selected function depends on private helpers, package variables or
unsupported calls, carries a compiler directive, or comes from a file
with dot or side-effect imports. Select the whole file or individual
functions from it once per host.

Dynamic class hosts restore attached object identity when native handles
return through an `any` callback on the same instance. Generated value
bindings also restore records, opaque values and single-payload wrappers
by exact Go type, including aliases from another package. The same
argument can be inspected by native code and later delivered to a script.
No per-parameter hint is needed for this round trip. A custom adapter
that must see the script representation itself can opt into `forward`.

Value bindings are retained by image specialization. Hosts writing their
own bindings can register `runtime.RecordType[T]()` or
`runtime.WrappedType[T](pack, unpack)` under a qualified script type name.
Register a single script type for each Go type. Opaque values can cross
as values or interface elements. Writable projection of their private
representation through a pointer is unsupported. Register the same
value bindings when loading a published image.

For environment reads, prefer `InstanceConfig.LookupEnv` for fallback
lookups or `InstanceConfig.Getenv` for a full override. Both work without
a directive. Explicit bindings keep precedence over the VM defaults.

Use `//ixgo:instance os.Getenv` to supply a per-instance implementation
of a package function with a direct native adapter. Call the generated
`SetGetenv(instance, fn)` before `RunInit` or while the instance is idle.
With `-runtime`, the setter lives in the runtime package. An unset or
reset function (`fn == nil`) returns zero values. The directive never
calls the original Go function and grants no sibling functions.
Functions with the same name would generate the same setter and are
rejected. The bytecode keeps its ordinary native signature, so a loader
can also provide a plain Go function. When an image omits the import,
trimming leaves a no-op setter and removes the binding.

For dynamic classes the generator can prove that an exit is local to a
synchronous callback. For example, both classes may have a method
`Leave(r Reason)` whose first branch is `if r == Done { panic(3) }`.
A selected source function can then catch exactly this signal.

```go
func Around(run func()) {
    defer func() {
        if v := recover(); v != nil && v != 3 {
            panic(v)
        }
    }()
    run()
}
```

The method may be promoted through embedded values. The branch may also
call a zero-argument helper in the framework's own internal packages.
Its only statement must panic with that constant. A method call requires
a direct pointer receiver held in a package variable. The recovery test
can call an imported predicate whose only statement compares the input
against the same typed constant. Side effects on the exit path, mutable
signals, pointer embeddings, platform-specific implementations and
unavailable adapters keep the ordinary call path. No names are reserved
for this optimization.

An explicit `//ixgo:scoped-exit Around Leave Done` takes precedence over
inference and asserts the same contract. For a valid project or work receiver,
`Leave(Done)` never returns to the callback and the enclosing
`Around(func(){ receiver.Leave(Done) })` has no observable effect.
Use it only when both classes meet that contract. `Around` must be a
selected source function taking one `func()`, and both classes must
bind a method taking the type of the exported, int-based constant
`Done`. The generator tracks imported recovery functions and rejects
unresolved references, package state and calls to local helpers.

Both generated `NewHost` functions capture the defaults before extensions
run. Custom loaders can set `LoadOptions.ScopedExits` from `ScopedExits(b)`
on a fresh binding table, then apply overrides. Replacing a dependency
disables the shortcut. Runtime-only hosts can omit unused
methods during trimming. See [ScopedExit](../../runtime/host.go).

Existing directives in framework and extra packages still work.
Place `//ixgo:source` on its own line before `package`, or place
`//ixgo:exclude` and `//ixgo:forward payload` directly above a native
function or method. See [TestHostHints and TestGenerateHost](host_test.go).

Shared files contribute their direct imports and the exported package
functions they reference. The VM can call helpers in Go `internal`
packages without adding their type data to the script API. To include an
internal package in the archive, select it explicitly. For native classes
the generator can also infer local interface handles used by these calls
when the receiver or returned implementation is unambiguous.

Use `-check` to check all generated files without writing them. For a
fixed allowlist or custom ownership, `host -require` uses an explicit
manifest instead of discovery. The preset and declaration hints are
specific to automatic host discovery.

### Projects with work classes

The same `host` command recognizes a project with a single work base.
For example, a framework can declare these classes in `gox.mod`.

```text
project main.plan Plan example.org/host/planner
class -embed *.task TaskBase
```

The native package exports two distinct base structs and a launcher such as
`XGot_Plan_Main(p interface{ MainEntry() }, jobs ...Task)`. The work
parameter can also use `...interface{ Main() }`. Generate in a separate
host package. In addition to the archive and bindings, the tool writes
`dynplanner/classes_gen.go`. It creates the concrete Go types that embed
the framework bases and connect the native entry points to each script
instance. No manifest or handwritten adapters are required.

The compiler receives the generated storage layouts and method sets as
[`NativeHandle`](../../runtime/host.go) entries. It derives each method
signature from its host adapter and emits callable entries only for reachable
methods. Methods with the same adapter prefix, interface and argument
conversion share a `NativeMethodSet`. Multiple native interfaces can supply
methods on one script receiver without extra forwarding functions.
Each generated interface embeds just the methods granted by the framework.
Other concrete methods stay on the receiver.

For ordinary objects, `NativeHandle{Access: ixgo2.OptionalHandle}` supplies
`XgoAttach(any)` and `XgoNative() any` directly. A nil receiver returns nil
on read and panics on write.

The generator uses `ixgo2.ManagedHandle` for class bases and explicit
`storage` declarations. The compiler emits the initializer call, shared
service updates and scalar attachment arguments directly in bytecode.
A bare view has only a getter. Reading through a nil receiver panics.
An initializer that returns nil runs again on the next unbound read.
Neither access mode needs script source. Custom storage and identity-aware
results keep their own accessors.

For wrapped values the generator adds `NativeValueType` declarations
to the compiler bindings. It lists `XgoNative` as a value method, so only
values with an explicit getter expose their payload through the host adapter.
The compiler reads the receiver payload, converts
opaque arguments, and writes any replacement payload back through the original
pointer. Source methods still handle operations that require a shared
address, such as copying between two
potentially aliased lists. A split player needs only the runtime bindings,
including any reachable callbacks.

Both `class -embed *.task TaskBase` and `class *.task TaskBase` work.
With `-embed` the host uses the initialized fields on the project. Without
it the host takes the original instances in the order XGo passes them
to the launcher. Work classes that have no entry method still receive
their host attachment. Their registered entry callback is nil.

When a native object comes back through an `any` result or an `any` callback
argument, the VM can recover its registered script pointer. Generated projects and work
objects implement [CallbackOwner](../../runtime/host.go) using their existing
attachment. Each clone has its own identity. Detached handles and objects
from a different instance stay native. A direct constructor or attach call
still receives the original Go object.

`app.RunMain()` starts the native framework from XGo's generated main.
To configure the project first, use the generated typed constructor. With a
split host it lives in the runtime subpackage, imported here as `player`.

```go
app, err := host.NewBuilder().Compile(files)
if err != nil { return err }
plan, err := player.Instantiate(app)
if err != nil { return err }
plan.Main()
```

`Instantiate` checks the entry before running setup functions or package
initializers. It returns `(*dynplanner.Plan, error)`. A host that already
initialized an instance can still call `XgoNewPlan(i)` directly.
An explicit script main retains its own startup logic. See the
[end-to-end examples](host_test.go).

- `-classpkg ../projects` sets the class package directory relative to
  the working directory. Without this flag the default `dyn<framework>`
  lives under the host output directory. The enclosing Go module determines
  the import path even on the first run.
- The framework receives the original objects in declaration order. It
  owns storage and initialization and can declare only the hooks it needs.
  A framework whose work type is `Task` can support clones and groups
  through two small Go interfaces.

  ```go
  type Clone interface { XGoCloneMain(Task) }
  type Groups interface {
      XGoGroupClass(string) string
      XGoSetGroup(string, []Task)
  }
  ```

  A work class reports its name through `XGoClassName() string`. Both the
  project and work classes expose `XGoFieldPtr(string) any`. See how
  [the planner host](host_test.go) keeps its framework independent of the VM.
- The generated runtime binds the framework entry directly to
  `ixgo2.BindClasses(model)`. Compilation resolves class methods, live fields and
  group prototypes. The VM checks instance ownership before calling the
  factory, forks from the current parent and publishes complete group slices.
  Use `p.Original("Batch")` to look up a typed original. An unknown name
  returns nil. `p.NewWork(name)` creates a native object in the same project
  for a clone or a new group member. Its script state is attached by the
  clone or group hook. Clone from a parent of the same class in the same
  project. An original or a group member can be a parent, never a target.
  The hook panics on invalid ownership before changing script state.
  Read the project with `w.Owner()`. Even a native shallow copy retains
  its project. The owner, original index and script storage stay private.
  If the embedded base already provides `Original`, `NewWork`, `Group` or
  `Owner`, the generator appends underscores to the corresponding helper.

  For a custom lifecycle, use `classes.Model().Register(obj, instance)` with
  `dynamic.NewInstance` or another implementation of `runtime.ClassInstance`.
  Entry, clone and field access always use the attached instance.
  Its `FieldPtr` uses the shared class layout and returns the same live
  pointer on repeated calls. Address methods run once at attachment time.
  These methods survive entry-point trimming. No separate installation step
  or per-project setup source is required. A hand-written host can invoke the
  same checked VM primitive with `instance.ClassRuntime().Mount(model, root,
  works)` and keep only its native ownership callbacks in `ClassModel`.
- The generator infers the prefix and required hooks from the entry
  interfaces, including embedded methods. Only exact signatures that
  the native bases do not supply are considered. The
  [job queue](../../examples/classhost/) declares `JobClassName`,
  `JobCloneMain`, `JobGroupClass` and `JobSetGroup` and needs no flags
  or field accessor. Either group method enables the pair. Inferred pairs
  leave an existing native method in place on each receiver. Explicit
  `-classhooks` generates the entire selected set, including overrides.
- If the launcher leaves all hooks optional, the generator emits the
  complete `XGo` set. When mixing required and optional hooks, pass
  `-classhooks` to specify the complete set you need. All required hooks
  that the generator supplies must share one prefix. If prefixes conflict,
  `host` reports both before writing any files, including when the class
  package is inferred. A prefix alone selects all hooks,
  `-classhooks=:fields,groups` selects two with the `XGo` prefix, and
  `-classhooks=Job:name,clone,groups` selects three with a custom prefix.
  Use `-classhooks=-` for entry callbacks and object identity alone.

  | Capability | Generated methods with the default prefix |
  | --- | --- |
  | `name` | `XGoClassName` on work classes |
  | `fields` | `XGoFieldPtr` on both project and work classes |
  | `clone` | `XGoCloneMain` on work classes |
  | `groups` | `XGoGroupClass`, `XGoSetGroup` and `Group` on the project |

  Omitting `groups` leaves a native method named `Group` available.
  Omitting `fields` retains copy methods needed by clones without exposing
  field addresses. The launcher can require generated methods directly.
  The generator checks the wrappers against both launcher interfaces
  before writing files. Script calls outside the launcher keep the
  original named interface requirements.

  Group members must belong to the same project and class. Remove an item
  from its old group before assigning it elsewhere. `Group` returns a
  snapshot of the order with live item pointers. The host serializes writes.
  A callback can update a different group using independent items.

  Keep the same hook selection when generating a split runtime or using
  `trim`. For partial selections, the launcher's binding contract includes
  the prefix and the selected set. A publisher can check the manifest with
  `Load`. The order of the options does not affect the contract.
- `-require` can supply additional packages, API exclusions
  and value semantics. The framework group automatically binds supported
  exports. Each selected `source_files` file contributes its direct imports
  and the exported package functions it actually uses. Calls to local
  framework functions use the same interface inference as shared files
  marked with `//ixgo:source`. Explicit import-only entries, function
  grants and receiver bindings take precedence.
- `-check` verifies the generated classes, bindings and archive together.

### Work methods and value types

With a native launcher, automatic `host` discovery keeps the work
interface separate from its concrete base. Scripts can call XGo
overloads declared on the base, such as `Write__0` and `Write__1`.
Shared source can also check for an optional interface when the input
interface matches the work contract and the base implements the asserted
methods. These methods stay on the concrete base. Assertions from `any`
alone do not grant methods.

The generator preserves the underlying width of Go scalars.
It also recognizes opaque structs with a public `NewT(...) T` constructor
in the framework package, including aliases to types in other packages.
Structs with public or embedded fields keep their usual record handling.

- A single `(*T).InitFrom(*T)`, `CloneFrom` or `CopyFrom` method supplies
  the clone operation. It must support copying from itself. Pointer
  methods write the updated struct back unless the generator can prove
  the struct stays unchanged. Reading an array element by value or
  updating a slice element preserves the receiver. Changing an array
  element, exposing a slice of an array or replacing a slice keeps the
  writeback. Unknown receiver calls and missing source also keep it.
- A wrapper with one private `any` field, `NewT(any) T`, `(T).Raw() any`
  and `(*T).Set(any)` can share its payload with the VM. The generator
  checks that the getter reads the field directly and the constructor
  returns an existing `T` unchanged or wraps the argument once. It also
  recognizes `store(unwrap(v))` when both functions are in the defining
  package, `store` only initializes the field and `unwrap` calls `Raw`
  only on an exact `T`. The nil-safe setter may replace the receiver with
  `NewT(v)` or assign the same `unwrap(v)` to the field. Extra work,
  missing source or multiple qualifying wrappers keep the native methods.
  See the [independent framework example](host_test.go).

Frameworks with different construction or ownership protocols can use
[host-managed projects](#host-managed-projects).

Use `host -require bindings.json` to limit callable exports to the reviewed
manifest, provide a custom launcher in `sources` or adapt host-owned objects.
Add `-xgolib` when the host also needs the standard XGo support library.
For a starting manifest use `init -o bindings.json`. It only creates a file once.

## Bind Go functions

Run these commands from a host module that depends on ixgo2. The output
directory must already exist. Use the same target for discovery and generation.

```sh
mkdir -p bindings
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen init \
    -o bindings/api.json -pkg bindings strconv sort
```

Review the list and keep only the functions scripts may call. For example,
this manifest selects two functions.

```json
{
  "package": "bindings",
  "bindings": [
    {"path": "strconv", "names": ["Atoi"]},
    {"path": "sort", "names": ["Ints"]}
  ]
}
```

```sh
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen api \
    -require bindings/api.json -o bindings/api.zip
```

For CI verification, use the reviewed manifest with `-require` and `-check`.
The command checks every generated output without modifying it.

```sh
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen host \
    -runtime -gox gox.mod -require bindings/api.json \
    -o internal/hostgen -check
```

The ZIP supplies type information for `xgofront.Config.API`. The adjacent
`bindings_gen.go` provides `bindings.Bindings()`. Pass the result to
`compiler.Compile` or use it in an XGo host.

```go
h := xgo.Host{Frontend: xgofront.Config{API: api}, Bindings: bindings.Bindings()}
p, err := h.CompileFS(scripts)
```

For an exact Go signature, the generator asks `compiler.HasDirectAdapter`
whether the runtime can call the function directly, including typed variadic
functions. Explicit effects and native argument conversions keep their wrappers.

When several functions need the same static adapter, the generator can
share its code and bind each function once during package initialization.
Each call to `Bindings()` returns a fresh map. Editing it leaves other hosts
unchanged. Image overlays can still drop individual functions.

For Go adapters alone, run `api`, omit `-gox` and use `-require` with `-o bindings/host_gen.go`.
For a [type archive alone](../../xgofront/README.md#type-information), pass import
paths to `api` without `-require`.

## Bind XGo classes

With no import paths, `init -o bindings.json` reads `gox.mod` in the working directory.
Use `-gox` to select a different file. Pass `-gox` when generating the ZIP
to include the project declarations.

```sh
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen init -o bindings.json
# Review the functions, constants and methods before generating bindings.
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen api \
    -gox gox.mod -require bindings.json -o api.zip
```

Only the declared project and work classes contribute method candidates.
Each `proxy_types` entry lists a struct and the methods to expose.
Keep overload names intact so the XGo frontend can select the right method.

```json
{
  "path": "example.org/events/v2",
  "names": ["Score"],
  "proxy_types": {"Counter": ["Add__0", "Add__1", "Read"]}
}
```

The proxy hides native fields. Its first method call creates a host object
with `new(T)` unless the host supplied a handle. Copies made after that call
share the same object. A nil pointer receiver stays nil. Check that each
selected type has a usable zero value or provide a handle during startup.
The host owns constructors and custom launchers. See the
[Ledger example](../../examples/autobind/main.go).

### Host-managed projects

Run `ixgo2gen host -classpkg classes` to derive the project factory and
work adapters from the framework declaration. The classes package exposes
the concrete `New` constructor and `Model` for VM attachment. If a generated
type already owns either name, the generator appends underscores to the
constructor name until it is available. The generated `NewHost()`
accepts both class projects and plain scripts. See the
[project factory test](host_test.go).

A handwritten host can call [`Host.WithLifecycle`](../../xgo/classes.go)
with a factory name, optional launcher, work argument selection, clone flag
and field rules. The framework provides `XgoAttach` for each base and
`XgoNative` for the project. Bind the framework entry to `ixgo2.BindClasses(model)`.
Its `New` and `Lookup` callbacks provide native handles. `Register` receives
a `runtime.ClassInstance` for each object. `Group` receives the operation
that publishes an entire group. The VM retains entry points, field addresses
and clone rules in the class plan. See the [field tests](../../xgo/mount_test.go)
and the [adapter for multiple work types](../../xgo/work_groups_test.go).

Use `Host.OnSource` for custom AST changes. For a standalone inspection
of a class project, call `xgo.DiscoverClasses(src, src.Project)` in the
hook. See [TestDiscoverClasses](../../xgo/classes_test.go).
`CompileProject` requires a linked lifecycle. Rebuild host bindings, images
and publication manifests together when changing the class protocol.

## Configure bindings in Go

The [gen package](../../gen/) provides the same manifest as a Go struct.
Use [the executable example](../../gen/object_test.go) to write a
`gen.HostSpec` to standard output. Save the example as a separate command
with a `main` function, then run it before the generator.

```sh
go run ./cmd/spec > bindings.json
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen api -require bindings.json -o bindings_gen.go
```

`gen.Handle[*image.RGBA]` selects a live receiver and
`gen.Value[image.Rectangle]` selects a value receiver. Both infer the
defining package and type name. The generator checks the selected method
names and signatures for the target. List argument and result handles in
`Package.Handles` separately. Existing JSON files work unchanged.

## Bind existing host objects

Use `objects` when the host owns the receiver. The [objects example](../../examples/objects/)
exposes a customer's ledger and two package symbols in the same manifest.

```json
{
  "package": "main",
  "bindings": [{
    "path": "github.com/joeykchen/ixgo2/examples/autobind/ledger",
    "names": ["HourlyRate", "Cost"],
    "objects": {"Ledger": {"resolve": "bookOf", "methods": ["Credit"]}}
  }]
}
```

The generator supplies the script type, `(*Ledger).XgoAttach(any)`,
`(*Ledger).XgoNative() any` and the selected method. Pass the customer's
handle to `XgoAttach` during startup. Each call resolves the live receiver
in the host package with a function like this one.

```go
func bookOf(owner any) *ledger.Ledger { return &owner.(*customer).book }
```

If the handle already holds `*ledger.Ledger`, omit `resolve` and attach
that pointer directly. For an interface `T` the handle must implement `T`.
The default adapter maps nil to the zero value. An incompatible handle
fails a type assertion. A custom resolver controls its own nil behavior.

To track a public Go interface, use its local name as the grant. For
example, this object follows additions to `Document`, including embedded
methods. The host handles `On*` callbacks separately. Only `SaveAs` is
added from outside the interface.

```json
{"objects": {"File": {"interface": "Document", "exclude": ["On*"], "methods": ["SaveAs"]}}}
```

The receiver must match every selected signature. Exclusions must match
exported interface methods. A missing method, incompatible signature or
unsupported conversion fails generation. Private methods and unrelated
receiver methods stay hidden. Use `methods` alone for a fixed allowlist.

To start from a list of candidates, run one of these commands in the host.
The first reads project and work classes. The second scans exported
structs and interfaces in the specified package.

```sh
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen init -o candidates.json -objects -gox gox.mod
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen init -o go.json -objects example.org/accounts
```

Review each receiver and method before using `-require`. Object methods
may be promoted. Object methods and functions using handles support multiple
results and variadic scalar arguments. They accept the same scalar, array,
map, slice, `any` and `error` slots as package functions, plus declared handles
and callback parameters. Each handle in a result tuple uses the same per-instance
identity table, including calls such as `Open(name) (*File, error)`.
Receivers can be non-generic structs or ordinary interfaces. The following
options belong to a single binding group.

- `storage` configures the script receiver. For example,
  `"storage": {"embed": "Events", "init": "Create", "shared": {"Stats": "View"}}`
  embeds a simple handle holder, creates a handle on the first unbound
  access and keeps the Stats view in sync when attaching a new handle.
  Give a shared view `"storage": {}` to omit its own setter. An optional
  `"attach": [{"name": "Restored", "type": "bool"}]` adds a field and a
  positional argument to `XgoAttach`. These options apply to host objects.
  Value objects use their own storage.
- `sources` lists individual Go files relative to the generated Go file.
  They are embedded as script sources. If a file declares a selected type,
  it supplies that type and its `XgoNative() any` method. The generator
  still emits the selected methods. Use this for custom state or embedding.
- `handles` lists local argument and result types such as `["*Account", "Named"]`.
  An undeclared type gets a handle with no additional method grants.
  The script value supplies `XgoNative() any`. Its result must match the
  Go parameter type. A custom pointer accessor must handle nil if allowed.
- `handle_methods` on an object with an `interface` generates the script
  interface for arguments and callbacks. For example, `{"interface":"Document",
  "handle_methods":["Read"]}` gives a callback's `Document` parameter
  `XgoNative` and the generated `Read` signature. Select only bound methods.
  The interface is also a handle, so omit it from `handles`. For an existing
  script instance, map `Document` in `callback_inputs` to its host resolver.
- `unwrap_any` converts objects passed as `any` using `XgoNative`. Preserve
  script identity for selected arguments with `"forward": ["Send.data"]`
  on the corresponding receiver. By default all `any` values pass through.
- For package functions with `unwrap` and the exact Go signature
  `func(any, any) bool`, the generator uses `ixgo2.HostPredicate`.
  The script applies `unwrap` to both arguments.
- Object getters and commands share typed method adapters. They resolve the
  receiver on every call. Getters return one scalar. Commands take up to
  three scalars, or up to two arguments mixing scalars and `any`. Supported
  scalars include named types based on `bool`, `int`, `int64`, `float64`
  and `string`. Width changes, checked enums, variadic arguments and
  scoped exits keep their explicit frame conversions.
- `literals` exports selected constants as untyped values. With `-runtime`,
  the compiler binds booleans, strings and exactly representable 64-bit
  numbers directly. Other constants keep their full precision in source.
  For an argument of an unexported defined `int` type, list the permitted constants of
  that type here. Other integer values are rejected at the call.
- `scalars` maps exported named scalars to script aliases, for example
  `{"Key":"int"}`. Package functions, object methods, callbacks and record
  fields all use the selected width. Package functions that only need Go
  conversions keep their public binding name and variadic signature.
  Check the range before narrowing, as Go integer conversions may truncate.
- `records` lists flat exported structs with basic or mapped-scalar fields,
  such as `["Color", "*Options", "Status"]` (including exported aliases to
  non-generic structs). The generator declares the script struct and its
  `XgoNative() any` method (pointer receiver when prefixed with `*`), unpacks
  struct results across slots without heap boxing, and bridges matching
  parameters on functions and object methods. Within one binding group, list
  each Go parameter type once. Put additional names for that type in `aliases`.
  A `*T` entry accepts pointer parameters and still unpacks `T` results.
- Object method selection supports `exclude` (with `interface` or wildcard
  `methods`), `exclude_interfaces` to subtract methods of embedded interfaces,
  and `skip_unsupported` to skip wildcard-selected methods whose signatures
  use unsupported Go types while still reporting errors on explicit grants.
- Set `"value": true` to bind a struct with value semantics. The generated
  script type preserves value receivers, so a temporary can call value methods
  and satisfy interfaces. List methods that write the updated struct back to
  `native` in `mutating`. Use `unwrap` to name a script helper for `any`
  parameters. Functions can return these objects and pass them by value or
  pointer across binding groups. A `*T` argument shares a stable native
  address through `ixgo2.ValuePointer`. Two references to the same script
  variable share that address, including a pointer receiver of the same type.
  Copies have distinct addresses. The host may retain the argument if it
  serializes access with that instance. A field used this way cannot also
  expose a raw `*any` through `ScalarPointer`.
- Eligible value methods use typed adapters. A watched field can keep
  its updated value unboxed until an ordinary read needs a snapshot.
  Methods with a custom converter or a shared receiver use the ordinary
  binding. Regenerate bindings and rebuild published images together.
- A mutating method normally edits a shallow copy. A panic or an instance
  abort before writeback leaves the original struct intact. Changes to
  shared slice elements and map entries remain visible. When a `*T` receiver
  also takes a `*T` argument, it edits live storage even if the caller
  passes a different variable. These edits survive a panic or abort.
- A value object normally stores a native `T`. To store a different script
  representation, set `resolve` to a host function of type `func(any) T`.
  Both direct calls and call frames use it to reconstruct the receiver, as
  does `XgoNative`. Handle `nil` for the script zero value and an existing
  `T` for native results and writebacks from mutating methods. A value type
  and its Go aliases must share the same `resolve` setting.
- For a transparent wrapper `T`, set `"value": true, "payload": "Data"`
  when `NewT(any) T` unwraps one layer of `T` and `(T).Data() any` returns
  the stored value. The generator uses `NewT` as the resolver and emits
  `XgoData` for use with `unwrap`. It keeps nested wrappers intact when
  returning results. Selected calls to `NewT` and `(*T).Set(any)` use
  script assignments. Only choose this option when these operations have
  no additional effects and a nil setter receiver is a no-op.
- On value objects, `"watch": true` generates `XgoPtr()` for class field
  registration. Native values use a stable, read-only `*T` mirror through
  `ixgo2.WatchValue`. Payload wrappers share the live `*any` slot.
  `"clone": "CopyFrom"` generates `XgoClone()` using the selected
  `(*T).CopyFrom(*T)` method on the copy. The method must support copying
  from itself and is automatically included in `mutating`.
- `aliases` re-exports type aliases to bound value objects, records or scalars.
- Package-level `unwrap` selects a script helper for `any` parameters on `names`.
  Use a bare name for a local helper. In `pkg.Func`, the package name must
  identify one bound import path. `unwrap_any` also unwraps `[]any`/`...any` slices.
- `source_files` embeds Go files from the bound package's own directory.
  List filenames without directory components.
- `exclude` works with `auto` or wildcard `names`/`literals`. Use `skip_unsupported`
  to skip unsupported wildcard-selected functions, constants or object methods.
- `auto: true` binds supported exported functions, constants, scalar type aliases,
  referenced flat record structs and cross-package aliases to bound values or
  records. Object `methods` default to `["*"]`. Automatic selection skips symbols
  supplied by `sources` or `source_files` or listed in `exclude`. Explicit entries
  such as scalar width overrides in `scalars` take precedence.

### Returning host objects

List a pointer or named interface in `handles` and select its concrete
types in `objects` for the same import path. Receiver grants can appear in
any group for that package. Each group must list the handles it uses.
Functions and methods share conversions. See the [working fixture](testdata/objects/bindings.json)
and its [Go host](testdata/objects/api/api.go).

```json
{
  "path": "example.org/catalog",
  "names": ["Find", "Read"],
  "handles": ["Named", "*Item"],
  "objects": {
    "Item": {"methods": ["Name", "Self"]}
  }
}
```

For `Find() Named`, `Read(Named) string` and `(*Item).Self() *Item`,
the script can assert `Find().(*catalog.Item)` and pass that pointer to
`Read`. Every exported interface method must be selected on each eligible
implementation. The generator checks implementations with Go's type system.
An undeclared input-only interface accepts an attached object and the host
checks the native interface at the call. An unbound dynamic result raises
a script panic. Nil interfaces and typed nil pointers remain distinct.

Returned objects require direct bindings with generated storage. A live
wrapper strongly owns its native pointer. Returning the same pointer reuses
the wrapper in that interpreter instance, including after `XgoAttach`. A
second explicit attachment to an occupied pointer fails. Rebinding the
first wrapper or calling `XgoAttach(nil)` releases its old mapping. A value
copy keeps its own native pointer without taking over the mapping.

The identity index uses weak references. If the last script reference
to a wrapper disappears, the wrapper and its native object can be collected.
A later result for a pointer still held by Go can create a fresh wrapper.
Keep an explicit script reference when wrapper identity must persist.
Bytecode contains no live handles.

## Selecting overloads and groups

Names can use Go `path.Match` patterns. In `names` a pattern selects exported
functions, in `literals` it selects exported constants, and in `methods` or
`proxy_types` it selects exported methods of that receiver.

```json
{
  "path": "example.org/calendar",
  "literals": ["Day[1-7]"],
  "objects": {
    "Calendar": {"methods": ["Date__*", "Reset"]},
    "Slot": {"symbols": {"Name": "OriginalName"}}
  }
}
```

With neither `methods` nor `interface`, the keys under `symbols` select
the methods. Otherwise each alias must refer to a selected method. Exact names
stay fixed. Patterns can grant newly exported names on regeneration, so
review the generated diff. Unmatched patterns, overlapping selections
and unsupported signatures fail generation.

## Review and regeneration

Use `-check` with the usual generation command to compare all requested
outputs without writing them. For example, `api -require bindings.json -o api.zip -check` checks both the ZIP and Go bindings. Use the same toolchain and
target as generation. A top-level `build_tag` selects one Go build tag
for the generated file.

`init -o bindings.json` never overwrites a manifest. It skips built-in symbols and reports
unsupported signatures. Explicit Go imports discover package functions.
Class discovery also suggests integer, boolean and string constants of
basic types, except untyped runes. `-require` requires a single JSON object
and rejects unknown fields and unsupported selections.
Regenerate when signatures, the manifest or selected constants change. The optional top-level
`imports` list adds type information only.

To share adapters across libraries, set `base` to the Go import path
of a package that exports `func Bindings() ixgo2.Bindings`. Local bindings
win on key collisions. The base supplies runtime bindings only. Include
the type paths in `imports` when building an archive.

An exact entry in `names` can select an exported `error` variable. The script
receives its value at package initialization and can compare it with errors
returned by the host. Assignments in the script leave the Go variable unchanged.

An exact entry in `names` may also select a defined scalar or a flat struct
with exported, non-embedded fields of basic type. For example,
`{"path": "encoding/xml", "names": ["Name"]}` registers
`reflect.TypeFor[xml.Name]()` so fields of that type keep their identity
during data conversion. This grants no methods. Patterns still select only
functions.

For synchronous data conversion, list ordinary package functions in both
`names` and `native_args`, for example `"native_args": ["Unmarshal"]` for
`encoding/xml`. The function must take exactly one `any`, `[]any` or
`...any` argument and return a final `error`. Other parameters may use
static value types. The generated adapter uses `CallFrame.WithNative` or
`WithNativeArgs` and writes pointer changes back when the call returns.
The host must never retain these temporary values. This option excludes
callbacks, handles and intrinsic effects.

For a package function, `"intrinsics": {"Score": "pure"}` sets
`HostSpec.Effect`. If the runtime has a scalar register adapter, the
generator also sets `HostSpec.Direct` and omits the frame wrapper.
A custom `Invoke` always overrides the direct adapter, including on
bytecode reload. Mark a function `pure` only if its result depends on
its arguments alone. A `readonly` function may read host state. Both
promise no mutations, suspension or script callbacks. Discovery never
infers these properties.

- Functions support basic numeric types, booleans, strings, `any`, `error`,
  non-complex scalar slices and arrays, `[]any`, variadic arguments and
  multiple results. Maps can use `int`, `float64`, `string` or `bool` for
  keys and values. Use `handles` for local object pointers and interfaces.
  Generic functions and nested containers require wrappers.
- Callbacks support the same scalar, `any`, `error`, slice, array and map
  types as package functions, including variadic scalar tails. Arrays pass
  by value and maps retain shared storage. A host can retain the closure
  after the call returns. The generator selects `Action` and `Condition`
  for zero-argument actions and predicates. Fixed-arity listeners with one
  or two inputs and no results use `HostListener` or `HostListener2`.
  These adapters reuse argument storage on each event. Nested callbacks
  require wrappers.
- Proxy methods must be declared on `*T` for a non-generic struct. Only
  fixed scalar or slice arguments and at most one such result are supported.
  Promoted methods and reserved packages require wrappers.

[Generated example](testdata/host/bindings_gen.go) includes callbacks and
a versioned package path.

## Object callbacks

An object method such as `Watch([]Code, func(Code) bool)` can register a
script callback directly. The host decides when to invoke it. The generated
wrapper retains only the script closure, preserves nil callbacks, and passes
the result back to the caller. It does not start a goroutine.

For a Go package exporting `type Code int64` and
`type Sink interface { Watch([]Code, func(Code) bool) }`, a binding group
can expose the method on a script type named `Feed`.

```json
{
  "path": "example.org/stream",
  "scalars": {"Code": "int"},
  "objects": {
    "Sink": {
      "methods": ["Watch"],
      "script_type": "Feed",
      "symbols": {"Watch": "RegisterWatch"}
    }
  }
}
```

The script calls `feed.Watch([]int{1, 2}, func(code int) bool { return code == 2 })`.
The handle must implement the Go `Sink` interface. A public interface alias
also works. Mapping `Code` to `int` converts callback values at the boundary.
An incoming slice with different element types is copied, so the host
receives nil for nil input and mutations stay local. A slice with
identical element types shares storage.

Both `script_type` and `symbols` are optional. Use `script_type` to place
methods from several Go interfaces on one script receiver. Each method
can be granted once. Across binding groups, only one value object may
supply the receiver's wrapper. Give it a distinct script name from any
returned handle, proxy or receiver with explicit storage. Other methods
and input handles that use this value directly must accept its Go type.

Use `symbols` to retain an existing exported binding
name when replacing a handwritten adapter. By default the generator uses
`Xgo` followed by the Go receiver and method names.

### Returning a script object to a callback

For an event like `Listen(func(Peer))`, a host can pass the script's original
object back to the callback. Declare the script interface `Peer` in a
`sources` file, add `"callback_inputs": {"Peer": "lookupPeer"}` to the
binding group, and provide `func lookupPeer(p stream.Peer) any` in the host
package. Return the existing script instance associated with that exact
peer. Each registration retains its own callback and passes nil callbacks
through unchanged. The generated adapter calls the resolver at delivery
time and checks the result against the script interface. A nil result
becomes a nil script interface. Each configured
input must be a local exported interface used by a selected callback.

## Adding host functions

List Go files in an individual binding group's `adapters` array to expose
their exported top-level functions as members of that script package.
Each file belongs beside the generated Go adapters. By default this is
the host package. With `-runtime`, use `package runtime` in the `runtime/`
subdirectory for native helpers and custom resolvers. Keep script files
in the parent package's `_script/` directory. Use dedicated adapter files. All exported functions in them are selected, while
methods and unexported helpers stay private. Use the supported builtin
parameter and result types, including callbacks and variadic arguments.
The function bodies may use native packages. The generator only checks
the signatures and produces static calls for both native and Wasm builds.

An adapter file may also declare a static call-frame adapter directly.

```go
import ixgo2 "github.com/joeykchen/ixgo2/runtime"

var Share = ixgo2.HostFunc[func(any) any](func(f ixgo2.CallFrame) {
    f.SetAny(0, f.ScalarPointer(0))
})
```

Only exported variables initialized directly with `ixgo2.HostFunc[func(...)]`
or `ixgo2.HostAsync[func(...)]` and no explicit variable type are selected.
Use `HostAsync` for adapters that call `CallFrame.Suspend`. Ordinary variables
stay private.

If a script file in `sources` defines a function with the same name as a
selected native function, the script keeps the public name. Its body can
call the native function using the `Xgo` prefix, for example `XgoCompare`
inside `Compare`. The generator rejects collisions with this entry name.

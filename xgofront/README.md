# XGo in-memory front end

Use `Config.ReadFiles` with an `fs.FS` to collect the project's top-level
classes and helpers. The loader consults `gox.mod` and skips hidden files,
test files and subdirectories. A caller that already has the files can
supply a map directly. `Config.AST` lowers the package in memory, including on
Wasm. For execution, `xgo.Host` pairs this frontend with ixgo2. Its
`Compile` and `CompileFS` methods infer unqualified host function signatures. Use
`host.CompileAST(src)` after inspecting or modifying the lowered tree.
`Config.Generate` renders Go text for other tools.

Use `pkg, info, err := src.Check()` to inspect Go types, resolved symbols
and initializer order on the current AST. This optional check uses the
original imports and builtin signatures. To collect fewer facts, pass
a fresh `types.Info` with only the required maps initialized to
`src.CheckInfo(info)`. Both methods check the full package, including
function bodies. Recheck after editing the tree.
The Go backend checks against the supplied bindings itself, so calling
`Check` first is unnecessary for execution.

```go
src, err := (xgofront.Config{}).Generate(map[string][]byte{
    "hello.xgo": []byte("echo 42\n"),
})
```

Use `Config.Parse(files)` or `Config.ParseFS(root, names...)` to inspect multiple
views without compiling twice. With no names, `ParseFS` discovers source
files at the root of an `fs.FS`. Explicit names select only those files.
Paths in line directives are relative to this root.

```go
pkg, err := cfg.ParseFS(os.DirFS(dir), "main.xgo", "helper.xgo")
if err != nil {
    return err
}
tree, err := pkg.AST()
if err != nil {
    return err
}
source, err := pkg.ToSource()
```

To supply a framework or another package as source, set
`cfg.SourceDirs` to a `map[string]fs.FS` keyed by exact import path.
Each value is a package directory. It may mix Go and XGo files.
The compiler reads only reachable directories, preferring them over
module files and the type importer. No `go.mod` is required for this
mode. The host supplies the selected packages to the interpreter. The
following example imports `github.com/joeykchen/ixgo2/runtime` as `ixgo2`.

```go
host := xgo.Host{Frontend: cfg, Bindings: ixgo2.PrintBindings(out)}
prog, err := host.Compile(files)
```

`cfg.ASTFS(root)` and `host.CompileFS(root)` resolve local imports if the
root has a `go.mod`. Use `cfg.ParseModule(root)` to require a module and
get a `*Package`. The entry package needs an XGo source and can
include Go files. Build tags and the target select the Go files for both
in-memory and filesystem inputs. The entry always regenerates the XGo
declarations and skips `xgo_autogen.go`. Imported directories use a buildable
`xgo_autogen.go` in place of the original scripts.

`src.Files()` returns the complete package in initialization order, with
the companion Go files sorted by name before the lowered XGo tree. Use
`src.File` for the generated file alone. `Generate` and `ToSource` render only
that file. Keep the companion files alongside it when compiling the text.

The lowered tree exposes one `src.Dependencies` entry per source import
path. Each entry keeps the selected Go files, any checked patch and the
package directory for `go:embed`. File and patch contents are snapshots.
The directory remains live. When passing the tree to `host.CompileAST`,
configure `host.Options.Patches` with the same patches used by
`cfg.GoSources`. Reuse that host to load the resulting bytecode.

External imports use the configured importer and export data.
The frontend does not resolve replacements or download dependencies.

Use one package serially. `AST` returns its cached mutable tree.
`ToSource` omits the generated header that `Config.Generate` adds.
`MainPkg` and `ForEachFile` expose the generated package and its files.
`Config.ClassInfo` reports the project and the file's role using the
parser's rules. An unknown extension returns a nil project without an error.

A class field with `//go:embed` must have one typed name, no initializer
and an `embed` import in the class file. The class initializer assigns the
value from a generated package variable. This includes normal Go slice
sharing for `[]byte`. Use `CompileFS` or supply `Options.Assets`.

A successful custom import is cached within one compilation. When the
importer and all fallbacks fail, the diagnostic includes the host error. Use
`WithPatch(base, target, patch)` for an existing package. It overlays
exported symbols on a separate scope. The defining package owns each
symbol, so the execution bindings must use the same paths. A new package
can be supplied directly via `Packages`.

For class formats supplied at runtime, set `Config.LookupClass` to a function
that returns a `*modfile.Project` and a boolean for each extension. It takes
precedence over `GoxMod` and the archived `gox.mod`. The host must handle
both project and work extensions. Project lookups are cached only within
one read or compilation, so independent builds can reuse an extension with
different imports and auto-lambdas.

When the native launcher requires methods supplied by wrappers,
`ixgo2gen host` configures `WithClassHooks` automatically. A handwritten
host can use `cfg.WithClassHooks(path, "Plan", projectMethods, workMethods)`
after checking that its wrappers implement both launcher interfaces.
Only the parameters of `XGot_Plan_Main` omit those methods during script
type checking. Ordinary calls keep the full interface requirements.
See the [job queue](../examples/classhost/) for a complete host.

Before using the AST directly, call `cfg, err := host.FrontendConfig()` to
merge explicit declarations with unqualified host functions and detect conflicts. Source functions
provide their own signatures. Imported packages have independent scopes.
Compiling or rendering a script never invokes its host functions.

## Generate Go bindings

[ixgo2gen](../cmd/ixgo2gen/) generates `ixgo2.Bindings` for Go and XGo hosts. From a host
module with a `gox.mod`, discover the declared classes and package functions,
review the proposed permissions and generate the adapters.

```sh
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen init -o bindings.json
# Keep only the names scripts may access.
go run github.com/joeykchen/ixgo2/cmd/ixgo2gen api -gox gox.mod -require bindings.json
```

To discover ordinary Go functions, pass their package paths to `init -o bindings.json`
and omit `-gox` when binding. Use `-pkg` to change the default host
package from `main`. Discovery and generation both default to `js/wasm`.

Keep `api.zip` and `bindings_gen.go` with the host. Supply any required
class launcher and object handles in the host's bindings. The
[Ledger example](../examples/autobind/) does this for an existing Go object.
Use [`init -o bindings.json -objects`](../cmd/ixgo2gen/README.md#bind-existing-host-objects)
to discover methods on host-owned types. The [objects example](../examples/objects/)
uses a generated script type with a host resolver. Add `-check` to the
generation command to detect stale outputs without writing them.
For an alternative using in-memory declarations, see
[Workflow](../examples/workflow/).

```go
h := xgo.Host{Frontend: xgofront.Config{API: api}, Bindings: Bindings()}
p, err := h.CompileFS(scripts)
```

Run `-require` again after a manifest, API or constant change. Script edits
only require another call to `Compile` or `CompileFS`.

## Type information

The default environment includes the Go `fmt` signatures used by XGo builtins.
Provide any additional imports or optional XGo runtime packages through
`Config.API` or a `types.Importer`. Set `Package: "main"` to require a program.

### Generating a type archive without adapters

`testdata/workflow/gox.mod` declares a project file and a work class. The
project initializes a total, the work class calls a helper in a third file,
and the Go framework emits 42. The compiler has no knowledge of those file
extensions or host methods.

```go
cfg := xgofront.Config{API: apiZip}
src, err := cfg.Generate(map[string][]byte{
    "main.flow":  projectSource,
    "Double.job": jobSource,
    "helper.xgo": helperSource,
})
```

The zip holds an optional `gox.mod` and one indexed `<import path>.ixapi`
entry per granted package. The generator and frontend use the same
`golang.org/x/tools/go/gcexportdata` format. Type references to dependencies
do not grant direct imports. Only use trusted archives.
From the repository root run

```sh
go run ./cmd/ixgo2gen api -dir ./xgofront \
  -gox testdata/workflow/gox.mod -o pipeline.zip ./testdata/pipeline
```

The utility runs `go list` with CGO disabled. Use both `-goos` and
`-goarch` to override the default `js/wasm` target. Explicitly list each package
that scripts should be able to import. Archives contain type metadata only.
The runtime must supply implementations for callable host APIs.

A host holding complete `go/types` packages can instead pass

```go
cfg := xgofront.Config{
    GoxMod:   declarations,
    Importer: xgofront.Packages{pkg.Path(): pkg},
}
```

Explicit `GoxMod` overrides the declaration in the archive. For each import,
the custom importer is tried first, then the archive, then the default
environment. The caller owns the lifetime and concurrency of injected types.

## Repeated compilation

Use `Host.CompileSnapshot` to compile and match later edits against the exact
entry files that were parsed. A caller working directly with the frontend can
enable `Config.TrackSources` and save `Source.Matches`. This predicate survives
the cache callback. Rebuild after a dependency or configuration change.

Keep one `xgofront.ExportCache` per worker. Call `cache.WithAST(cfg, files, use)`
with a `func(*xgofront.Source) error` that finishes compiling the fresh tree
inside the callback. The cache reuses the archive index, its parsed `gox.mod`
and decoded packages. XGo initializes overloads in those packages, so the
cache serializes access through the end of the callback. Do not retain
imported packages, change them or reenter the cache from the callback.

`Host.Compile` serializes class discovery and source hooks on the same cache.
The Go compiler runs outside the cache lock, including when checking
source packages against extension declarations. Compiler option hooks
such as `CheckSource` may run concurrently or compile another script on a
clone that shares this cache. Class and source hooks must not reenter it.

Use `host.Clone()` before handing an existing host to an extension that
edits bindings, sources, the archive or compiler options in place. Clones
of a class host share its type cache. The host delegates copying to
`Bindings.Clone`, `xgofront.Config.Clone` and `compiler.Options.Clone`.
This isolates the nested file maps and initialization dependencies as well
as build tags. Callbacks, file systems and type identities remain shared.

Use `host.With(xgo.WithExtensions(file, specs...))` for generated
[host extensions](../cmd/ixgo2gen/README.md#extend-an-existing-xgo-host).
It pairs public Go signatures in `cfg.Declarations` with VM bindings and
implicit imports. Use `host.RegisterExtensions(specs...)` for explicit
imports only. Both check the entire batch before committing any changes.
Reserve `host.AddPackage` for intentional overrides.

Manual frontends can pass one or more `modfile.Import` values to
`cfg.AddClassImports(file, imports...)`. The batch resolves the project once
and keeps the original configuration intact on error.

A declaration is a single Go file without imports. The
cache reuses its types across edits and drops them when the host changes
or removes that declaration. Declarations never become VM implementations.
Source directories, module files and a successful custom import take
precedence over declarations, which take precedence over the archive.

For pure Go dependencies, the cache retains private syntax only for files
used in the last successful build. Every edit reselects directory files and
compares filenames and contents for each package and patch. Type checking
uses fresh source package identities, including for transitive imports.
The entry, mixed Go/XGo packages and `CompileFS` module builds keep their
own syntax. The backend always compiles the current source.

Changing the archive contents or resolved target replaces the graph. A
syntax error before the first import keeps it. Failed lowering after an
import or an error from the callback discards it. Each build uses fresh
source loaders, class overrides and builtin scopes. Builtins using predeclared
types, containers and callbacks can share the archive. Custom importers and
signatures carrying external named types bypass it.

## Tests

```sh
go generate ./xgofront
go test ./xgofront/... ./cmd/ixgo2gen
GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./xgofront
```

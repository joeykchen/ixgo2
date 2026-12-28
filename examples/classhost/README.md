# Native job queue

Run these commands from the repository root.

```sh
go run ./examples/classhost
go test ./examples/classhost
```

The program prints `[11 12 11]`. Each task starts at 10 and increments
its counter in `Main`. The original runs once. Its clone inherits 11 and
advances to 12. A fresh queue member starts at 10 and advances to 11.
The test repeats the sequence with fresh instances of both the compiled
program and a reloaded bytecode image. The generated runtime checks
the image against its publication manifest before instantiation.

## Adapting another framework

1. Define the native types and launcher in an ordinary Go package.
   [jobs](jobs/jobs.go) stores results, calls the project entry, then
   starts the original tasks in declaration order. It has no VM imports.
2. Describe the project and work file extensions in [gox.mod](gox.mod).
   The project base is `Plan`, the work base is `TaskBase`, and the
   launcher's variadic parameter names the public work interface `Task`.
3. Select the hooks the framework uses in [main.go](main.go). This host
   uses `-classhooks=Job:name,clone,groups`. Only the application imports
   the generated packages. The host owns the timing of `Main`, cloning
   and group updates. The `-runtime` flag separates the player bindings
   from the compiler, so a bytecode player can import just the runtime.
4. After changing the Go API, class declarations or selected hooks,
   regenerate and check the files inside the host module. This keeps
   the Go toolchain and `golang.org/x/tools` versions used to write the
   type archive in sync with the compiler that reads it.

```sh
go generate ./examples/classhost
IXGO2GEN_CHECK=1 go generate ./examples/classhost
```

Script edits only require recompiling the script files. For optional
methods shared with ordinary Go projects, see the
[class hook options](../../cmd/ixgo2gen/README.md#projects-with-work-classes).

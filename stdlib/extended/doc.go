// Package extended provides additional opt-in ixgo2 standard library
// bindings. Import this package only in a host that needs the extra native
// dependencies. Its HTTP and template grants exclude network and file I/O.
package extended

//go:generate go run ../../cmd/ixgo2gen api -require bindings.json -o bindings_gen.go

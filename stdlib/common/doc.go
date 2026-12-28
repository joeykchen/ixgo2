// Package common supplies opt-in Go standard library bindings to ixgo2.
// The manifest lists the exposed symbols. Regenerate after changing a
// grant or a script declaration. The interpreter does not import this package.
package common

//go:generate go run ../../cmd/ixgo2gen api -require bindings.json -o bindings_gen.go

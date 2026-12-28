// Package xgolib supplies the optional native functions used by XGo hosts.
// ixgo2gen host -xgolib also includes their types in the host's API archive.
package xgolib

//go:generate go run ../../cmd/ixgo2gen api -require bindings.json -o bindings_gen.go

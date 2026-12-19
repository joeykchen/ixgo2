// Package abi supplies a portable subset of the ixgo/x/abi script API.
// Type identity is local to each instance. No host runtime memory is exposed.
package abi

import (
	_ "embed"

	x "github.com/joeykchen/ixgo2/runtime"
)

//go:embed internal/abi.go
var source string

// Bindings returns the script source for compilation and bytecode loading.
func Bindings() x.Bindings {
	return x.Bindings{"github.com/goplus/ixgo/x/abi": x.SourcePackage{"abi.go": source}}
}

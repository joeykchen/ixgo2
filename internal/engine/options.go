package engine

import (
	"errors"
	"reflect"
)

var ErrMemoDisabled = errors.New("ixgo2: memoization unavailable in ixgo2_nomemo build")

// LoadOptions configures the host side of a bytecode link. The zero value
// uses the supplied bindings and leaves scoped exits disabled.
type LoadOptions struct {
	// ExecutionTracker observes new instances in this process.
	ExecutionTracker *ExecutionTracker
	// ScopedExits authorizes optimizations against the current bindings.
	ScopedExits []ScopedExit
	// ScalarType and StructType resolve named Go types used by the image.
	// These resolvers must match the package path, name and underlying kind.
	ScalarType, StructType func(path, name string, underlying reflect.Type) reflect.Type

	// Reusing compile options must still disable rules for patched packages.
	patches map[string]SourcePackage
}

func WithPatches(opt LoadOptions, patches map[string]SourcePackage) LoadOptions {
	opt.patches = patches
	return opt
}

type SourcePackage map[string]string

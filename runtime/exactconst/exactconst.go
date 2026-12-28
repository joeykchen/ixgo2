// Package exactconst enables loading constant declarations exposed by
// ExposeMethods in an ixgo2_noreflect player. The compiler, ixgo2run and
// generated hosts include it automatically when needed.
package exactconst

import "github.com/joeykchen/ixgo2/internal/engine"

func init() { engine.EnableExactConstants() }

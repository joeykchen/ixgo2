// Package scriptreflect links the script reflect queries into a bytecode
// player built with ixgo2_noreflect. It does not enable reflection-based
// host calls or native method discovery. The compiler, ixgo2run and
// generated hosts include it automatically when needed.
package scriptreflect

import "github.com/joeykchen/ixgo2/internal/engine"

func init() { engine.EnableScriptReflection() }

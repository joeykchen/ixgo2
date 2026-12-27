package dynamic

import "github.com/joeykchen/ixgo2/internal/bytecode"

// These aliases keep the source-facing xgo API while allowing the immutable
// metadata to travel through the compiler and image layers without importing
// xgo from the runtime.
type ClassPlan = bytecode.ClassPlan
type Class = bytecode.Class
type ClassField = bytecode.ClassField
type ClassGroup = bytecode.ClassGroup

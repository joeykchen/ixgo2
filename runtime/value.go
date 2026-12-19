package runtime

import "github.com/joeykchen/ixgo2/internal/engine"

// Chan shares a native channel with the script. Like a bidirectional
// script channel it can also be passed to send-only and receive-only parameters.
func Chan[C chan int | chan float64 | chan bool | chan string | chan any](ch C) Value {
	return engine.Chan[C](ch)
}

// Any constructs an empty interface argument, preserving typed nils.
func Any(x any) Value { return engine.Any(x) }

// Error constructs an error interface argument.
func Error(x error) Value { return engine.Error(x) }

// Scalar is a built-in Go value that can be shared with a script by address.
type Scalar = engine.Scalar

// Pointer passes a native scalar by address. The script may retain the
// address after the call returns. Serialize access with the instance.
func Pointer[T Scalar](x *T) Value { return engine.Pointer[T](x) }

// AnyPointer shares an *any with a script under the same rules as Pointer.
func AnyPointer(x *any) Value { return engine.AnyPointer(x) }

// Value is a typed argument or result. Slices share storage with the caller.
type Value = engine.Value

func Int(x int) Value          { return engine.Int(x) }
func Float32(x float32) Value  { return engine.Float32(x) }
func Float(x float64) Value    { return engine.Float(x) }
func Bool(x bool) Value        { return engine.Bool(x) }
func String(x string) Value    { return engine.String(x) }
func Ints(x []int) Value       { return engine.Ints(x) }
func Floats(x []float64) Value { return engine.Floats(x) }
func Int8(x int8) Value        { return engine.Int8(x) }
func Int16(x int16) Value      { return engine.Int16(x) }
func Int64(x int64) Value      { return engine.Int64(x) }
func Uint(x uint) Value        { return engine.Uint(x) }
func Uint16(x uint16) Value    { return engine.Uint16(x) }
func Uint32(x uint32) Value    { return engine.Uint32(x) }
func Uint64(x uint64) Value    { return engine.Uint64(x) }
func Uintptr(x uintptr) Value  { return engine.Uintptr(x) }
func Byte(x byte) Value        { return engine.Byte(x) }
func Rune(x rune) Value        { return engine.Rune(x) }
func Bytes(x []byte) Value     { return engine.Bytes(x) }
func Runes(x []rune) Value     { return engine.Runes(x) }
func Anys(x []any) Value       { return engine.Anys(x) }
func Bools(x []bool) Value     { return engine.Bools(x) }
func Strings(x []string) Value { return engine.Strings(x) }

// EmptyStructs wraps a []struct{} header without allocating per-element storage.
func EmptyStructs(x []struct{}) Value { return engine.EmptyStructs(x) }
func Complex64(z complex64) Value     { return engine.Complex64(z) }
func Complex128(z complex128) Value   { return engine.Complex128(z) }

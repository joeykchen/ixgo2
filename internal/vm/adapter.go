package vm

type Adapter func(r []Value, d, x, y uint16)

// MethodAdapter reads an attached receiver directly. The optional scalar
// argument and result stay in the caller's register window.
type MethodAdapter func(r []Value, dst uint16, receiver *Value, arg uint16)

type NativeCall struct {
	X, Y         uint16
	CheckResults bool // the instance must finish transferring interface results
	Invoke       Adapter
	Method       MethodAdapter
	Scalar       WordCall
}

// SliceArg accepts zero slots for nil slices and preserves non-nil empty slices.
func SliceArg[T any](v *Value) []T {
	xs, _ := v.X.([]T)
	return xs
}

func bytePair[T bool | int](f func([]byte, []byte) T, put func(T) Value) Adapter {
	return func(r []Value, d, x, y uint16) {
		r[d] = put(f(SliceArg[byte](&r[x]), SliceArg[byte](&r[y])))
	}
}

// Script calls and direct adapters share one typed variadic slice. Passing
// the slice through preserves nil and aliases on spread calls.
func variadicAdapter[T any](fn func(...T) T, put func(T) Value) Adapter {
	return func(r []Value, d, x, _ uint16) {
		r[d] = put(fn(SliceArg[T](&r[x])...))
	}
}

// IntResult replaces both registers even if the count is zero or the
// previous call left an error in the result window.
func IntResult(n int, err error) (Value, Value) { return Integer(n), Value{X: err} }

// Adapt binds primitive signatures to the register layouts they support.
// Other functions require the engine's host binding or reflection support.
func Adapt(value any) (invoke Adapter, scalar WordCall) {
	switch f := value.(type) {
	case func(...int) int:
		invoke = variadicAdapter(f, Integer)
	case func(...float64) float64:
		invoke = variadicAdapter(f, Number)
	case func(...bool) bool:
		invoke = variadicAdapter(f, Boolean)
	case func(...string) string:
		invoke = variadicAdapter(f, Str)
	case func() float64:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutFloat(f()) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = FloatWord(f()) })
	case func() int:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutInt(f()) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = IntWord(f()) })
	case func() bool:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutBool(f()) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = BoolWord(f()) })
	case func() string:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutText(f()) }
	case func(int):
		invoke = func(r []Value, d, x, y uint16) { f(r[x].I) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { f(r[x].Int()) })
	case func(int) bool:
		invoke = func(r []Value, d, x, _ uint16) { r[d].PutBool(f(r[x].I)) }
		scalar = BindWord(func(r []Word, d, x, _ uint16) { r[d] = BoolWord(f(r[x].Int())) })
	case func(int) float64:
		invoke = func(r []Value, d, x, _ uint16) { r[d].PutFloat(f(r[x].I)) }
		scalar = BindWord(func(r []Word, d, x, _ uint16) { r[d] = FloatWord(f(r[x].Int())) })
	case func(int) int:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutInt(f(r[x].I)) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = IntWord(f(r[x].Int())) })
	case func(int, int) int:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutInt(f(r[x].I, r[y].I)) }
		scalar = BindWord(f)
	case func(int, int, int) int:
		invoke = func(r []Value, d, x, _ uint16) { r[d].PutInt(f(r[x].I, r[x+1].I, r[x+2].I)) }
		scalar = BindWord(func(r []Word, d, x, _ uint16) { r[d] = IntWord(f(r[x].Int(), r[x+1].Int(), r[x+2].Int())) })
	case func(string) (int, error):
		invoke = func(r []Value, d, x, _ uint16) { r[d], r[d+1] = IntResult(f(r[x].Text())) }
	case func(string) error:
		invoke = func(r []Value, d, x, _ uint16) { r[d] = Value{X: f(r[x].Text())} }
	case func(int) (int, error):
		invoke = func(r []Value, d, x, _ uint16) { r[d], r[d+1] = IntResult(f(r[x].I)) }
	case func(int) (int, int):
		invoke = func(r []Value, d, x, _ uint16) { a, b := f(r[x].I); r[d], r[d+1] = Integer(a), Integer(b) }
		scalar = BindWord(func(r []Word, d, x, _ uint16) {
			a, b := f(r[x].Int())
			r[d], r[d+1] = IntWord(a), IntWord(b)
		})
	case func(int, int) float64:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutFloat(f(r[x].I, r[y].I)) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = FloatWord(f(r[x].Int(), r[y].Int())) })
	case func(float64):
		invoke = func(r []Value, d, x, y uint16) { f(r[x].Float()) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { f(r[x].Float()) })
	case func(float64) float64:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutFloat(f(r[x].Float())) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = FloatWord(f(r[x].Float())) })
	case func(float64) bool:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutBool(f(r[x].Float())) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = BoolWord(f(r[x].Float())) })
	case func(float64, int) bool:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutBool(f(r[x].Float(), r[y].I)) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = BoolWord(f(r[x].Float(), r[y].Int())) })
	case func(float64, float64):
		invoke = func(r []Value, d, x, y uint16) { f(r[x].Float(), r[y].Float()) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { f(r[x].Float(), r[y].Float()) })
	case func(float64, float64, float64) float64:
		invoke = func(r []Value, d, x, _ uint16) { r[d].PutFloat(f(r[x].Float(), r[x+1].Float(), r[x+2].Float())) }
		scalar = BindWord(func(r []Word, d, x, _ uint16) {
			r[d] = FloatWord(f(r[x].Float(), r[x+1].Float(), r[x+2].Float()))
		})
	case func(float64, float64) float64:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutFloat(f(r[x].Float(), r[y].Float())) }
		scalar = BindWord(f)
	case func(float64, float64) bool:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutBool(f(r[x].Float(), r[y].Float())) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = BoolWord(f(r[x].Float(), r[y].Float())) })
	case func(float64, float64) int:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutInt(f(r[x].Float(), r[y].Float())) }
		scalar = BindWord(func(r []Word, d, x, y uint16) { r[d] = IntWord(f(r[x].Float(), r[y].Float())) })
	case func([]byte, []byte) bool:
		invoke = bytePair(f, Boolean)
	case func([]byte, []byte) int:
		invoke = bytePair(f, Integer)
	case func([]byte, byte) int:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutInt(f(SliceArg[byte](&r[x]), byte(r[y].I))) }
	case func(string, byte) int:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutInt(f(r[x].Text(), byte(r[y].I))) }
	case func(string):
		invoke = func(r []Value, d, x, y uint16) { f(r[x].Text()) }
	case func(string) string:
		invoke = func(r []Value, d, x, _ uint16) { r[d].PutText(f(r[x].Text())) }
	case func(string) (string, string):
		invoke = func(r []Value, d, x, _ uint16) { a, b := f(r[x].Text()); r[d], r[d+1] = Str(a), Str(b) }
	case func(string, string) bool:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutBool(f(r[x].Text(), r[y].Text())) }
	case func(string, string) string:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutText(f(r[x].Text(), r[y].Text())) }
	case func(string, int) string:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutText(f(r[x].Text(), r[y].I)) }
	case func(string, string) (string, string, bool):
		invoke = func(r []Value, d, x, y uint16) {
			a, b, ok := f(r[x].Text(), r[y].Text())
			r[d], r[d+1], r[d+2] = Str(a), Str(b), Boolean(ok)
		}
	case func([]string, string) string:
		invoke = func(r []Value, d, x, y uint16) {
			r[d] = Str(f(SliceArg[string](&r[x]), r[y].Text()))
		}
	case func(string, string) []string:
		invoke = func(r []Value, d, x, y uint16) { r[d] = Value{X: f(r[x].Text(), r[y].Text())} }
	case func(string) bool:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutBool(f(r[x].Text())) }
	case func(string) float64:
		invoke = func(r []Value, d, x, y uint16) { r[d].PutFloat(f(r[x].Text())) }
	case func(string, float64):
		invoke = func(r []Value, d, x, y uint16) { f(r[x].Text(), r[y].Float()) }
	}
	return invoke, scalar
}

package host

import (
	"reflect"
	"strconv"
	"strings"
)

// RegisterSignature turns the generator's canonical slot names into an
// exact Go function type. Unknown slots need explicit conversion. The
// runtime decides whether a concrete adapter exists for this signature.
func RegisterSignature(in, out []string) reflect.Type {
	// The current operators take up to three operands and produce up to two results.
	var slots [5]reflect.Type
	if len(in) > 3 || len(out) > 2 {
		return nil
	}
	n := 0
	for _, names := range [][]string{in, out} {
		for _, name := range names {
			switch name {
			case "any":
				slots[n] = reflect.TypeFor[any]()
			case "int":
				slots[n] = reflect.TypeFor[int]()
			case "float64":
				slots[n] = reflect.TypeFor[float64]()
			case "bool":
				slots[n] = reflect.TypeFor[bool]()
			case "string":
				slots[n] = reflect.TypeFor[string]()
			default:
				return nil
			}
			n++
		}
	}
	return reflect.FuncOf(slots[:len(in)], slots[len(in):n], false)
}

// NativeSignature reproduces the two spellings stored in bytecode.
// Host calls use a Go declaration. Callback keys encode variadic status
// and channel direction separately. The script type stands for reflect.Type.
func NativeSignature(fn, scriptType reflect.Type, key bool) string {
	w := nativeWriter{scriptType: scriptType}
	w.declaration = !key
	w.signature(fn)
	return w.String()
}

// SignatureWriter encodes the v2 callback key by default. The type checker
// and reflection supply their own traversals, including package identity.
type SignatureWriter struct {
	strings.Builder
	declaration bool
}

func (w *SignatureWriter) Function(variadic bool, inputs, results int, in, out func(int)) {
	w.WriteString("func")
	if variadic && !w.declaration {
		w.WriteString("...")
	}
	w.tuple(inputs, in)
	if w.declaration {
		if results == 0 {
			return
		}
		w.WriteByte(' ')
		if results == 1 {
			out(0)
			return
		}
	}
	w.tuple(results, out)
}

func (w *SignatureWriter) tuple(n int, write func(int)) {
	w.WriteByte('(')
	for i := range n {
		if w.declaration && i != 0 {
			w.WriteString(", ")
		}
		write(i)
		if !w.declaration {
			w.WriteByte(',')
		}
	}
	w.WriteByte(')')
}

func (w *SignatureWriter) Channel(direction int) {
	w.WriteString("chan")
	w.WriteString(strconv.Itoa(direction))
	w.WriteByte(' ')
}

func (w *SignatureWriter) Array(length int64) {
	w.WriteByte('[')
	w.WriteString(strconv.FormatInt(length, 10))
	w.WriteByte(']')
}

type nativeWriter struct {
	SignatureWriter
	scriptType reflect.Type
}

func (w *nativeWriter) signature(t reflect.Type) {
	w.Function(t.IsVariadic(), t.NumIn(), t.NumOut(), func(i int) {
		arg := t.In(i)
		if w.declaration && t.IsVariadic() && i == t.NumIn()-1 {
			w.WriteString("...")
			arg = arg.Elem()
		}
		w.writeType(arg)
	}, func(i int) { w.writeType(t.Out(i)) })
}

func (w *nativeWriter) writeType(t reflect.Type) {
	switch {
	case t == reflect.TypeFor[any]():
		if !w.declaration {
			w.WriteString("interface{}")
		} else {
			w.WriteString("any")
		}
	case t == w.scriptType:
		w.WriteString("reflect.Type")
	case t.PkgPath() != "":
		w.WriteString(t.PkgPath())
		w.WriteByte('.')
		w.WriteString(t.Name())
	case t.Kind() == reflect.Func:
		w.signature(t)
	case t.Kind() == reflect.Map:
		w.WriteString("map[")
		w.writeType(t.Key())
		w.WriteByte(']')
		w.writeType(t.Elem())
	case t.Kind() == reflect.Slice:
		w.WriteString("[]")
		w.writeType(t.Elem())
	case t.Kind() == reflect.Pointer:
		w.WriteByte('*')
		w.writeType(t.Elem())
	case t.Kind() == reflect.Array && !w.declaration:
		w.Array(int64(t.Len()))
		w.writeType(t.Elem())
	case t.Kind() == reflect.Chan && !w.declaration:
		w.Channel(int(reflect.BothDir - t.ChanDir()))
		w.writeType(t.Elem())
	default:
		w.WriteString(t.String())
	}
}

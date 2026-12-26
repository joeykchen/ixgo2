package host

import (
	"reflect"
	"strconv"
	"strings"
)

// SignatureFormat selects the identity needed at a host boundary.
type SignatureFormat uint8

const (
	CallbackKey   SignatureFormat = iota // matches the compiler's parameter index
	Declaration                          // Go type-checker spelling
	ImageCall                            // declaration with named value layouts
	ImageCallback                        // same layout, reflect's v6 spelling of any
)

// NativeSignature encodes nested types with their full package paths.
// The script type stands for reflect.Type.
func NativeSignature(fn, scriptType reflect.Type, format SignatureFormat) string {
	w := nativeWriter{scriptType: scriptType}
	w.format = format
	w.signature(fn)
	return w.String()
}

// HasCallbackInput reports whether a registered Go function can itself
// take a callback. CallbackKey writes input and result tuples consecutively.
// Only a nested function opens another tuple before the first one closes.
func HasCallbackInput(ids map[string]int) bool {
	for key := range ids {
		in, _, _ := strings.Cut(key, ")")
		if strings.Count(in, "(") > 1 {
			return true
		}
	}
	return false
}

// SignatureWriter encodes the callback key by default. The type checker
// and reflection supply their own traversals, including package identity.
type SignatureWriter struct {
	strings.Builder
	format SignatureFormat
}

func (w *SignatureWriter) Function(variadic bool, inputs, results int, in, out func(int)) {
	w.WriteString("func")
	if variadic && w.format == CallbackKey {
		w.WriteString("...")
	}
	w.tuple(inputs, in)
	if w.format != CallbackKey {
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
		if w.format != CallbackKey && i != 0 {
			w.WriteString(", ")
		}
		write(i)
		if w.format == CallbackKey {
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
		if w.format != CallbackKey && t.IsVariadic() && i == t.NumIn()-1 {
			w.WriteString("...")
			arg = arg.Elem()
		}
		w.writeType(arg)
	}, func(i int) { w.writeType(t.Out(i)) })
}

func (w *nativeWriter) writeType(t reflect.Type) {
	if t == reflect.TypeFor[any]() {
		switch w.format {
		case CallbackKey:
			w.WriteString("interface{}")
		case ImageCallback:
			w.WriteString(t.String())
		default:
			w.WriteString("any")
		}
		return
	}
	if t == w.scriptType {
		w.WriteString("reflect.Type")
		return
	}
	if t.PkgPath() != "" {
		w.writeNamed(t)
		return
	}
	if w.writeCompound(t) {
		return
	}
	w.WriteString(t.String())
}

func (w *nativeWriter) writeNamed(t reflect.Type) {
	w.WriteString(t.PkgPath())
	w.WriteByte('.')
	w.WriteString(t.Name())
	if w.hasLayouts() && t.Kind() != reflect.Interface {
		w.layout(t)
	}
}

func (w *nativeWriter) hasLayouts() bool {
	return w.format == ImageCall || w.format == ImageCallback
}

func (w *nativeWriter) writeCompound(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Func:
		w.signature(t)
	case reflect.Map:
		w.WriteString("map[")
		w.writeType(t.Key())
		w.WriteByte(']')
		w.writeType(t.Elem())
	case reflect.Slice:
		w.WriteString("[]")
		w.writeType(t.Elem())
	case reflect.Pointer:
		w.WriteByte('*')
		w.writeType(t.Elem())
	case reflect.Array:
		if w.format != CallbackKey {
			return false
		}
		w.Array(int64(t.Len()))
		w.writeType(t.Elem())
	case reflect.Chan:
		if w.format != CallbackKey {
			return false
		}
		w.Channel(int(reflect.BothDir - t.ChanDir()))
		w.writeType(t.Elem())
	default:
		return false
	}
	return true
}

// LayoutFor admits only named scalars and flat records as concrete
// value types. Field order and tags are part of the binding contract.
func (w *nativeWriter) layout(t reflect.Type) {
	w.WriteByte('<')
	w.WriteString(t.Kind().String())
	if t.Kind() == reflect.Struct {
		for field := range t.Fields() {
			w.WriteByte(' ')
			w.WriteString(field.Name)
			w.WriteByte(' ')
			w.WriteString(field.Type.String())
			if field.Tag != "" {
				w.WriteString(strconv.Quote(string(field.Tag)))
			}
		}
	}
	w.WriteByte('>')
}

package host

import (
	"reflect"
	"strconv"
	"strings"
)

// NativeSignature reproduces the two spellings used by the type checker.
// Host calls use a Go declaration. Callback keys encode variadic status
// and channel direction separately. The script type stands for reflect.Type.
func NativeSignature(fn, scriptType reflect.Type, key bool) string {
	w := nativeWriter{scriptType: scriptType}
	w.declaration = !key
	w.signature(fn)
	return w.String()
}

// ImageSignature embeds the layout of named values in a host declaration.
// Callback origins retain reflect's v6 spelling of any.
func ImageSignature(fn, scriptType reflect.Type, callback bool) string {
	w := nativeWriter{scriptType: scriptType, image: true, callback: callback}
	w.declaration = true
	w.signature(fn)
	return w.String()
}

// SignatureWriter encodes the callback key by default. The type checker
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
	scriptType      reflect.Type
	image, callback bool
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
		} else if w.callback {
			w.WriteString(t.String())
		} else {
			w.WriteString("any")
		}
	case t == w.scriptType:
		w.WriteString("reflect.Type")
	case t.PkgPath() != "":
		w.WriteString(t.PkgPath())
		w.WriteByte('.')
		w.WriteString(t.Name())
		if w.image && t.Kind() != reflect.Interface {
			w.layout(t)
		}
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
			w.WriteString(strconv.Quote(string(field.Tag)))
		}
	}
	w.WriteByte('>')
}

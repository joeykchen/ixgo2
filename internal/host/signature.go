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
	w := signatureWriter{scriptType: scriptType, key: key}
	w.signature(fn)
	return w.String()
}

type signatureWriter struct {
	strings.Builder
	scriptType reflect.Type
	key        bool
}

func (w *signatureWriter) signature(t reflect.Type) {
	w.WriteString("func")
	if w.key && t.IsVariadic() {
		w.WriteString("...")
	}
	w.tuple(t.NumIn(), t.In, t.IsVariadic())
	if !w.key {
		if t.NumOut() == 0 {
			return
		}
		w.WriteByte(' ')
		if t.NumOut() == 1 {
			w.writeType(t.Out(0))
			return
		}
	}
	w.tuple(t.NumOut(), t.Out, false)
}

func (w *signatureWriter) tuple(n int, at func(int) reflect.Type, variadic bool) {
	w.WriteByte('(')
	for i := range n {
		if i > 0 && !w.key {
			w.WriteString(", ")
		}
		t := at(i)
		if !w.key && variadic && i == n-1 {
			w.WriteString("...")
			t = t.Elem()
		}
		w.writeType(t)
		if w.key {
			w.WriteByte(',')
		}
	}
	w.WriteByte(')')
}

func (w *signatureWriter) writeType(t reflect.Type) {
	switch {
	case t == reflect.TypeFor[any]():
		if w.key {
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
	case t.Kind() == reflect.Chan && w.key:
		w.WriteString("chan")
		w.WriteString(strconv.Itoa(int(reflect.BothDir - t.ChanDir())))
		w.WriteByte(' ')
		w.writeType(t.Elem())
	default:
		w.WriteString(t.String())
	}
}

package host

import (
	"iter"
	"reflect"
	"strconv"
	"strings"
)

// SignatureFormat selects the identity needed at a host boundary.
type SignatureFormat uint8

const (
	CallbackKey SignatureFormat = iota // matches the compiler's parameter index
	Declaration                        // Go type-checker spelling
	ImageCall                          // declaration with named value layouts
)

// NativeSignature encodes nested types with their full package paths.
// The script type stands for reflect.Type.
func NativeSignature(fn, scriptType reflect.Type, format SignatureFormat) string {
	w := nativeWriter{scriptType: scriptType}
	w.format = format
	w.signature(fn)
	return w.String()
}

// callbackTokens visits function starts and tuple ends in a CallbackKey.
// Quoted field names and tags are data, even if they contain a signature
// or unbalanced parentheses.
func callbackTokens(key string) iter.Seq2[int, byte] {
	return func(yield func(int, byte) bool) {
		for i := 0; i < len(key); i++ {
			switch key[i] {
			case '"':
				quoted, err := strconv.QuotedPrefix(key[i:])
				if err != nil {
					return
				}
				i += len(quoted) - 1
			case 'f':
				if (strings.HasPrefix(key[i:], "func(") || strings.HasPrefix(key[i:], "func...(")) && !yield(i, 'f') {
					return
				}
			case ')':
				if !yield(i, ')') {
					return
				}
			}
		}
	}
}

// HasCallbackInput reports whether a registered Go function can itself
// take a callback. A second function before the first tuple ends is an input.
func HasCallbackInput(ids map[string]int) bool {
	for key := range ids {
		for i, token := range callbackTokens(key) {
			if token == ')' {
				break
			}
			if i != 0 {
				return true
			}
		}
	}
	return false
}

// NestedCallbacks visits complete nested signature keys, including results.
// Each function has adjacent input and result tuples.
func NestedCallbacks(key string) iter.Seq[string] {
	return func(yield func(string) bool) {
		starts := make([]int, 0, 4)
		for i, token := range callbackTokens(key) {
			if token == 'f' {
				starts = append(starts, i)
				continue
			}
			if i+1 < len(key) && key[i+1] == '(' {
				continue // Input tuple.
			}
			n := len(starts) - 1
			if n <= 0 || !yield(key[starts[n]:i+1]) {
				return
			}
			starts = starts[:n]
		}
	}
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
	w.results(results, out)
}

func (w *SignatureWriter) results(n int, write func(int)) {
	if w.format == CallbackKey {
		w.tuple(n, write)
		return
	}
	if n == 0 {
		return
	}
	w.WriteByte(' ')
	if n == 1 {
		write(0)
		return
	}
	w.tuple(n, write)
}

func (w *SignatureWriter) tuple(n int, write func(int)) {
	w.WriteByte('(')
	w.writeTupleItems(n, write)
	w.WriteByte(')')
}

func (w *SignatureWriter) writeTupleItems(n int, write func(int)) {
	separator := ", "
	trailing := false
	if w.format == CallbackKey {
		separator = ""
		trailing = true
	}
	for i := range n {
		if i != 0 {
			w.WriteString(separator)
		}
		write(i)
		if trailing {
			w.WriteByte(',')
		}
	}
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
		if w.format == CallbackKey {
			w.WriteString("interface{}")
		} else {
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
	if w.format == ImageCall && t.Kind() != reflect.Interface {
		w.layout(t)
	}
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
		w.writeUnary("[]", t.Elem())
	case reflect.Pointer:
		w.writeUnary("*", t.Elem())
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

func (w *nativeWriter) writeUnary(prefix string, elem reflect.Type) {
	w.WriteString(prefix)
	w.writeType(elem)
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

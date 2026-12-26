// Package fmt routes output through the script writer on the caller's budget.
package fmt

import (
	"fmt"
	"io"
)

func Fprint(w io.Writer, a ...any) (int, error) {
	return w.Write([]byte(fmt.Sprint(a...)))
}

func Fprintln(w io.Writer, a ...any) (int, error) {
	return w.Write([]byte(fmt.Sprintln(a...)))
}

func Fprintf(w io.Writer, format string, a ...any) (int, error) {
	return w.Write([]byte(fmt.Sprintf(format, a...)))
}

// Method calls must stay on the caller's stack, including for Fprintf's
// spread tail. The engine handles only data conversion and format indexing.
type GoStringer interface{ GoString() string }

var plan func(string, []any) (string, []any, []int, string)
var nilReceiver func(any) any
var data func(any) any
var words func(any, string) any
var syntax func(any) any
var formatCause func(error, string) error

// A pointer method can handle nil itself. Only a panic uses the fallback.
func catchNil(v, fallback any, mode byte, out *any) {
	if recover() == nil {
		return
	}
	*out = fallback
	if e, ok := v.(error); ok && mode == 'w' {
		*out = formatCause(e, "<nil>")
	}
}

func render(v any, mode byte) (result any) {
	if fallback := nilReceiver(v); fallback != nil {
		defer catchNil(v, fallback, mode, &result)
	}
	if mode == '#' {
		if g, ok := v.(GoStringer); ok {
			return g.GoString()
		}
		return syntax(v)
	}
	if e, ok := v.(error); ok {
		if mode == 'w' {
			return formatCause(e, e.Error())
		}
		return words(v, e.Error())
	}
	if s, ok := v.(fmt.Stringer); ok {
		return words(v, s.String())
	}
	return data(v)
}

func printArgs(args []any) []any {
	out := make([]any, len(args))
	for i, v := range args {
		out[i] = render(v, 'v')
	}
	return out
}

func formatArgs(format string, args []any) (string, []any) {
	f, out, order, modes := plan(format, args)
	for i, j := range order {
		out[j] = render(out[j], modes[i])
	}
	return f, out
}

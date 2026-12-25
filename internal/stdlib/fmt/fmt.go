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
var data func(any) any
var words func(any, string) any
var syntax func(any, string) any
var formatCause func(error, string) error

func render(v any, mode byte) any {
	if mode == '#' {
		if g, ok := v.(GoStringer); ok {
			return g.GoString()
		}
		return syntax(v, "")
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

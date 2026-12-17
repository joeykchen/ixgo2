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

// The VM owns script errors. Resolve Error on the active stack before lending
// fmt the message and the original value for a possible %w.
var scriptCause func(error) bool
var formatCause func(error, string) error

func cause(v any) error {
	if e, ok := v.(error); ok && scriptCause(e) {
		return formatCause(e, e.Error())
	}
	return nil
}

func errorValue(v any) any {
	if e := cause(v); e != nil {
		return e
	}
	return v
}

func errorValues(args []any) []any {
	var out []any
	for i, v := range args {
		if e := cause(v); e != nil {
			if out == nil {
				out = append([]any(nil), args...)
			}
			out[i] = e
		}
	}
	if out != nil {
		return out
	}
	return args
}

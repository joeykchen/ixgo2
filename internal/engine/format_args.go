package engine

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The native formatter owns widths, precision, padding and actual rendering.
// Track just the argument cursor so each occurrence can select its own method
// and indexed wrapping retains the original error order.
func planFormat(format string, args []any) (string, []any, []int, string) {
	if !strings.Contains(format, "%") && len(args) == 0 {
		return format, args, nil, ""
	}
	out := slices.Clone(args)
	for j, v := range out {
		out[j] = printable(v)
	}
	var order []int
	var modes []byte
	var dst strings.Builder
	indexed := strings.Contains(format, "[")
	next := 0
	for len(format) > 0 {
		at := strings.IndexByte(format, '%')
		if at < 0 {
			dst.WriteString(format)
			break
		}
		dst.WriteString(format[:at+1])
		format = format[at+1:]
		start := format
		for len(format) > 0 && strings.ContainsRune("+#- 0", rune(format[0])) {
			format = format[1:]
		}
		flags := start[:len(start)-len(format)]
		dst.WriteString(flags)
		index := func() {
			if len(format) > 0 && format[0] == '[' {
				if end := strings.IndexByte(format, ']'); end > 1 {
					if n, err := strconv.Atoi(format[1:end]); err == nil {
						next = n - 1
						format = format[end+1:]
					}
				}
			}
		}
		selectArg := func(n int) {
			if indexed {
				dst.WriteString("[" + strconv.Itoa(n+1) + "]")
			}
		}
		size := func() {
			index()
			if len(format) > 0 && format[0] == '*' {
				selectArg(next)
				next++
				dst.WriteByte('*')
				format = format[1:]
			} else {
				for len(format) > 0 && format[0] >= '0' && format[0] <= '9' {
					dst.WriteByte(format[0])
					format = format[1:]
				}
			}
		}
		size()
		if len(format) > 0 && format[0] == '.' {
			dst.WriteByte('.')
			format = format[1:]
			size()
		}
		index()
		if len(format) == 0 {
			break
		}
		verb, n := utf8.DecodeRuneInString(format)
		format = format[n:]
		if verb == '%' {
			dst.WriteByte('%')
			continue
		}
		j := next
		next++
		if j >= 0 && j < len(args) {
			v := args[j]
			box, script := v.(*scriptBox)
			if verb == 'p' || script {
				if indexed && verb != 'w' {
					j = len(out)
					out = append(out, printable(v))
				}
				mode := byte(0)
				switch {
				case verb == 'T':
					out[j], verb = box.typ.Name, 's'
				case verb == 'p':
					out[j], verb = interfaceAddress(v), 's'
				case verb == 'v' && strings.Contains(flags, "#"):
					mode, verb = '#', 's'
				case strings.ContainsRune("vsqxXw", verb):
					mode = byte(verb)
				}
				if mode != 0 {
					out[j] = v
					order = append(order, j)
					modes = append(modes, mode)
				}
			}
		}
		selectArg(j)
		dst.WriteRune(verb)
	}
	return dst.String(), out, order, string(modes)
}

func goSyntax(v any) string {
	box, ok := v.(*scriptBox)
	if !ok {
		return fmt.Sprintf("%#v", v)
	}
	t := box.typ
	if t.Kind == PointerKind && box.value.X == nil {
		return "(" + t.Name + ")(nil)"
	}
	native := printable(box)
	text := fmt.Sprintf("%#v", native)
	if t.Kind == Structure || t.Kind == PointerKind && t.hasView() && t.Elem != nil && t.Elem.Kind == Structure {
		rv := reflect.TypeOf(native)
		if rv != nil {
			prefix := t.Name
			if rv.Kind() == reflect.Pointer {
				rv = rv.Elem()
				prefix = "&" + strings.TrimPrefix(prefix, "*")
				text = strings.TrimPrefix(text, "&")
			}
			if rv.Kind() == reflect.Struct {
				text = prefix + strings.TrimPrefix(text, rv.String())
			}
		}
	}
	return text
}

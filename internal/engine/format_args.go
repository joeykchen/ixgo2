package engine

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A format can reuse an argument with several verbs. Keep the original
// indexes for %w (fmt.Errorf orders causes by argument position) and give
// each separate method invocation its own destination.
type formatCursor struct {
	strings.Builder
	rest    string
	next    int
	indexed bool
}

func (c *formatCursor) index() {
	if !strings.HasPrefix(c.rest, "[") {
		return
	}
	digits, tail, ok := strings.Cut(c.rest[1:], "]")
	if !ok {
		return
	}
	n, err := strconv.Atoi(digits)
	if err == nil {
		c.next, c.rest = n-1, tail
	}
}

func (c *formatCursor) selectArg(j int) {
	if c.indexed {
		c.WriteString("[" + strconv.Itoa(j+1) + "]")
	}
}

func (c *formatCursor) size() {
	c.index()
	if strings.HasPrefix(c.rest, "*") {
		c.selectArg(c.next)
		c.next++
		c.WriteByte('*')
		c.rest = c.rest[1:]
		return
	}
	for len(c.rest) > 0 && c.rest[0] >= '0' && c.rest[0] <= '9' {
		c.WriteByte(c.rest[0])
		c.rest = c.rest[1:]
	}
}

// Leave padding, precision, numeric conversion and diagnostics to fmt.
func (c *formatCursor) directive() (verb rune, sharp bool) {
	literal, tail, ok := strings.Cut(c.rest, "%")
	c.WriteString(literal)
	c.rest = tail
	if !ok {
		return 0, false
	}
	c.WriteByte('%')
	for len(c.rest) > 0 && strings.ContainsRune("+#- 0", rune(c.rest[0])) {
		sharp = sharp || c.rest[0] == '#'
		c.WriteByte(c.rest[0])
		c.rest = c.rest[1:]
	}
	c.size()
	if strings.HasPrefix(c.rest, ".") {
		c.WriteByte('.')
		c.rest = c.rest[1:]
		c.size()
	}
	c.index()
	if c.rest == "" {
		return 0, false
	}
	verb, n := utf8.DecodeRuneInString(c.rest)
	c.rest = c.rest[n:]
	return verb, sharp
}

func planFormat(format string, args []any) (string, []any, []int, string) {
	if len(args) == 0 {
		return format, args, nil, ""
	}
	c := formatCursor{rest: format, indexed: strings.Contains(format, "[")}
	out := slices.Clone(args)
	for i, v := range args {
		if b, ok := v.(*scriptBox); ok {
			// An explicit width or precision may refer to the same
			// operand later printed with a script method.
			out[i] = nil
			if b.typ.Kind.IsScalar() {
				out[i] = Value{b.value, b.typ.Kind}.underlyingValue()
			}
		} else {
			out[i] = printable(v)
		}
	}
	var order []int
	var modes []byte
	for c.rest != "" {
		verb, sharp := c.directive()
		if verb == 0 {
			break
		}
		if verb == '%' {
			c.WriteByte('%')
			continue
		}
		j := c.next
		c.next++
		if uint(j) < uint(len(args)) {
			v := args[j]
			box, script := v.(*scriptBox)
			if verb == 'p' || script {
				if c.indexed && verb != 'w' {
					j = len(out)
					out = append(out, v)
				}
				switch {
				case verb == 'T':
					out[j], verb = box.typ.Name, 's'
				case verb == 'p':
					addr := interfaceAddress(v)
					if sharp {
						addr = strings.TrimPrefix(addr, "0x")
					}
					out[j], verb = addr, 's'
				case strings.ContainsRune("vsqxXw", verb):
					mode := byte(verb)
					if verb == 'v' && sharp {
						mode, verb = '#', 's'
					}
					out[j] = v
					order = append(order, j)
					modes = append(modes, mode)
				default:
					out[j] = printable(v)
				}
			}
		}
		c.selectArg(j)
		c.WriteRune(verb)
	}
	// Only unindexed formats print unused arguments as EXTRA diagnostics.
	if !c.indexed {
		for j := min(c.next, len(args)); j < len(args); j++ {
			if _, boxed := args[j].(*scriptBox); boxed {
				out[j] = printable(args[j])
			}
		}
	}
	return c.String(), out, order, string(modes)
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
	if _, ok := native.(printedRecord); ok {
		return text
	}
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

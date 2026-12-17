package engine

import (
	"fmt"
	"hash/maphash"
	"io"
	"math"
	"os"
	"reflect"
	"strings"

	"github.com/goplus/ixgo2/internal/vm"
)

// Variadic adapters write to the same contiguous result window as direct calls.
type boxedAdapter func(results []Slot, fixed, tail []any)

func VoidAdapter(f func(...any)) boxedAdapter {
	return func(_ []Slot, args, tail []any) {
		if len(args) == 0 {
			args = tail
		} else {
			args = append(args, tail...)
		}
		f(args...)
	}
}

type BoxedArg struct {
	Index Reg
	Kind  Kind
}

// Keep the register layout and procedure limits, never a callback address.
type BoxedCallPlan struct {
	Args           []BoxedArg
	Fixed, MaxArgs int
	Spread         bool
	Tail           Reg
}

func (c *BoxedCallPlan) matches(sig reflect.Type, maxArgs int) bool {
	n := len(c.Args)
	if c.MaxArgs != maxArgs || maxArgs > 0 && n > maxArgs {
		return false
	}
	if sig == nil {
		return !c.Spread && c.Fixed == n
	}
	if !sig.IsVariadic() {
		return !c.Spread && c.Fixed == n && n == sig.NumIn()
	}
	if c.Fixed != sig.NumIn()-1 || n < c.Fixed {
		return false
	}
	return !c.Spread || n == c.Fixed && sig.In(c.Fixed) == reflect.TypeFor[[]any]()
}

func (c *BoxedCallPlan) bind(fn boxedAdapter) NativeCall {
	return NativeCall{Invoke: func(r []Slot, d, _, _ Reg) {
		var values []any
		if len(c.Args) > 0 {
			values = make([]any, len(c.Args))
		}
		for j, p := range c.Args {
			values[j] = Value{r[p.Index], p.Kind}.Interface()
		}
		// Keep the original tail for spread calls. Prefix concatenation would
		// lose typed nils, capacity, and writes through the host slice.
		var tail []any
		if c.Spread {
			tail = sliceOf[any](r[c.Tail].X)
			if c.MaxArgs > 0 && c.Fixed+len(tail) > c.MaxArgs {
				panic(fmt.Sprintf("host procedure accepts at most %d arguments", c.MaxArgs))
			}
		} else if len(values) > c.Fixed {
			tail = values[c.Fixed:]
		}
		fn(r[d:], values[:c.Fixed], tail)
	}}
}

// Keep non-string spacing in Print/Sprint after resolving the method in
// script bytecode. The host receives only the rendered text.
type printedValue struct{ text string }

func (v printedValue) String() string { return v.text }

// Leave widths, indexing and malformed formats to fmt.
func SimpleVerbs(format []byte, count int) []byte {
	verbs := make([]byte, count)
	n := 1
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i == len(format) {
			return nil
		}
		if format[i] == '%' {
			continue
		}
		if n < count && format[i] == '+' && i+1 < len(format) && format[i+1] == 'v' {
			verbs[n] = '+'
			n++
			i++
			continue
		}
		if n >= count || !strings.ContainsRune("vTsdtxXqbfegwc", rune(format[i])) {
			return nil
		}
		verbs[n] = format[i]
		if format[i] == 'T' {
			format[i] = 's'
		}
		n++
	}
	if n != count {
		return nil
	}
	return verbs
}

func pointerText(p Slot) string {
	if p.X == nil {
		return "<nil>"
	}
	if p.I != 0 {
		p.X = resolvePointer(nil, p.X, p.I)
	}
	return fmt.Sprintf("%p", p.X)
}

// Keep redirects separate from user-supplied package function replacements.
type BuiltinOutput struct {
	invoke  func(...any)
	records bool
}

func PrintBindings(out io.Writer) Bindings { return printBindings(out, false) }

// PrintAnyBindings also permits built-in print and println to render
// script records with scalar fields. The default bindings reject records.
func PrintAnyBindings(out io.Writer) Bindings { return printBindings(out, true) }

func printBindings(out io.Writer, records bool) Bindings {
	if out == nil {
		out = os.Stdout
	}
	return Bindings{
		"print":       BuiltinOutput{BuiltinPrinter(out, false), records},
		"println":     BuiltinOutput{BuiltinPrinter(out, true), records},
		"fmt.Print":   func(args ...any) (int, error) { return fmt.Fprint(out, args...) },
		"fmt.Println": func(args ...any) (int, error) { return fmt.Fprintln(out, args...) },
		"fmt.Printf":  FormatBinding{func(format string, args ...any) (int, error) { return fmt.Fprintf(out, format, args...) }},
	}
}

// Preserve the two-word print format without exposing process addresses.
// The tokens are display-only and cannot be converted to VM pointers.
var printSeed = maphash.MakeSeed()

func interfaceWords(v any) string {
	words := reflect.ValueOf(&v).Elem().InterfaceData()
	for j, w := range words {
		if w != 0 {
			words[j] = uintptr(maphash.Comparable(printSeed, w))
		}
	}
	return fmt.Sprintf("(%#x,%#x)", words[0], words[1])
}

func BuiltinPrinter(out io.Writer, line bool) func(...any) {
	if out == nil {
		out = os.Stdout
	}
	return func(args ...any) {
		var buf strings.Builder
		for i, arg := range args {
			if i > 0 && line {
				buf.WriteByte(' ')
			}
			v := reflect.ValueOf(arg)
			switch v.Kind() {
			case reflect.Invalid:
				buf.WriteString("(0x0,0x0)")
			case reflect.Slice:
				fmt.Fprintf(&buf, "[%d/%d]%p", v.Len(), v.Cap(), arg)
			case reflect.Map, reflect.Chan:
				fmt.Fprintf(&buf, "%p", arg)
			default:
				fmt.Fprint(&buf, arg)
			}
		}
		if line {
			buf.WriteByte('\n')
		}
		if _, err := io.WriteString(out, buf.String()); err != nil {
			panic(err)
		}
	}
}

func printable(x any) any {
	b, ok := x.(*scriptBox)
	if !ok {
		return x
	}
	t := b.typ
	if t.Kind != PointerKind || t.hasView() && t.Elem != nil && t.Elem.Kind == Structure {
		if v, err := new(nativeValues).argument(b); err == nil {
			return v
		}
	}
	if t.Kind == PointerKind {
		return printedValue{pointerText(b.value)}
	}
	return printedValue{fmt.Sprintf("<%s>", b.typ.Name)}
}

type PrintOp uint8

const (
	RenderWords PrintOp = iota + 1
	RenderType
	RenderString
	RenderNil
	RenderPointer
	RenderRecord
	RenderRecordPointer
	RenderData
)

// Keep script method calls in bytecode. Only the final conversion to a
// printable host value needs an adapter, bound once at compile or load.
type PrintPlan struct {
	Op       PrintOp
	Dst, Src Reg
	Fields   []Kind
}

func (p *PrintPlan) valid(n int) bool {
	if int(max(p.Src, p.Dst)) >= n {
		return false
	}
	switch p.Op {
	case RenderWords, RenderType, RenderString, RenderPointer, RenderData:
		return len(p.Fields) == 0
	case RenderNil:
		return p.Src == 0 && len(p.Fields) == 0
	case RenderRecord, RenderRecordPointer:
		if len(p.Fields) >= math.MaxUint16 {
			return false
		}
		for _, k := range p.Fields {
			if !k.IsScalar() && k != PointerKind && k != OpaqueKind {
				return false
			}
		}
		return true
	}
	return false
}

func (p *PrintPlan) bind() func([]Slot) {
	dst, src := p.Dst, p.Src
	switch p.Op {
	case RenderWords:
		return func(r []Slot) { r[dst] = vm.Str(interfaceWords(r[src].X)) }
	case RenderType:
		return func(r []Slot) {
			v := r[src].X
			if box, ok := v.(*scriptBox); ok {
				r[dst] = vm.Str(box.typ.Name)
			} else {
				r[dst] = vm.Str(fmt.Sprintf("%T", v))
			}
		}
	case RenderString:
		return func(r []Slot) { r[dst] = Slot{X: printedValue{r[src].Text}} }
	case RenderNil:
		nilValue := Slot{X: printedValue{"<nil>"}}
		return func(r []Slot) { r[dst] = nilValue }
	case RenderData:
		return func(r []Slot) { r[dst] = Slot{X: printable(hostAny(&r[src]))} }
	case RenderPointer:
		return func(r []Slot) { r[dst] = Slot{X: printedValue{pointerText(r[src])}} }
	case RenderRecord, RenderRecordPointer:
		return func(r []Slot) { r[dst] = Slot{X: p.recordValue(r[src].X.(Fields))} }
	}
	panic("invalid print operation")
}

func (p *PrintPlan) recordValue(fields Fields) printedValue {
	var buf strings.Builder
	if p.Op == RenderRecordPointer {
		buf.WriteByte('&')
	}
	buf.WriteByte('{')
	for i, k := range p.Fields {
		if i > 0 {
			buf.WriteByte(' ')
		}
		if k == PointerKind {
			buf.WriteString(pointerText(fields[i]))
		} else {
			fmt.Fprint(&buf, Value{fields[i], k}.Interface())
		}
	}
	buf.WriteByte('}')
	return printedValue{buf.String()}
}

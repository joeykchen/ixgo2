package engine

import (
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/vm"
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

// Keep the register layout and procedure limits, never a callback address.
type BoxedCallPlan struct {
	Args           []Variable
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
		fixed, tail := c.arguments(r)
		fn(r[d:], fixed, tail)
	}}
}

func (c *BoxedCallPlan) arguments(r []Slot) ([]any, []any) {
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
	return values[:c.Fixed], tail
}

// Use the instance-aware dispatcher for standard output even with tracing
// enabled. Keep the original host call and adapter for image serialization.
func (fn *Function) planOutput() {
	for _, call := range fn.CallPlans {
		if !call.output {
			continue
		}
		for pc, in := range fn.Code {
			if in.Op == vm.Host && fn.CallPlans[in.A].output {
				fn.ensureExec()[pc].Op = opOutput
			}
		}
		return
	}
}

func (fn *Function) invokeHost(i *Instance, r []Slot, in Instruction) {
	if in.Op != opOutput || !i.config.PrintToStdout {
		h := &fn.Calls[in.A]
		h.Invoke(r, in.D, h.X, h.Y)
		return
	}
	call := &fn.CallPlans[in.A]
	fixed, tail := call.Boxed.arguments(r)
	out := instanceStdout{i}
	dst := r[in.D:]
	switch call.Origin.Name {
	case "print", "println":
		hostabi.BuiltinPrinter(out, call.Origin.Name == "println")(fixed...)
	case "fmt.Print":
		dst[0].I, dst[1].X = fmt.Fprint(out, tail...)
	case "fmt.Println":
		dst[0].I, dst[1].X = fmt.Fprintln(out, tail...)
	case "fmt.Printf":
		dst[0].I, dst[1].X = fmt.Fprintf(out, fixed[0].(string), tail...)
	}
}

// Keep non-string spacing in Print/Sprint after resolving the method in
// script bytecode. The host receives only the rendered text.
type printedValue struct{ text string }

func (v printedValue) String() string { return v.text }

func pointerText(p Slot) string {
	if p.X == nil && p.I == 0 {
		return "<nil>"
	}
	return addressText(p)
}

// Formatting and standalone uintptr conversions use the same opaque identity.
// The token does not retain the object or expose a host address.
func addressToken(p Slot) uintptr {
	if a, ok := p.X.(*opaqueAddress); ok {
		p = a.location()
	}
	// Transparent record wrappers and their first field start at the same address.
	for {
		if view, ok := p.X.(recordWrapper); ok {
			p = Slot{X: view.root, I: view.offset}
		} else if p.I == 1 {
			p = parentAddress(p.X)
		} else {
			return hostabi.AddressToken(pointerKey(p))
		}
	}
}

func addressText(p Slot) string {
	return fmt.Sprintf("%#x", addressToken(p))
}

// An untyped nil interface renders as %!p(<nil>), unlike a typed nil pointer.
func reflectAddress(v any) string {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer:
		if !rv.IsNil() {
			return addressText(Slot{X: v})
		}
		fallthrough
	case reflect.Chan, reflect.Map, reflect.Func, reflect.Slice, reflect.UnsafePointer:
		return fmt.Sprintf("%#x", hostabi.AddressToken(rv.Pointer()))
	}
	return fmt.Sprintf("%p", v)
}

func interfaceAddress(v any) string {
	if b, ok := v.(*scriptBox); ok {
		k := b.typ.Kind
		switch {
		case k.IsAddress(), k == Callable:
			return addressText(b.value)
		case k.IsMap(), k.IsSlice(), k.IsChannel():
			// A native copy would lose the original backing storage identity.
			v = b.value.X
			if v == nil {
				return "0x0"
			}
		default:
			v = printable(b)
		}
	}
	return reflectAddress(v)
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
		"print":       BuiltinOutput{hostabi.BuiltinPrinter(out, false), records},
		"println":     BuiltinOutput{hostabi.BuiltinPrinter(out, true), records},
		"fmt.Print":   FormatBinding{func(args ...any) (int, error) { return fmt.Fprint(out, args...) }},
		"fmt.Println": FormatBinding{func(args ...any) (int, error) { return fmt.Fprintln(out, args...) }},
		"fmt.Printf":  FormatBinding{func(format string, args ...any) (int, error) { return fmt.Fprintf(out, format, args...) }},
	}
}

// fmt emits a literal <nil> when a method panics on a nil pointer,
// even for verbs that would normally quote or pad a string.
type printedNil struct{}

func (printedNil) Format(w fmt.State, _ rune) { io.WriteString(w, "<nil>") }

func printable(x any) any {
	b, ok := x.(*scriptBox)
	if ok && (b.typ.Kind == Callable || b.typ.Kind == OpaqueKind) {
		return printedValue{pointerText(b.value)}
	}
	if !ok || b.typ.Kind != PointerKind {
		if v, err := (&DataView{readOnly: true, display: true}).unbox(x); err == nil {
			return v
		}
		if !ok {
			return printedValue{"<unsupported>"}
		}
	}
	t := b.typ
	if t.Kind == PointerKind {
		if t.hasView() && t.Elem != nil && t.Elem.Kind == Structure {
			if cell := stableCell(b.value); cell != nil {
				raw := storage.Read(*cell)
				if r, ok := printRecordPart(t.Elem, raw); ok {
					record := r.(printedRecord)
					record.prefix = "&"
					return record
				}
				if v, err := new(nativeValues).argument(b); err == nil {
					return v
				}
			}
		}
		return printedValue{pointerText(b.value)}
	}
	if t.Kind == Structure {
		if r, ok := printRecordPart(t, b.value); ok {
			return r
		}
	}
	return printedValue{fmt.Sprintf("<%s>", b.typ.Name)}
}

// Embedded and blank fields cannot always be represented by a native
// struct. Keep their names and values for fmt without exporting VM slots.
type printedRecord struct {
	name   string
	prefix string
	fields []printedField
}

type printedField struct {
	name  string
	value any
}

func printRecordPart(t *DynamicType, raw Slot) (any, bool) {
	k := t.Kind
	if k == PointerKind {
		return printedValue{pointerText(raw)}, true
	}
	if k.IsScalar() || k.IsArray() && k.ArrayElem().IsScalar() {
		return Value{raw, k}.underlyingValue(), true
	}
	fields, ok := raw.X.(Fields)
	if !ok || k != Structure || !t.hasView() || len(fields) != len(t.Fields) {
		return nil, false
	}
	out := make([]printedField, len(fields))
	for j, child := range t.Fields {
		value, ok := printRecordPart(child, storage.Read(fields[j]))
		if !ok {
			return nil, false
		}
		out[j] = printedField{reflectx.FieldAt(t.View, j).Name, value}
	}
	return printedRecord{name: t.Name, fields: out}, true
}

func (r printedRecord) Format(w fmt.State, verb rune) {
	format := fmt.FormatString(w, verb)
	sharp := verb == 'v' && w.Flag('#')
	io.WriteString(w, r.prefix)
	if sharp {
		io.WriteString(w, r.name)
	}
	io.WriteString(w, "{")
	for j, field := range r.fields {
		if j != 0 {
			if sharp {
				io.WriteString(w, ",")
			}
			io.WriteString(w, " ")
		}
		if sharp || verb == 'v' && w.Flag('+') {
			io.WriteString(w, field.name+":")
		}
		fmt.Fprintf(w, format, field.value)
	}
	io.WriteString(w, "}")
}

type PrintOp uint8

const (
	RenderWords PrintOp = iota + 1
	RenderString
	RenderNil
	RenderPointer
	RenderRecord
	RenderRecordPointer
	RenderAddress
)

// Keep script method calls in bytecode. Only the final conversion to a
// printable host value needs an adapter, bound once at compile or load.
type PrintPlan struct {
	Op       PrintOp
	Dst, Src Reg
	Fields   []Kind
}

func validPrintFields(fields []Kind) bool {
	if len(fields) >= math.MaxUint16 {
		return false
	}
	for _, k := range fields {
		if !k.IsScalar() && k != PointerKind && k != OpaqueKind {
			return false
		}
	}
	return true
}

func (p *PrintPlan) valid(n int) bool {
	if !validRegisterSet(n, p.Src, p.Dst) {
		return false
	}
	switch p.Op {
	case RenderWords, RenderString, RenderPointer, RenderAddress:
		return len(p.Fields) == 0
	case RenderNil:
		return p.Src == 0 && len(p.Fields) == 0
	case RenderRecord, RenderRecordPointer:
		return validPrintFields(p.Fields)
	}
	return false
}

func (p *PrintPlan) bind() func([]Slot) {
	dst, src := p.Dst, p.Src
	switch p.Op {
	case RenderWords:
		return func(r []Slot) { r[dst] = vm.Str(hostabi.InterfaceWords(r[src].X)) }
	case RenderString:
		return func(r []Slot) { r[dst] = Slot{X: printedValue{r[dst].Text}} }
	case RenderNil:
		nilValue := Slot{X: printedValue{"<nil>"}}
		return func(r []Slot) { r[dst] = nilValue }
	case RenderAddress:
		return func(r []Slot) { r[dst] = vm.Str(interfaceAddress(hostAny(&r[src]))) }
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

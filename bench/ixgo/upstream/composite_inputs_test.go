package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"strings"
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func freshName(source, name string) string {
	for strings.Contains(source, name) {
		name += "_"
	}
	return name
}

// Materialize typed arguments in a separate file, leaving every original
// entry intact. A fresh instance owns all maps and callback functions.
func bindInputs(source string, probes []probe, bindings ixgo2.Bindings) string {
	var b strings.Builder
	for j, p := range probes {
		if p.deref != "" {
			fmt.Fprintf(&b, "func %s(n int) any { p:=%s(n); if p==nil{return nil};return *p }\n", p.deref, p.name)
			continue
		}
		if p.hook == nil && p.literal == nil {
			continue
		}
		name := freshName(source, fmt.Sprintf("__replayArg%d", j))
		if h := p.hook; h != nil {
			h.name = name
			bindings[name+"Host"] = h.host
			fmt.Fprintf(&b, "var %s = %sHost\n", name, name)
			continue
		}
		a := p.literal
		a.name = name
		if a.pointer {
			// Array pointers cannot cross the native boundary. Invoke the
			// original entry with typed nil inside the script instead.
			fmt.Fprintf(&b, "func %s(){%s(nil)}\n", name, p.name)
			continue
		}
		for i, args := range a.rows() {
			fmt.Fprintf(&b, "var %s = %#v\n", a.id(i), args[a.index].Interface())
		}
	}
	return b.String()
}

// The fixture provides fresh native values on each run. Only the indexed
// argument needs a script-owned value. Other arguments use normal bindings.
type literalInput struct {
	name    string
	index   int
	pointer bool
	rows    func() [][]ixgo2.Value
}

func (a *literalInput) id(i int) string { return fmt.Sprintf("%s_%d", a.name, i) }

func (p *probe) bindLiterals(i *ixgo2.Instance) error {
	a := p.literal
	if a.pointer {
		p.name, p.bound = a.name, [][]ixgo2.Value{nil}
		return nil
	}
	p.bound = a.rows()
	for j, args := range p.bound {
		v, ok := i.Global(a.id(j))
		if !ok {
			return fmt.Errorf("missing input %s", a.id(j))
		}
		args[a.index] = v
	}
	return nil
}

func (p *probe) literalInput(list *ast.FieldList, named map[string]*ast.TypeSpec) *literalInput {
	var keys []string
	for _, field := range list.List {
		typ := field.Type
		if t := named[baseName(typ)]; t != nil {
			typ = t.Type
		}
		for range max(1, len(field.Names)) {
			keys = append(keys, types.ExprString(typ))
		}
	}
	a := new(literalInput)
	switch strings.Join(keys, ",") {
	case "*[2]int":
		return &literalInput{pointer: true, rows: func() [][]ixgo2.Value { return [][]ixgo2.Value{{ixgo2.Any((*[2]int)(nil))}} }}
	case "[2]int":
		a.rows = func() [][]ixgo2.Value { return [][]ixgo2.Value{{ixgo2.Any([2]int{3, 4})}} }
	case "[3]int,int":
		a.rows = func() [][]ixgo2.Value {
			var rows [][]ixgo2.Value
			for n := range 4 {
				rows = append(rows, []ixgo2.Value{ixgo2.Any([3]int{4, 5, 6}), ixgo2.Int(n)})
			}
			return rows
		}
	case "[]int,string,map[int]int,chan int":
		a.index, a.rows = 2, lengthInputs
	default:
		if len(keys) == 0 || keys[0] != "map[string]int" {
			return nil
		}
		for _, k := range keys[1:] {
			if k != "any" && samples[k] == nil {
				return nil
			}
		}
		a.rows = func() [][]ixgo2.Value { return mapInputs(keys[1:]) }
	}
	p.params = keys
	return a
}

func lengthInputs() [][]ixgo2.Value {
	ch := make(chan int, 4)
	ch <- 1
	return [][]ixgo2.Value{
		{ixgo2.Ints(nil), ixgo2.String("abc"), ixgo2.Any(map[int]int(nil)), ixgo2.Chan((chan int)(nil))},
		{ixgo2.Ints(make([]int, 2, 5)), ixgo2.String("abc"), ixgo2.Any(map[int]int{1: 2}), ixgo2.Chan(ch)},
	}
}

func mapInputs(tail []string) [][]ixgo2.Value {
	var rows [][]ixgo2.Value
	for i, m := range []map[string]int{{}, {"key": 7, "x": 8}, nil} {
		row := []ixgo2.Value{ixgo2.Any(m)}
		for j, k := range tail {
			if k == "any" {
				row = append(row, ixgo2.Any(i))
			} else {
				row = append(row, samples[k](i+j+1))
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func TestReplayCompositeInputs(t *testing.T) {
	report := scanCorpus(t)
	run := func(test string) row { return replay(mainScript(t, report, "instruction_test.go", test), report) }
	ptr := run("TestDescriptionNilArrayPointerIndex")
	if len(ptr.Calls) != 2 {
		t.Fatalf("%+v", ptr)
	}
	for _, c := range ptr.Calls {
		if c.Status != "panic_match" || !strings.Contains(c.Reference.Failure, "nil pointer dereference") {
			t.Errorf("%+v", c)
		}
	}
	lengths := run("TestBytecodeLengthNamedAndNil")
	if lengths.Status != "match" || len(lengths.Calls) != 1 {
		t.Fatalf("%+v", lengths)
	}
	got := lengths.Calls[0].Fast.Values
	if !slices.Contains(got, "int:3") || !slices.Contains(got, "int:16") {
		t.Fatalf("%v", got)
	}
	effects := run("TestDescriptionSideEffectMetadata")
	for _, c := range effects.Calls {
		if c.Name == "update" && c.Status == "panic_match" && slices.Contains(c.Fast.Values, `arg0=map[string]int:map[string]int{"key":7, "x":2}`) {
			return
		}
	}
	t.Errorf("missing map write before nil map panic: %+v", effects)
}

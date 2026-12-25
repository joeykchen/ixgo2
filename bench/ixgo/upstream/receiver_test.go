package upstream

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Replay the receiver input tables separately from the strict, typed report.
// Each interpreter owns its type objects. Check their names, package paths,
// underlying kinds and values, plus object identity within one program.
func TestReceiverTemplates(t *testing.T) {
	count := 0
	for _, s := range scanCorpus(t).Scripts {
		count += len(s.Receivers)
		for _, r := range s.Receivers {
			t.Run(s.Test+"/"+r.Base, func(t *testing.T) {
				check := receiverCheck(t, r.Source, r.Base, "Number")
				switch s.Test {
				case "TestInterpreterReceiverAffine":
					checkReceiverAffine(check)
				case "TestInterpreterReceiverBitwise":
					checkReceiverBitwise(check)
				case "TestInterpreterReceiverShiftNegation":
					checkShiftNegation(check)
				case "TestInterpreterReceiverFloatingArithmeticOrder", "TestInterpreterReceiverFloatingAliasAndNil":
					checkFloatingReceiver(s.Test, r.Base, check)
				default:
					t.Fatalf("missing input table for %s", s.Test)
				}
			})
		}
	}
	if count < 30 {
		t.Fatalf("missing receiver templates: got %d instances, expected at least 30", count)
	}
}

func checkReceiverAffine(check func(string, ...ixgo2.Value)) {
	for _, initial := range []int{0, 1, -3, 127, 255, math.MaxInt - 1} {
		for _, factor := range []int{0, 1, -1, 2, -3, 129} {
			for n := range 8 {
				check("run", ixgo2.Int(n), ixgo2.Int(initial), ixgo2.Int(factor))
			}
		}
	}
}

func checkReceiverBitwise(check func(string, ...ixgo2.Value)) {
	for _, x := range []uint64{0, 1, 0x80, 0xff, 1 << 63, 0xaaaaaaaaaaaaaaaa, math.MaxUint64} {
		for _, k := range []uint64{0, 1, 0x55, 1 << 63, math.MaxUint64} {
			for _, n := range []int{0, 1, 5} {
				check("run", ixgo2.Int(n), ixgo2.Uint64(x), ixgo2.Uint64(k))
			}
		}
	}
}

func checkShiftNegation(check func(string, ...ixgo2.Value)) {
	for _, x := range []uint64{0, 1, 127, 1 << 63, math.MaxUint64} {
		for _, shift := range []uint64{0, 1, 7, 8, 15, 16, 31, 32, 63, 64, 65, 256, 1 << 63, math.MaxUint64} {
			for _, k := range []int{0, -1, 2, 128} {
				check("run", ixgo2.Int(4), ixgo2.Uint64(x), ixgo2.Uint64(shift), ixgo2.Int(k))
			}
		}
	}
}

func checkFloatingReceiver(test, base string, check func(string, ...ixgo2.Value)) {
	switch test {
	case "TestInterpreterReceiverFloatingArithmeticOrder":
		tiny, number := math.SmallestNonzeroFloat64, ixgo2.Float
		if base == "float32" {
			tiny, number = math.SmallestNonzeroFloat32, func(x float64) ixgo2.Value { return ixgo2.Float32(float32(x)) }
		}
		for _, pair := range [][2]float64{
			{1, 1 << 54}, {1.25, 3}, {0, 0}, {math.Copysign(0, -1), 2}, {math.Inf(1), 2},
			{1, math.Inf(-1)}, {math.Float64frombits(0x7ff8000000000123), 1}, {tiny, 2},
		} {
			check("run", ixgo2.Int(5), number(pair[0]), number(pair[1]))
		}
	case "TestInterpreterReceiverFloatingAliasAndNil":
		for _, alias := range []bool{false, true} {
			check("run", ixgo2.Int(5), ixgo2.Bool(alias))
		}
		check("nilok")
		for _, name := range []string{"nilrecv", "nilarg"} {
			for range 2 {
				check(name)
			}
		}
	}
}

func scalarInstance(t *testing.T, src string, opt compiler.Options) *ixgo2.Instance {
	t.Helper()
	return receiverInstance(t, src, opt, false)
}

func receiverInstance(t *testing.T, src string, opt compiler.Options, loaded bool) *ixgo2.Instance {
	t.Helper()
	prog, err := opt.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if loaded {
		prog = reloadProgram(t, prog, opt)
	}
	inst, err := prog.NewWithConfig(ixgo2.InstanceConfig{InitBudget: limit})
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func receiverCheck(t *testing.T, src, base, named string) func(string, ...ixgo2.Value) {
	return receiverComparison(t, src, base, named, loadReference(t, src), false, false)
}

func receiverComparison(t *testing.T, src, base, named string, ref *ixgo.Interp, memo, loaded bool) func(string, ...ixgo2.Value) {
	var bound reflect.Type
	opt := compiler.Options{Memoize: memo, ScalarType: func(path, name string, underlying reflect.Type) reflect.Type {
		rt := reflectx.NamedTypeOf(path, name, underlying)
		if name == named {
			bound = rt
		}
		return rt
	}}
	inst := receiverInstance(t, src, opt, loaded)
	return func(name string, args ...ixgo2.Value) {
		in := nativeArgs(args)
		expected, refErr := ref.RunFunc(name, in...)
		f, err := inst.Bind(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, budget := range []int{limit, 1} {
			value, err := invoke(f, budget, args...)
			if name == "nilrecv" || name == "nilarg" {
				var p *ixgo2.PanicError
				if refErr == nil || !errors.As(err, &p) || !strings.Contains(refErr.Error(), "nil pointer") || !strings.Contains(err.Error(), "nil pointer") {
					t.Fatalf("%s: ixgo=%v, ixgo2=%v", name, refErr, err)
				}
				continue
			}
			if refErr != nil || err != nil {
				t.Fatalf("%s %v: ixgo=%v, ixgo2=%v", name, in, refErr, err)
			}
			got, want := value.Results(), reflect.ValueOf(expected)
			if want.Kind() != reflect.Slice {
				want = reflect.ValueOf([]any{expected})
			}
			if len(got) != want.Len() {
				t.Fatalf("got %d values, want %d", len(got), want.Len())
			}
			for i, v := range got {
				a, b := v.Interface(), want.Index(i).Interface()
				if !sameReceiverValue(a, b, base, named, bound) {
					t.Fatalf("%s %v, budget %d result %d: ixgo2=%T(%#v), ixgo=%T(%#v)", name, in, budget, i, a, a, b, b)
				}
			}
		}
	}
}

func sameReceiverValue(got, want any, base, named string, bound reflect.Type) bool {
	a, b := reflect.ValueOf(got), reflect.ValueOf(want)
	if a.Type() != b.Type() {
		if a.Type() != bound || a.Type().Name() != named || b.Type().Name() != named ||
			a.Type().PkgPath() != b.Type().PkgPath() || b.Kind().String() != base || a.Kind() != b.Kind() {
			return false
		}
		want = b.Convert(a.Type()).Interface()
	}
	switch a.Kind() {
	case reflect.Float32:
		return math.Float32bits(float32(a.Float())) == math.Float32bits(float32(b.Float()))
	case reflect.Float64:
		return math.Float64bits(a.Float()) == math.Float64bits(b.Float())
	}
	return got == want
}

// In contrast to the independent factories above, this host supplies one
// concrete type object to both interpreters, so direct type equality is required.
func TestReceiverSharedType(t *testing.T) {
	src := symbolSource(t, "interp_memo_test.go", "TestInterpreterReceiverAffinePointerOperand")
	ref := loadReference(t, src)
	typ, ok := ref.GetType("Number")
	if !ok || typ.PkgPath() != "main" || typ.Name() != "Number" || typ.Kind() != reflect.Int16 {
		t.Fatal(typ)
	}
	opt := compiler.Options{ScalarType: func(path, name string, underlying reflect.Type) reflect.Type {
		if path == typ.PkgPath() && name == typ.Name() {
			return typ
		}
		return nil
	}}
	f, err := scalarInstance(t, src, opt).Bind("run")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		want, err := ref.RunFunc("run", 9, 7, -3)
		if err != nil {
			t.Fatal(err)
		}
		got, err := invoke(f, budget, ixgo2.Int(9), ixgo2.Int(7), ixgo2.Int(-3))
		if err != nil || reflect.TypeOf(got.Interface()) != typ || got.Interface() != want {
			t.Fatal(got.Interface(), want, err)
		}
	}
}

// The script invokes a method on an interface holding a named counter,
// but the exported result is a plain int. Avoid propagating the receiver type.
func TestExecutionScalarDispatch(t *testing.T) {
	src := symbolSource(t, "execution_test.go", "TestExecutionDescriptionWithoutCompilation")
	ref := loadReference(t, src)
	want, err := ref.RunFunc("method")
	if err != nil || want != 42 {
		t.Fatal(want, err)
	}
	opt := compiler.Options{ScalarType: reflectx.NamedTypeOf}
	f, err := scalarInstance(t, src, opt).Bind("method")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		got, err := invoke(f, budget)
		if err != nil || got.Interface() != want {
			t.Fatal(got.Interface(), want, err)
		}
	}
}

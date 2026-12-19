package upstream

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// These scripts have host-only entry points. Bind their methods directly
// on the original types, including selection receivers for promoted methods.
type methodInput struct {
	recv, name, test string
	fields           []ixgo2.Value
	observe          string
	output           *bytes.Buffer
}

const sccpTest = "TestMethodsAndClosures"
const lookupTest = "TestBytecodeFindMethodAfterRoundTrip"
const releaseTest = "TestBytecodeReleasesMethods"
const promotionTest = "TestCompilerBindsReflectionOnlyGenericMethod"
const privateTest = "TestGetTypeBindsReflectionOnlyPrivateMethod"
const equivalentTest = "TestFindMethodResolvesEquivalentDeclaration"
const stackMethodTest = "TestStackSingleArgMethodReusesCallerFrame"

func (r *row) runMethods(src string, p *ixgo2.Program, f *replayFixture) error {
	mode := ixgo.DisableMemo | ixgo.SupportMultipleInterp
	switch f.test {
	case lookupTest, releaseTest:
		mode = lookupMode
	case equivalentTest:
		mode = ixgo.SupportMultipleInterp
	}
	ctx := ixgo.NewContext(mode)
	ctx.SetPrintOutput(&referenceOutput)
	if err := f.register(ctx); err != nil {
		return err
	}
	if f.test == stackMethodTest {
		ctx.SetLeastCallForEnablePool(0)
	}
	pkg, err := ctx.LoadFile("main.go", src)
	if err != nil {
		return err
	}
	ref, err := ctx.NewInterp(pkg)
	if err != nil {
		return err
	}
	defer ref.UnsafeRelease()
	if err := ref.RunInit(); err != nil {
		return err
	}
	for _, m := range f.receivers {
		m.output = f.out
		r.record(f.test, m.compare(p, pkg.Pkg, ref))
	}
	return nil
}

// Selection signatures preserve pointer receivers and promotions. The
// loaded reference and independently restored packages can reuse this query.
func (m methodInput) selection(pkg *types.Package) *types.Func {
	name, ptr := strings.CutPrefix(m.recv, "*")
	typ := pkg.Scope().Lookup(name).Type()
	if ptr {
		typ = types.NewPointer(typ)
	}
	sel := types.NewMethodSet(typ).Lookup(pkg, m.name)
	return types.NewFunc(token.NoPos, pkg, m.name, sel.Type().(*types.Signature))
}

func (m methodInput) compare(p *ixgo2.Program, pkg *types.Package, ref *ixgo.Interp) call {
	var query *types.Func
	switch m.test {
	case lookupTest:
		query = m.selection(pkg)
	case equivalentTest:
		orig := pkg.Scope().Lookup(m.recv).Type().(*types.Named).Method(0)
		query = types.NewFunc(orig.Pos(), orig.Pkg(), orig.Name(), orig.Signature())
	}
	return call{
		Name:      m.recv + "." + m.name,
		Reference: m.reference(ref, query),
		Fast:      m.candidate(p, query, limit),
		Step:      m.candidate(p, query, 1),
	}
}

func (m methodInput) inputs(run func([]ixgo2.Value) (any, error), field func(string) (any, bool)) outcome {
	return m.sample().inputs(&replayFixture{}, func(args []ixgo2.Value) (any, error) {
		result, err := run(args)
		if err != nil || m.observe == "" {
			return result, err
		}
		value, ok := field(m.observe)
		if !ok || result != nil {
			return nil, fmt.Errorf("missing %s or unexpected result %v", m.observe, result)
		}
		return value, nil
	})
}

func (m methodInput) scalar() int {
	if m.test == releaseTest {
		return 0
	}
	return 40
}

func (m methodInput) reference(ref *ixgo.Interp, query *types.Func) (o outcome) {
	referenceOutput.Reset()
	defer func() { o.Print = referenceOutput.String() }()
	name, ptr := strings.CutPrefix(m.recv, "*")
	var v reflect.Value
	if m.test == promotionTest {
		x, err := ref.RunFunc("New")
		if err != nil {
			return outcome{Stage: "reference", Failure: err.Error()}
		}
		v = reflect.ValueOf(x)
	} else {
		typ, ok := ref.GetType(name)
		if !ok {
			return outcome{Stage: "reference", Failure: "missing " + name}
		}
		v = reflect.New(typ).Elem()
		if m.fields == nil {
			v.SetInt(int64(m.scalar()))
		} else {
			for j, value := range m.fields {
				field := v.Field(j)
				if field.Kind() == reflect.Struct && field.NumField() == 0 {
					continue
				}
				field.Set(reflect.ValueOf(value.Interface()).Convert(field.Type()))
			}
		}
		if ptr {
			v = v.Addr()
		}
	}
	var run func([]reflect.Value) []reflect.Value
	switch m.test {
	case lookupTest:
		sig := reflect.FuncOf([]reflect.Type{v.Type(), reflect.TypeFor[int]()}, []reflect.Type{reflect.TypeFor[int]()}, false)
		run = ref.FindMethod(sig, query)
	case equivalentTest:
		run = ref.FindMethod(reflect.TypeFor[func(int) int](), query)
	case privateTest:
		run = func(args []reflect.Value) []reflect.Value { return v.MethodByName(m.name).Call(args[1:]) }
	default:
		fn, ok := reflectx.MethodByName(v.Type(), m.name)
		if !ok {
			return outcome{Stage: "reference", Failure: "missing " + m.name}
		}
		run = fn.Func.Call
	}
	return m.inputs(func(args []ixgo2.Value) (any, error) {
		values := []reflect.Value{v}
		for _, a := range args {
			values = append(values, reflect.ValueOf(a.Interface()))
		}
		results := run(values)
		if len(results) == 0 {
			return nil, nil
		}
		if len(results) != 1 {
			return nil, fmt.Errorf("unexpected result count %d", len(results))
		}
		return results[0].Interface(), nil
	}, func(name string) (any, bool) {
		field := v.Elem().FieldByName(name)
		if !field.IsValid() {
			return nil, false
		}
		return field.Interface(), true
	})
}

func (m methodInput) receiver(i *ixgo2.Instance, budget int) (ixgo2.Value, error) {
	if m.test == promotionTest {
		f, err := i.Bind("New")
		if err != nil {
			return ixgo2.Value{}, err
		}
		return invoke(f, budget)
	}
	seed := ixgo2.Int(m.scalar())
	if m.fields != nil {
		seed = ixgo2.Record(m.fields...)
	}
	return i.Named(m.recv, seed)
}

func (m methodInput) candidate(p *ixgo2.Program, query *types.Func, budget int) (o outcome) {
	if m.output != nil {
		m.output.Reset()
		defer func() { o.Print = m.output.String() }()
	}
	i, err := p.New()
	if err != nil {
		return outcome{Stage: "init", Failure: err.Error()}
	}
	receiver, err := m.receiver(i, budget)
	if err != nil {
		return outcome{Stage: "receiver", Failure: err.Error()}
	}
	var method ixgo2.Value
	if query != nil {
		method, err = compiler.FindMethod(i, receiver.Interface(), query)
	} else {
		method, err = i.BindMethod(receiver.Interface(), m.name)
	}
	if err != nil {
		return outcome{Stage: "bind", Failure: err.Error()}
	}
	return m.inputs(func(args []ixgo2.Value) (any, error) {
		v, e := invoke(method.Func(), budget, args...)
		return v.Interface(), e
	}, func(name string) (any, bool) {
		field, ok := i.ReceiverField(receiver.Interface(), name)
		return field.Interface(), ok
	})
}

func TestReplayBoundMethods(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		file, test string
		names      []string
	}{
		{"bytecode_test.go", lookupTest, []string{"T.Add", "*T.Add", "*T.Inc", "Wrapped.Add", "*Wrapped.Inc"}},
		{"bytecode_test.go", releaseTest, []string{"Item.Value"}},
		{"context_test.go", promotionTest, []string{"Wrapped.Add"}},
		{"context_test.go", privateTest, []string{"hidden.Add"}},
		{"context_test.go", equivalentTest, []string{"T.Add"}},
		{"context_test.go", stackMethodTest, []string{"T.Add"}},
	} {
		t.Run(tc.test, func(t *testing.T) {
			if os.Getenv("IXGO_SUITE") != "local" && len(scriptsFor(report, tc.file, tc.test, "main")) == 0 {
				t.Skip("missing " + tc.test)
			}
			r := replay(mainScript(t, report, tc.file, tc.test), report)
			if r.Status != "match" || len(r.Calls) != len(tc.names) {
				t.Fatalf("%+v", r)
			}
			expected := []string{"int:42"}
			if tc.test == stackMethodTest {
				expected = append(expected, "int:43")
			}
			for i, c := range r.Calls {
				if c.Name != tc.names[i] || !slices.Equal(c.Reference.Values, expected) {
					t.Errorf("%+v", c)
				}
			}
		})
	}
}

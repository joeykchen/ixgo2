package upstream

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const fieldAddressTest = "TestPR598FieldAddrDescriptionIsIdempotent"

const bytecodeCheckMode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch

// Inspect script-only values in a separate Check function. The reference
// exposes the original results for an independent host check.
func (f *replayFixture) checkedInputs(s corpus.Script, in []probe) []probe {
	p := probe{name: "Run", results: 3}
	switch {
	case s.Test == "TestSCCPGoGolden/double-select":
		for j := range in {
			if in[j].name == "target" {
				in[j].tail = selectInputs
			}
		}
		return in
	case s.Path == fieldCacheFile && s.Test == fieldCacheTest:
		f.mode |= ixgo.EnableCachedReg
		f.test = fieldCacheTest
		f.argFile += fieldCacheCheck
		p = fieldCacheProbe()
	case s.Path == "instruction_test.go" && s.Test == fieldAddressTest:
		f.mode |= ixgo.DisableMemo | ixgo.EnableInstructionExecution | ixgo.EnableCachedReg
		f.argFile += fieldCheck
		p.params = []string{"int"}
		p.observe = checkFieldAddress
	case s.Path == "bytecode_test.go" && (s.Test == zeroGlobalTest || s.Test == runtimeNamesTest):
		f.mode |= bytecodeCheckMode
		p.bound = [][]ixgo2.Value{nil}
		if s.Test == zeroGlobalTest {
			f.argFile += zeroGlobalCheck
			p.observe = func(i *ixgo.Interp, _ []ixgo2.Value) (any, error) { return checkGlobalAddresses(i) }
		} else {
			f.options.StructType = reflectx.NamedTypeOf
			p.results = 1
		}
	default:
		return in
	}
	return append(in, p)
}

// Replacing the entire record must not detach the escaped pointer.
const fieldCheck = `
func Check(n int) (int, bool, int) {
 r:=new(record)
 p:=Run(r)
 *p=n
 got,same:=r.hidden,Run(r)==p
 *r=record{}
 return got,same,*p
}
`

func checkFieldAddress(i *ixgo.Interp, args []ixgo2.Value) (any, error) {
	typ, ok := i.GetType("record")
	if !ok {
		return nil, fmt.Errorf("missing record")
	}
	r := reflect.New(typ)
	v, err := i.RunFunc("Run", r.Interface())
	if err != nil {
		return nil, err
	}
	p := v.(*int)
	*p = args[0].Int()
	got := int(r.Elem().FieldByName("hidden").Int())
	again, err := i.RunFunc("Run", r.Interface())
	if err != nil {
		return nil, err
	}
	r.Elem().SetZero()
	return []any{got, again == p, *p}, nil
}

func TestReplayFieldPointer(t *testing.T) {
	report := scanCorpus(t)
	s := mainScript(t, report, "instruction_test.go", fieldAddressTest)
	checkSingleCall(t, replay(s, report), "Run", []string{
		"(int:0, bool:true, int:0)", "(int:1, bool:true, int:0)",
		"(int:5, bool:true, int:0)", "(int:2, bool:true, int:0)"})

	// Repeated public metadata reads at each suspension must leave the
	// stack, program counter and subsequent field access unchanged.
	f := bindPointerCheck(t, "main.go", s.Source, fieldCheck)
	f.Budget = 1
	v, e := f.Call(ixgo2.Int(42))
	seen := false
	for step := 0; errors.Is(e, ixgo2.ErrBudget) && step < 200; step++ {
		stack := f.Stack()
		if len(stack) > 0 && stack[0].Function == "Run" {
			seen = true
			for range 100 {
				if !slices.Equal(stack, f.Stack()) {
					t.Fatal("stack changed")
				}
			}
		}
		v, e = f.Resume()
	}
	if e != nil || !seen || !reflect.DeepEqual(v.Interface(), []any{42, true, 0}) {
		t.Fatal(seen, v.Interface(), e)
	}
}

package host

import (
	"reflect"
	"testing"
)

type ID int
type Row struct{ N int }
type Invalid struct{ N ID }

func TestModes(t *testing.T) {
	for _, tc := range []struct {
		arg                                 any
		static, callback, reflected, output bool
	}{
		{map[float64]string{}, true, true, true, true},
		{map[float64][]int{}, false, false, false, false},
		{map[int][]byte{}, false, false, true, false},
		{[][]int{}, false, false, true, false},
		{[][]ID{}, false, false, false, false},
		{[]complex64{}, false, false, false, false},
		{new(int), false, true, true, true},
		{new(ID), false, false, false, false},
		{Row{}, false, true, true, true},
		{new(Row), false, false, true, true},
		{Invalid{}, false, false, false, false},
	} {
		typ := reflect.TypeOf(tc.arg)
		if Static.Accepts(typ, true) != tc.static || Callback.Accepts(typ, true) != tc.callback || Reflected.Accepts(typ, true) != tc.reflected || Reflected.Accepts(typ, false) != tc.output {
			t.Errorf("unexpected conversions for %v", typ)
		}
	}
}

func TestProcedureTypes(t *testing.T) {
	type descriptor interface{ Name() string }
	scriptType := reflect.TypeFor[descriptor]()
	fn := reflect.TypeFor[func(descriptor, reflect.Type, error, []any)]()
	if got := NativeSignature(fn, scriptType, false); got != "func(reflect.Type, reflect.Type, error, []any)" {
		t.Fatal(got)
	}
	for arg := range fn.Ins() {
		if !ProcedureArgument(arg, scriptType) || ProcedureArgument(reflect.SliceOf(arg), scriptType) {
			t.Errorf("unexpected procedure conversion for %v", arg)
		}
	}
}

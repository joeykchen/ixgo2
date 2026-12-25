package engine

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestValueConstructors(t *testing.T) {
	var empty []struct{}
	cases := []struct {
		name  string
		value Value
		kind  Kind
		slot  Slot
		read  func(Value) any
		want  any
	}{
		{"int", Int(-42), Integer, Slot(vm.Integer(-42)), func(v Value) any { return v.Int() }, -42},
		{"int8", Int8(-8), Int8Kind, Slot(vm.Integer(-8)), func(v Value) any { return v.Int8() }, int8(-8)},
		{"int16", Int16(-16), Int16Kind, Slot(vm.Integer(-16)), func(v Value) any { return v.Int16() }, int16(-16)},
		{"int64", Int64(-64), Int64Kind, Slot(vm.Integer(-64)), func(v Value) any { return v.Int64() }, int64(-64)},
		{"uint", Uint(1), UintKind, Slot(vm.Integer(1)), func(v Value) any { return v.Uint() }, uint(1)},
		{"uint16", Uint16(16), Uint16Kind, Slot(vm.Integer(16)), func(v Value) any { return v.Uint16() }, uint16(16)},
		{"uint32", Uint32(32), Uint32Kind, Slot(vm.Integer(32)), func(v Value) any { return v.Uint32() }, uint32(32)},
		{"uint64", Uint64(64), Uint64Kind, Slot(vm.Integer(64)), func(v Value) any { return v.Uint64() }, uint64(64)},
		{"uintptr", Uintptr(128), UintptrKind, Slot(vm.Integer(128)), func(v Value) any { return v.Uintptr() }, uintptr(128)},
		{"byte", Byte(255), ByteKind, Slot(vm.Integer(255)), func(v Value) any { return v.Byte() }, byte(255)},
		{"rune", Rune(-128), RuneKind, Slot(vm.Integer(-128)), func(v Value) any { return v.Rune() }, rune(-128)},
		{"float32", Float32(1.5), Float32Kind, Slot(vm.Number(1.5)), func(v Value) any { return v.Float32() }, float32(1.5)},
		{"float", Float(-2.5), Floating, Slot(vm.Number(-2.5)), func(v Value) any { return v.Float() }, -2.5},
		{"bool", Bool(true), Boolean, Slot(vm.Boolean(true)), func(v Value) any { return v.Bool() }, true},
		{"string", String("ixgo"), Text, Slot(vm.Str("ixgo")), func(v Value) any { return v.Text() }, "ixgo"},
		{"ints", Ints([]int{1, 2}), Integers, Slot{X: []int{1, 2}}, func(v Value) any { return v.Ints() }, []int{1, 2}},
		{"floats", Floats([]float64{1.25}), floats, Slot{X: []float64{1.25}}, func(v Value) any { return v.Floats() }, []float64{1.25}},
		{"bytes", Bytes([]byte("ixgo")), ByteSlice, Slot{X: []byte("ixgo")}, func(v Value) any { return v.Bytes() }, []byte("ixgo")},
		{"runes", Runes([]rune("ixgo")), RuneSlice, Slot{X: []rune("ixgo")}, func(v Value) any { return v.Runes() }, []rune("ixgo")},
		{"anys", Anys([]any{"ixgo", 2}), AnySlice, Slot{X: []any{"ixgo", 2}}, func(v Value) any { return v.Anys() }, []any{"ixgo", 2}},
		{"bools", Bools([]bool{true, false}), boolSlice, Slot{X: []bool{true, false}}, func(v Value) any { return v.Bools() }, []bool{true, false}},
		{"strings", Strings([]string{"ixgo"}), stringSlice, Slot{X: []string{"ixgo"}}, func(v Value) any { return v.Strings() }, []string{"ixgo"}},
		{"empty structs", EmptyStructs(empty), emptySlice, Slot{X: empty}, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.value.k != tc.kind {
				t.Fatalf("kind = %s, want %s", tc.value.k, tc.kind)
			}
			if !reflect.DeepEqual(SlotOf(tc.value), tc.slot) {
				t.Fatalf("slot = %#v, want %#v", SlotOf(tc.value), tc.slot)
			}
			if tc.read != nil && !reflect.DeepEqual(tc.read(tc.value), tc.want) {
				t.Fatalf("value = %#v, want %#v", tc.read(tc.value), tc.want)
			}
		})
	}
}

func TestValueAccessorsCheckKinds(t *testing.T) {
	cases := []struct {
		name string
		call func()
		want string
	}{
		{"integer", func() { Float(1).Int() }, "got float64, expected int"},
		{"integer width", func() { Int(1).Uint64() }, "got int, expected uint64"},
		{"float", func() { Int(1).Float() }, "got int, expected float64"},
		{"slice", func() { Strings([]string{"ixgo"}).Bytes() }, "got []string, expected []byte"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				recovered := recover()
				if recovered == nil || !strings.Contains(fmt.Sprint(recovered), tc.want) {
					t.Fatalf("panic = %v, want text containing %q", recovered, tc.want)
				}
			}()
			tc.call()
		})
	}
}

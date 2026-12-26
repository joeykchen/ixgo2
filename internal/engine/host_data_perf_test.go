package engine

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func BenchmarkNativeValuesSingleBorrow(b *testing.B) {
	typ := &DynamicType{Kind: Integer}
	goType := reflect.TypeFor[int]()
	b.ReportAllocs()
	for b.Loop() {
		cell := vm.Integer(7)
		n := nativeValues{}
		ptr, err := n.pointerWith(&cell, nativeRef{typ: typ}, goType)
		if err != nil || ptr.Elem().Int() != 7 || n.get(&cell) == nil {
			b.Fatal(err, ptr)
		}
	}
}

func BenchmarkNativeValuesTwoBorrows(b *testing.B) {
	typ := &DynamicType{Kind: Integer}
	goType := reflect.TypeFor[int]()
	b.ReportAllocs()
	for b.Loop() {
		first, second := vm.Integer(7), vm.Integer(9)
		n := nativeValues{}
		for _, cell := range []*Slot{&first, &second} {
			if _, err := n.pointerWith(cell, nativeRef{typ: typ}, goType); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// Exercise the stack buffer, its first overflow and a longer argument list.
func BenchmarkWithNativeArgsBorrow(b *testing.B) {
	args := []any{[]any{42, nil, "plain"}, nil, 42, nil, 42}
	for _, n := range []int{2, 3, 5} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			f := CallFrame{site: HostCallSite{ArgCount: 1}, regs: []Slot{{X: args[:n]}}}
			b.ReportAllocs()
			for b.Loop() {
				if err := f.WithNativeArgs(0, func([]any) error { return nil }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

package engine

import (
	"reflect"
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

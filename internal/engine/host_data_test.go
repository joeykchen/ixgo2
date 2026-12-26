package engine

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestNativeValuesInlineFirstReference(t *testing.T) {
	cell := vm.Integer(7)
	n := nativeValues{}
	ptr, err := n.pointerWith(&cell, nativeRef{typ: &DynamicType{Kind: Integer}}, reflect.TypeFor[int]())
	if err != nil {
		t.Fatal(err)
	}
	if n.rest != nil {
		t.Fatal("single borrow allocated overflow storage")
	}
	ref := n.get(&cell)
	if ref == nil || ref.ptr.Interface() != ptr.Interface() {
		t.Fatalf("inline reference lookup = %#v, want %v", ref, ptr.Interface())
	}
}

func TestNativeValuesAdditionalReferencesUseOverflowMap(t *testing.T) {
	first, second := vm.Integer(1), vm.Integer(2)
	n := nativeValues{}
	for _, cell := range []*Slot{&first, &second} {
		if _, err := n.pointerWith(cell, nativeRef{typ: &DynamicType{Kind: Integer}}, reflect.TypeFor[int]()); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.rest) != 1 {
		t.Fatalf("overflow after two borrows = %d, want 1", len(n.rest))
	}
	seen := 0
	for range n.all {
		seen++
	}
	if seen != 2 {
		t.Fatalf("all references = %d, want 2", seen)
	}
}

func TestNativeValuesInlineReferenceCommitsChanges(t *testing.T) {
	cell := vm.Integer(7)
	n := nativeValues{}
	ptr, err := n.pointerWith(&cell, nativeRef{typ: &DynamicType{Kind: Integer}}, reflect.TypeFor[int]())
	if err != nil {
		t.Fatal(err)
	}
	ptr.Elem().SetInt(11)
	n.commit()
	if cell.I != 11 {
		t.Fatalf("committed integer = %d, want 11", cell.I)
	}
}

func TestPlainNativeArguments(t *testing.T) {
	f := CallFrame{site: HostCallSite{ArgCount: 1}, regs: []Slot{{X: 42}}}
	if n := testing.AllocsPerRun(100, func() {
		err := f.WithNative(0, func(v any) error {
			if v != 42 {
				t.Fatal(v)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("scalar argument allocated %g objects", n)
	}
	for _, src := range [][]any{nil, {}, {42, nil, "script"}} {
		f.regs[0].X = src
		err := f.WithNativeArgs(0, func(args []any) error {
			if !reflect.DeepEqual(args, src) {
				t.Fatalf("got %#v, want %#v", args, src)
			}
			if len(args) != 0 {
				args[0] = "host"
			}
			return nil
		})
		if err != nil || len(src) != 0 && src[0] != 42 {
			t.Fatalf("source after call = %v, err = %v", src, err)
		}
	}
}

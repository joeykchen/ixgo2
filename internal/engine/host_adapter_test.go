package engine

import (
	"reflect"
	"testing"
)

type NamedCount int

func TestNamedScalarFrameAdapters(t *testing.T) {
	var got NamedCount
	setter := HostSetter[NamedCount](func(owner any, value NamedCount) { got = value })
	if adapted := Adapt(setter); adapted.Call == nil {
		t.Fatal("named setter was not adapted without reflection")
	}
	host, err := BindNative("setter", setter)
	if err != nil {
		t.Fatal(err)
	}
	host.Call([]Slot{{X: "owner"}, {I: 7}}, 0, 0, 1)
	if got != 7 {
		t.Fatalf("named setter = %d, want 7", got)
	}

	getter := HostGetter[NamedCount](func(any) NamedCount { return 9 })
	host, err = BindNative("getter", getter)
	if err != nil {
		t.Fatal(err)
	}
	regs := []Slot{{X: "owner"}, {}}
	host.Call(regs, 1, 0, 0)
	if regs[1].I != 9 {
		t.Fatalf("named getter register = %d, want 9", regs[1].I)
	}

	var sum NamedCount
	bound := BindCommand2(
		func(value any) string { return value.(string) },
		func(_ string, left NamedCount, right int) { sum = left + NamedCount(right) },
	)
	host, err = BindNative("two", bound)
	if err != nil {
		t.Fatal(err)
	}
	host.Call([]Slot{{X: "owner"}, {I: 3}, {I: 4}}, 0, 0, 0)
	if sum != 7 {
		t.Fatalf("two-argument setter = %d, want 7", sum)
	}
}

func TestNamedScalarAdaptersExposeBuiltinABI(t *testing.T) {
	setter := HostSetter[NamedCount](func(any, NamedCount) {})
	host, err := BindNative("setter", setter)
	if err != nil {
		t.Fatal(err)
	}
	wantSetter := reflect.TypeFor[func(any, int)]()
	if host.Native != wantSetter {
		t.Fatalf("setter ABI = %v, want %v", host.Native, wantSetter)
	}

	getter := HostGetter[NamedCount](func(any) NamedCount { return 0 })
	host, err = BindNative("getter", getter)
	if err != nil {
		t.Fatal(err)
	}
	wantGetter := reflect.TypeFor[func(any) int]()
	if host.Native != wantGetter {
		t.Fatalf("getter ABI = %v, want %v", host.Native, wantGetter)
	}

	bound := BindCommand2(
		func(any) string { return "" },
		func(string, NamedCount, NamedCount) {},
	)
	spec, ok := bound.(HostSpec)
	if !ok || reflect.TypeOf(spec.GoFunc) != reflect.TypeFor[func(any, int, int)]() {
		t.Fatalf("two-argument ABI = %T, want func(any, int, int)", spec.GoFunc)
	}
}

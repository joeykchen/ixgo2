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

	bound = BindCommand3(
		func(value any) string { return value.(string) },
		func(_ string, a, b, c NamedCount) { sum = a + b + c },
	)
	host, err = BindNative("three", bound)
	if err != nil {
		t.Fatal(err)
	}
	host.Call([]Slot{{X: "owner"}, {I: 1}, {I: 2}, {I: 3}}, 0, 0, 0)
	if sum != 6 {
		t.Fatalf("three-argument setter = %d, want 6", sum)
	}
}

func TestScalarQuery(t *testing.T) {
	type key int64
	type result string
	resolve := func(v any) string { return v.(string) }
	query := func(owner string, k key) result {
		if owner != "owner" || k != -23 {
			t.Fatalf("query(%q, %d)", owner, k)
		}
		return "found"
	}
	h, err := BindNative("lookup", BindQuery(resolve, query))
	if err != nil {
		t.Fatal(err)
	}
	if h.Native != reflect.TypeFor[func(any, int64) string]() || h.Call == nil || h.method == nil {
		t.Fatalf("unexpected query adapter: %+v", h)
	}
	// The result register can overlap either input.
	for _, dst := range []Reg{0, 2} {
		regs := []Slot{{X: "owner"}, {}, {I: -23}}
		h.Call(regs, dst, 0, 2)
		if regs[dst].Text() != "found" {
			t.Fatal("wrong result")
		}
	}
	for _, invalid := range []any{BindQuery(nil, query), BindQuery[string, key, result](resolve, nil)} {
		if _, err := BindNative("lookup", invalid); err == nil {
			t.Fatal("accepted incomplete query")
		}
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

	bound = BindCommand3(func(any) string { return "" }, func(string, NamedCount, NamedCount, NamedCount) {})
	spec, ok = bound.(HostSpec)
	if !ok || reflect.TypeOf(spec.GoFunc) != reflect.TypeFor[func(any, int, int, int)]() {
		t.Fatalf("three-argument ABI = %T, want func(any, int, int, int)", spec.GoFunc)
	}
}

func TestOpaqueCommandAdapters(t *testing.T) {
	type receiver struct{ calls []any }
	resolve := func(value any) *receiver { return value.(*receiver) }

	bound := BindCommandAny(resolve, func(r *receiver, value any) { r.calls = append(r.calls, value) })
	host, err := BindNative("one", bound)
	if err != nil {
		t.Fatal(err)
	}
	r := &receiver{}
	host.Call([]Slot{{X: r}, {X: "one"}}, 0, 0, 1)

	bound = BindCommandArgAny(resolve, func(r *receiver, n NamedCount, value any) {
		r.calls = append(r.calls, n, value)
	})
	if got := reflect.TypeOf(bound.(HostSpec).GoFunc); got != reflect.TypeFor[func(any, int, any)]() {
		t.Fatalf("mixed command ABI = %v", got)
	}
	host, err = BindNative("mixed", bound)
	if err != nil {
		t.Fatal(err)
	}
	host.Call([]Slot{{X: r}, {I: 7}, {X: "two"}}, 0, 0, 0)

	bound = BindCommandAnyArg(resolve, func(r *receiver, value any, n NamedCount) {
		r.calls = append(r.calls, value, n)
	})
	if got := reflect.TypeOf(bound.(HostSpec).GoFunc); got != reflect.TypeFor[func(any, any, int)]() {
		t.Fatalf("reversed command ABI = %v", got)
	}
	host, err = BindNative("mixed-reverse", bound)
	if err != nil {
		t.Fatal(err)
	}
	host.Call([]Slot{{X: r}, {X: "three"}, {I: 8}}, 0, 0, 0)

	bound = BindCommand2Any(resolve, func(r *receiver, left, right any) {
		r.calls = append(r.calls, left, right)
	})
	host, err = BindNative("two", bound)
	if err != nil {
		t.Fatal(err)
	}
	host.Call([]Slot{{X: r}, {X: "four"}, {X: "five"}}, 0, 0, 0)

	want := []any{"one", NamedCount(7), "two", "three", NamedCount(8), "four", "five"}
	if !reflect.DeepEqual(r.calls, want) {
		t.Fatalf("opaque adapter calls = %#v, want %#v", r.calls, want)
	}
}

package host_test

import (
	"strings"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func TestAggregateHostValues(t *testing.T) {
	a := [2]int{3, 4}
	v := x.ArrayValue(a[:])
	a[0] = 7
	if got := v.Interface().([2]int); got != [2]int{3, 4} {
		t.Fatal(got)
	}
	m := map[string]int{"x": 2}
	v = x.MapValue(m)
	snapshot := v.Interface().(map[string]int)
	x.MapFromValue[string, int](v)["x"]++
	if m["x"] != 3 || snapshot["x"] != 2 {
		t.Fatalf("live %v, snapshot %v", m, snapshot)
	}
	var empty map[string]int
	if x.MapFromValue[string, int](x.MapValue(empty)) != nil {
		t.Fatal("nil map changed")
	}
}

func TestHostContainerElements(t *testing.T) {
	values := []complex64{1 + 2i}
	slice, array := x.SliceValue(values), x.ArrayValue(values)
	values[0] = 3i
	if slice.Interface().([]complex64)[0] != 3i || array.Interface().([1]complex64)[0] != 1+2i {
		t.Fatal("expected a live slice and a copied array")
	}
	m := map[bool]any{true: 1}
	x.MapFromValue[bool, any](x.MapValue(m))[true] = "changed"
	if m[true] != "changed" || x.SliceValue[any](nil).Interface().([]any) != nil {
		t.Fatal("lost shared or nil container")
	}

	type named int
	for name, invalid := range map[string]func(){
		"named slice":    func() { x.SliceValue[named](nil) },
		"named array":    func() { x.ArrayValue[named](nil) },
		"non-shared map": func() { x.MapValue(map[int]uint16{}) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if msg, _ := recover().(string); !strings.HasPrefix(msg, "ixgo2: ") {
					t.Fatalf("expected host type rejection, got %q", msg)
				}
			}()
			invalid()
		})
	}
}

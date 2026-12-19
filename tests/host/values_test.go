package host_test

import (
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

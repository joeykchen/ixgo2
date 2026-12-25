package snapshot

import (
	"errors"
	"math"
	"testing"
)

func TestMutableResults(t *testing.T) {
	buf := []int{0}
	r := Run(func(n int) []int { buf[0] = n; return buf })
	if !r.Matches([]int{0}, []int{1}, []int{5}, []int{2}) {
		t.Fatal(r)
	}
}

func TestResultIdentity(t *testing.T) {
	for _, pair := range [][2]any{
		{nil, []int(nil)}, {[]int(nil), []int{}}, {map[string]int(nil), map[string]int{}},
		{math.Copysign(0, -1), 0.0}, {math.Float64frombits(0x7ff8000000000001), math.Float64frombits(0x7ff8000000000002)},
		{float32(0), 0.0}, {errors.New("x"), "x"},
	} {
		var r Results
		if err := r.Add(pair[0]); err != nil || !r.Matches(pair[0]) || r.Matches(pair[1]) {
			t.Fatalf("%#v: %v", pair, err)
		}
	}
	var r Results
	if r.Add(make(chan int)) == nil || len(r.Values) != 0 {
		t.Fatal(r)
	}
}

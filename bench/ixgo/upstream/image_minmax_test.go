//go:build instruction

package upstream

import (
	"math"
	"reflect"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedMinMax(t *testing.T) {
	t.Run("TestBytecodeMinMaxRuntimeTypes", func(t *testing.T) {
		replayLoadedSource(t, "instruction_test.go", "TestBytecodeMinMaxRuntimeTypes", checkMinMaxTypes)
	})
	t.Run("TestBytecodeMinMaxFloatEdges", func(t *testing.T) {
		replayLoadedSource(t, "instruction_test.go", "TestBytecodeMinMaxFloatEdges", checkMinMaxEdges)
	})
}

func checkMinMaxTypes(pair instructionPair) {
	for _, tc := range []struct {
		name string
		a, b x.Value
		want any
	}{
		{"Signed", x.Int(1), x.Int(7), 8},
		{"Unsigned", x.Uint(1), x.Uint(7), uint(8)},
		{"Float32", x.Float32(1), x.Float32(7), float32(8)},
		{"Float64", x.Float(1), x.Float(7), float64(8)},
		{"Text", x.String("a"), x.String("z"), "za"},
	} {
		for range 2 {
			got := pair.call(tc.name, tc.a, tc.b).Interface()
			ref := pair.run(tc.name, tc.a.Interface(), tc.b.Interface())
			if got != ref || got != tc.want {
				pair.t.Fatal(tc.name, got, ref)
			}
			tc.a, tc.b = tc.b, tc.a
		}
	}
}

func checkMinMaxEdges(pair instructionPair) {
	for _, args := range [][2]float64{{7, 1}, {1, 7}, {math.NaN(), 1}, {1, math.NaN()}, {0, math.Copysign(0, -1)}, {math.Copysign(0, -1), 0}} {
		check := func(name string, a, b x.Value) {
			got := reflect.ValueOf(pair.call(name, a, b).Interface()).Float()
			ref := reflect.ValueOf(pair.run(name, a.Interface(), b.Interface())).Float()
			if math.Float64bits(got) != math.Float64bits(ref) && !(math.IsNaN(ref) && math.IsNaN(got)) {
				pair.t.Fatal(name, args, got, ref)
			}
		}
		for _, op := range []string{"Max", "Min"} {
			check(op, x.Float(args[0]), x.Float(args[1]))
			check(op+"32", x.Float32(float32(args[0])), x.Float32(float32(args[1])))
		}
	}
}

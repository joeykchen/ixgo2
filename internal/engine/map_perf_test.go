package engine

import (
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func BenchmarkNumericRecordEqual(b *testing.B) {
	fields := []KeyField{{Kind: Integer}, {Kind: Integer}, {Kind: Integer}, {Kind: Integer}}
	equal := Kind(Structure).bindEqual(fields)
	left := Slot{X: storageFields(1, 2, 3, 4)}
	right := Slot{X: storageFields(1, 2, 3, 4)}
	b.ReportAllocs()
	for b.Loop() {
		if !equal(&left, &right) {
			b.Fatal("records differ")
		}
	}
}

func storageFields(values ...int) Fields {
	out := make(Fields, len(values))
	for i, value := range values {
		out[i] = vm.Integer(value)
	}
	return out
}

func TestNumericRecordEqualPlans(t *testing.T) {
	for _, tc := range []struct {
		name        string
		kind        Kind
		left, right Fields
		want        bool
	}{
		{"integer", Integer, storageFields(1, 2, 3, 4), storageFields(1, 2, 3, 4), true},
		{"float", Floating, storageFloatFields(1, 2, 3, 4), storageFloatFields(1, 2, 3, 4), true},
		{"different", Integer, storageFields(1, 2, 3, 4), storageFields(1, 2, 0, 4), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			right := tc.right
			fields := make([]KeyField, len(tc.left))
			for i := range fields {
				fields[i].Kind = tc.kind
			}
			equal := Kind(Structure).bindEqual(fields)
			got := equal(&Slot{X: tc.left}, &Slot{X: right})
			if got != tc.want {
				t.Fatalf("equal = %t, want %t", got, tc.want)
			}
		})
	}
}

func storageFloatFields(values ...float64) Fields {
	out := make(Fields, len(values))
	for i, value := range values {
		out[i] = vm.Number(value)
	}
	return out
}

func TestNumericRecordEqualFallback(t *testing.T) {
	fields := make([]KeyField, 5)
	for i := range fields {
		fields[i].Kind = Integer
	}
	equal := Kind(Structure).bindEqual(fields)
	left := storageFields(1, 2, 3, 4, 5)
	right := storageFields(1, 2, 3, 4, 5)
	if !equal(&Slot{X: left}, &Slot{X: right}) {
		t.Fatal("generic numeric record plan rejected equal records")
	}
	right[4] = vm.Integer(0)
	if equal(&Slot{X: left}, &Slot{X: right}) {
		t.Fatal("generic numeric record plan accepted unequal records")
	}
}

func TestBoundArrayFieldEquality(t *testing.T) {
	equal := Kind(Structure).bindEqual([]KeyField{{Kind: ArrayOf(Floating, 3)}})
	data := []float64{0, 1, 2}
	left := Slot{X: Fields{storage.View(storage.OwnArray(data))}}
	right := Slot{X: Fields{{X: []float64{0, 1, 2}}}}
	for _, x := range []float64{0, 3, math.NaN(), math.Copysign(0, -1)} {
		data[0] = x
		if equal(&left, &right) != (x == 0) {
			t.Fatalf("comparison ignored updated array element %v", x)
		}
	}
}

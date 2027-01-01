package engine

import (
	"math"
	"slices"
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

func TestScalarRecordEqualPlans(t *testing.T) {
	fields := []KeyField{
		{Kind: Integer},
		{Kind: Floating},
		{Kind: Boolean},
		{Kind: Text},
		{Kind: Complex128Kind},
		{Kind: Void},
	}
	left := Fields{vm.Integer(1), vm.Number(2.5), vm.Boolean(true), vm.Str("x"), vm.Complex(complex(3, 4)), vm.Integer(9)}
	right := Fields{vm.Integer(1), vm.Number(2.5), vm.Boolean(true), vm.Str("x"), vm.Complex(complex(3, 4)), vm.Integer(0)}
	equal := Kind(Structure).bindEqual(fields)
	if !equal(&Slot{X: left}, &Slot{X: right}) {
		t.Fatal("mixed scalar record plan rejected equal records")
	}
	for i, change := range []func(Fields){
		func(r Fields) { r[0].I++ },
		func(r Fields) { r[1].PutFloat(r[1].Float() + 1) },
		func(r Fields) { r[2].PutBool(false) },
		func(r Fields) { r[3].PutText("y") },
		func(r Fields) { r[4] = vm.Complex(complex(3, 5)) },
	} {
		changed := append(Fields(nil), right...)
		change(changed)
		if equal(&Slot{X: left}, &Slot{X: changed}) {
			t.Fatalf("mixed scalar field %d was ignored", i)
		}
	}
}

func TestScalarRecordEqualLiveFields(t *testing.T) {
	leftValue, rightValue := storage.Scalar[int]{3}, storage.Scalar[int]{3}
	fields := []KeyField{{Kind: Integer}, {Kind: Text}}
	equal := Kind(Structure).bindEqual(fields)
	left := Slot{X: Fields{storage.View(&leftValue), vm.Str("x")}}
	right := Slot{X: Fields{storage.View(&rightValue), vm.Str("x")}}
	if !equal(&left, &right) {
		t.Fatal("equal live scalar fields were rejected")
	}
	rightValue[0] = 4
	if equal(&left, &right) {
		t.Fatal("changed live scalar field was ignored")
	}
}

func TestRecordKeyLiveFields(t *testing.T) {
	word := &storage.Scalar[int]{1}
	row := Slot{X: Fields{{I: 7}, {X: []int{}}, storage.View(word), {X: []int{}}}}
	fields := make([]KeyField, 4)
	if got := Structure.BindKey(fields)(row); got != nil {
		t.Fatalf("all-blank key = %v", got)
	}
	fields[2].Kind = Integer
	single := Structure.BindKey(fields)
	fields[0].Kind, fields[3].Kind = Integer, AnyKind
	multi := Structure.BindKey(fields)
	m := map[any]bool{single(row): true}
	before := multi(row)
	word[0]++
	// The first difference must short-circuit before the uncomparable slice.
	if m[single(row)] || multi(row) == before {
		t.Fatal("record key ignored a live field after a blank")
	}
}

func TestScalarRecordEqualFloatSemantics(t *testing.T) {
	fields := []KeyField{{Kind: Integer}, {Kind: Floating}, {Kind: Text}}
	equal := Kind(Structure).bindEqual(fields)
	left := Slot{X: Fields{vm.Integer(1), vm.Number(math.Copysign(0, -1)), vm.Str("x")}}
	right := Slot{X: Fields{vm.Integer(1), vm.Number(0), vm.Str("x")}}
	if !equal(&left, &right) {
		t.Fatal("signed zero records were not equal")
	}
	right.X.(Fields)[1] = vm.Number(math.NaN())
	if equal(&left, &right) {
		t.Fatal("NaN records were equal")
	}
}

func TestScalarRecordEqualArraysUseMixedPlan(t *testing.T) {
	fields := []KeyField{{Kind: Integer}, {Kind: Text}}
	equal := ArrayOf(Structure, 2).bindEqual(fields)
	left := Slot{X: []Slot{
		{X: Fields{vm.Integer(1), vm.Str("a")}},
		{X: Fields{vm.Integer(2), vm.Str("b")}},
	}}
	right := Slot{X: []Slot{
		{X: Fields{vm.Integer(1), vm.Str("a")}},
		{X: Fields{vm.Integer(2), vm.Str("b")}},
	}}
	if !equal(&left, &right) {
		t.Fatal("equal mixed scalar array was rejected")
	}
	right.X.([]Slot)[1].X.(Fields)[1].PutText("c")
	if equal(&left, &right) {
		t.Fatal("changed mixed scalar array field was ignored")
	}
}

func TestBoundArrayFieldEquality(t *testing.T) {
	equal := Kind(Structure).bindEqual([]KeyField{{Kind: ArrayOf(Floating, 3)}})
	data := []float64{0, 1, 2}
	left := Slot{X: Fields{storage.View(storedArray(data).Own(data))}}
	right := Slot{X: Fields{{X: []float64{0, 1, 2}}}}
	for _, x := range []float64{0, 3, math.NaN(), math.Copysign(0, -1)} {
		data[0] = x
		if equal(&left, &right) != (x == 0) {
			t.Fatalf("comparison ignored updated array element %v", x)
		}
	}
}

func BenchmarkNumericRecordArrays(b *testing.B) {
	for _, tc := range []struct {
		name        string
		rows, width int
		kind        Kind
	}{
		{"float", 31, 2, Floating},
		{"word", 23, 3, Integer},
		{"wide", 7, 9, Float32Kind},
	} {
		b.Run(tc.name, func(b *testing.B) {
			fields := slices.Repeat([]KeyField{{Kind: tc.kind}}, tc.width)
			equal := ArrayOf(Structure, int64(tc.rows)).bindEqual(fields)
			zero := slices.Repeat([]Slot{{X: make(Fields, tc.width)}}, tc.rows)
			left, right := Slot{X: zero}, Slot{X: zero}
			a := storage.BorrowRecords(&left).([]Slot)
			c := storage.BorrowRecords(&right).([]Slot)
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				j := i % tc.rows
				v := vm.Integer(i)
				if tc.kind.IsFloat() {
					v = vm.Number(float64(i))
				}
				x, y := &a[j].X.(Fields)[0], &c[j].X.(Fields)[0]
				*x = v
				*y = v
				if !equal(&left, &right) {
					b.Fatal("updated records differ")
				}
			}
		})
	}
}

func BenchmarkMixedScalarRecordEqual(b *testing.B) {
	fields := []KeyField{{Kind: Integer}, {Kind: Floating}, {Kind: Boolean}, {Kind: Text}, {Kind: Complex128Kind}}
	equal := Kind(Structure).bindEqual(fields)
	left := Slot{X: Fields{vm.Integer(1), vm.Number(2.5), vm.Boolean(true), vm.Str("x"), vm.Complex(complex(3, 4))}}
	right := Slot{X: Fields{vm.Integer(1), vm.Number(2.5), vm.Boolean(true), vm.Str("x"), vm.Complex(complex(3, 4))}}
	b.ReportAllocs()
	for b.Loop() {
		if !equal(&left, &right) {
			b.Fatal("mixed records differ")
		}
	}
}

func TestNumericRecordArrays(t *testing.T) {
	for _, width := range []int{1, 2, 3, 4, 5, 9} {
		fields := slices.Repeat([]KeyField{{Kind: Floating}}, width)
		fields[0].Kind = Float32Kind
		equal := ArrayOf(Structure, 3).bindEqual(fields)
		left := Slot{X: slices.Repeat([]Slot{{X: make(Fields, width)}}, 3)}
		right := left
		rows := storage.BorrowRecords(&left).([]Slot)
		for i := range rows {
			for j := range width {
				field := &rows[i].X.(Fields)[j]
				for _, v := range []float64{math.Copysign(0, -1), 1, math.NaN(), 0} {
					*field = vm.Number(v)
					if equal(&left, &right) != (v == 0) || equal(&left, &left) != (v == v) {
						t.Fatalf("width %d [%d].%d: %v", width, i, j, v)
					}
				}
			}
		}
	}
}

func recordArrayPointer(rows []Slot) *Slot {
	r := []Slot{{X: rows}}
	storedArray(rows).ConvertRecords(0, 0, len(rows), true)(r)
	return r[0].X.(*Slot)
}

func TestNumericRecordArrayCells(t *testing.T) {
	word := &storage.Scalar[int]{1}
	x := Fields{storage.View(word), {I: 3}}
	y := Fields{{I: 1}, {I: 3}}
	left := Slot{X: []Slot{{X: x}}}
	right := recordArrayPointer([]Slot{{X: y}})
	fields := []KeyField{{Kind: Integer}, {Kind: Int8Kind}}
	equal := ArrayOf(Structure, 1).bindEqual(fields)
	if !equal(&left, right) {
		t.Fatal("did not read live integer field")
	}
	word[0]++
	if equal(&left, right) {
		t.Fatal("missed cell mutation")
	}
	fields[0].Kind = Void
	if !ArrayOf(Structure, 1).bindEqual(fields)(&left, right) {
		t.Fatal("compared blank field")
	}
}

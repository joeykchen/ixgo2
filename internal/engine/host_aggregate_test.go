package engine

import (
	"reflect"
	"testing"
)

func TestDataViewStructBoundary(t *testing.T) {
	typ := reflect.TypeFor[struct{ N int }]()
	row := &DynamicType{
		Kind: Structure,
		ReflectInfo: &ReflectInfo{
			View:   typ,
			Fields: []*DynamicType{{Kind: Integer}},
		},
	}
	if _, err := (&DataView{}).value(row, Slot{X: "invalid"}, typ); err == nil {
		t.Fatal("invalid structure storage was accepted")
	}
}

func TestDataViewSequenceBoundary(t *testing.T) {
	seq := &DynamicType{Kind: recordSlice, ReflectInfo: &ReflectInfo{Elem: &DynamicType{Kind: Integer}}}
	out := reflect.MakeSlice(reflect.TypeFor[[]int](), 0, 0)
	for _, x := range []any{nil, "invalid"} {
		if err := (&DataView{}).fillSequence(seq, Slot{X: x}, out); err == nil {
			t.Fatalf("invalid sequence storage %T was accepted", x)
		}
	}
}

func TestDataViewRecursiveLayout(t *testing.T) {
	typ := reflect.TypeFor[[][]int]()
	seq := &DynamicType{Kind: recordSlice, ReflectInfo: &ReflectInfo{View: typ}}
	var d DataView
	seq.Elem = seq
	if _, err := d.Layout(seq); err == nil {
		t.Fatal("recursive sequence layout was accepted")
	}
	seq.Elem = &DynamicType{Kind: Integers}
	if got, err := d.Layout(seq); err != nil || got != typ {
		t.Fatalf("layout after cycle = %v, %v", got, err)
	}
}

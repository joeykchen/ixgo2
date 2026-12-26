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
	if err := (&DataView{}).fillSequence(seq, Slot{X: "invalid"}, out); err == nil {
		t.Fatal("invalid sequence storage was accepted")
	}
}

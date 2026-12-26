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

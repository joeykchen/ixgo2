package image

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestRecycleLoad(t *testing.T) {
	img := &Program{Target: "one", Functions: []engine.FunctionImage{{Name: "first"}, {Name: "last"}}}
	records := img.Functions
	if !img.resetForLoad() || img.Target != "" || len(img.Functions) != 0 || cap(img.Functions) != 2 {
		t.Fatal("loader kept image data")
	}
	for i := range records {
		if !reflect.ValueOf(records[i]).IsZero() {
			t.Fatalf("record %d still holds image data", i)
		}
	}
	img.Functions = make([]engine.FunctionImage, 0, maxCachedFunctions+1)
	if img.resetForLoad() {
		t.Fatal("retained oversized table")
	}
}

package image

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestRecycleLoad(t *testing.T) {
	img := &Program{Target: "one", Functions: []engine.FunctionImage{{Name: "first"}, {Name: "last"}}}
	records := img.Functions
	img.resetForLoad()
	if img.Target != "" || len(img.Functions) != 0 || cap(img.Functions) != 2 || !reflect.DeepEqual([]engine.FunctionImage(records), make([]engine.FunctionImage, 2)) {
		t.Fatal("loader kept image data")
	}
}

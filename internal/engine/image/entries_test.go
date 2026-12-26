package image

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestFunctionIndexRejectsInvalidOptionalFunction(t *testing.T) {
	x := functionIndex{
		ids:      make(map[engine.Reg]engine.Reg),
		original: []*engine.Function{{}},
	}
	for _, id := range []int{-1, 2} {
		got := id
		if err := x.optional(&got, "test"); err == nil {
			t.Fatalf("optional function %d was accepted", id)
		}
	}
}

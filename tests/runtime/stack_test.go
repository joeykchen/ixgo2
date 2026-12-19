package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestStackSnapshot(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
        func stop(){pause()}
        func run(){defer stop()}`, x.Bindings{"pause": x.Yield{}}))
	f := ixgotest.Bind(t, i, "run")
	i.SetDebug(func(info x.DebugInfo) {
		stack := f.Stack()
		if len(stack) == 0 || stack[0] != info {
			t.Errorf("got %v, expected %v", stack, info)
		}
	})
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	saved := f.Stack()
	if len(saved) != 2 || saved[0].Function != "stop" || saved[1].Function != "run" {
		t.Fatal(saved)
	}
	if err := f.Cancel(); err != nil || len(f.Stack()) != 0 {
		t.Fatal(err, f.Stack())
	}
	saved[0].Function = "changed"
	if _, err := f.Call(); err != x.ErrYield || f.Stack()[0].Function != "stop" {
		t.Fatal(err, f.Stack())
	}
	if _, err := f.Resume(); err != nil || len(f.Stack()) != 0 {
		t.Fatal(err, f.Stack())
	}
}

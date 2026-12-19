// Package frames exercises the same script on both register layouts.
package frames

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func Mixed(t testing.TB, f *engine.Func) *engine.Func {
	t.Helper()
	if engine.State(f).Words == nil {
		t.Fatalf("%s: expected a scalar frame", engine.State(f).Entry.Name)
	}
	entry := *engine.State(f).Entry
	entry.Scalar = false
	return engine.NewFunc(engine.State(f).Instance, &entry)
}

func Invoke(fn *engine.Func, budget int, args ...engine.Value) (engine.Value, int, error) {
	fn.Budget = budget
	v, err := fn.Call(args...)
	steps := 1
	for err == engine.ErrBudget && steps <= 256 {
		v, err = fn.Resume()
		steps++
	}
	return v, steps, err
}

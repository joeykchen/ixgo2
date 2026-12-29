package main

import (
	"syscall/js"
	"testing"
	"time"
)

// A JavaScript timer enters a script callback after main has returned.
// The second closure must see the updated receiver and deferred increment.
func TestTimerPulse(t *testing.T) {
	var handlers listeners
	p, err := handlers.compile()
	if err != nil {
		t.Fatal(err)
	}
	if code, err := p.RunMain(); err != nil || code != 0 {
		t.Fatalf("RunMain: exit %d, %v", code, err)
	}
	if len(handlers) != 2 {
		t.Fatalf("registered %d listeners", len(handlers))
	}
	result := make(chan int, 1)
	cb := js.FuncOf(func(_ js.Value, args []js.Value) any {
		result <- handlers[0](args[0].Int())
		return nil
	})
	defer cb.Release()
	timer := js.Global().Call("setTimeout", cb, 0, 1)
	defer js.Global().Call("clearTimeout", timer)
	select {
	case score := <-result:
		if total := handlers[1](1); score != 42 || total != 15 {
			t.Fatalf("timer pulse got %d, %d", score, total)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("JavaScript did not dispatch the pulse")
	}
}

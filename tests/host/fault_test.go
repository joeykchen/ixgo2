package host_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostValueFault(t *testing.T) {
	p := ixgotest.Compile(t, `func Value() func(){return fail}
func Run(fn func()){fn()}
func Safe(fn func())(v any){defer func(){v=recover()}();fn();return}
func Deferred(fn func()){defer fn()}`, x.Bindings{"fail": func() { panic("host failure") }})
	i := ixgotest.New(t, p)
	cb := ixgotest.Invoke(t, i, "Value")
	var events []x.PanicInfo
	i.SetPanic(func(e *x.PanicInfo) { events = append(events, *e) })
	for _, name := range []string{"Run", "Deferred"} {
		events = nil
		_, err := ixgotest.Bind(t, i, name).Call(cb)
		var fault *x.PanicError
		if !errors.As(err, &fault) || fault.Function != name || fault.Value != "host failure" || len(events) != 1 || !events[0].Unhandled || events[0].Function != name {
			t.Fatalf("%s: %v reports=%v", name, err, events)
		}
	}
	events = nil
	if v := ixgotest.Invoke(t, i, "Safe", cb).Interface(); v != "host failure" || len(events) != 0 {
		t.Fatal(v, events)
	}
}

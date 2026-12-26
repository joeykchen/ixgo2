package runtime_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func traceWrite(t *testing.T, prog *x.Program, budget int, args ...x.Value) (x.Value, []x.DebugInfo, error) {
	t.Helper()
	i := ixgotest.New(t, prog)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = budget
	var events []x.DebugInfo
	i.SetDebug(func(d x.DebugInfo) {
		if stack := f.Stack(); len(stack) == 0 || stack[0] != d {
			t.Fatalf("stack %v event %+v", stack, d)
		}
		events = append(events, d)
	})
	v, err := f.Call(args...)
	for errors.Is(err, x.ErrBudget) {
		v, err = f.Resume()
	}
	return v, events, err
}

func TestDebugAssignments(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		values       []any
	}{
		{"scalar", "func run()int{x:=40;x+=2;return x}", []any{40, 42, 42}},
		{"narrow", "func run()int8{x:=int8(127);x++;return x}", []any{int8(127), int8(-128), int8(-128)}},
		{"float", "func run()float64{x:=0.5;x*=3;return x}", []any{0.5, 1.5, 1.5}},
		{"text", `func run()string{x:="a";x+="b";return x}`, []any{"a", "ab", "ab"}},
		{"zero", `func run()bool{var x bool;x=true;return x}`, []any{false, true, true}},
		{"global", `var x int;func run()int{x=2;x*=3;return x}`, []any{2, 6, 6}},
		{"nested", `func run()int{return other()};func other()int{x:=8;x--;return x}`, []any{8, 7, 7}},
		{"cell", `func run()int{x:=11;f:=func(){x++};f();return x}`, []any{11, 12, 12}},
		{"loop-post", `func run()int{x:=0;n:=3;for ;x<n;x++{};return x}`, []any{0, 0, 1, 2, 3, 3}},
		{"loop-post-immediate", `func run()int{x:=0;for ;x<3;x++{continue};return x}`, []any{0, 0, 1, 2, 3, 3}},
		{"range-key", `func run()int{var x int;for x=range 2{};return x}`, []any{0, 0, 1, 1}},
		{"range-slice", `func run()int{var x int;for _,x=range []int{4,5}{};return x}`, []any{0, 4, 5, 5}},
		{"range-capture", `func run()int{
			var first func() int
			for _, x := range []int{3, 5} {
				if first == nil { first = func() int { return x } }
			}
			return first()
		}`, []any{3, 5, 3}},
		{"range-map", `var x int;func run()int{for _,x=range map[int]int{1:4}{};return x}`, []any{4, 4}},
		{"range-channel", `func run()int{var x int;c:=make(chan int,1);c<-4;close(c);for x=range c{};return x}`, []any{0, 4, 4}},
		{"range-func", `func iter(y func(int)bool){y(4)};func run()int{var x int;for x=range iter{};return x}`, []any{4, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.script, nil)
			for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
				for _, budget := range []int{1, 1000} {
					v, events, err := traceWrite(t, prog, budget)
					if tc.name == "scalar" && len(events) != 3 {
						t.Fatalf("unexpected instruction count %d", len(events))
					}
					var got []any
					for _, d := range events {
						if d.Name() != "x" {
							continue
						}
						obj, value, ok := compiler.AsVar(&d)
						if !ok || obj != compiler.Object(&d) || d.IsAddr || d.Register() < 0 || !d.Position.IsValid() {
							t.Fatal(d)
						}
						got = append(got, value)
					}
					if err != nil || !reflect.DeepEqual(got, tc.values) || v.Interface() != tc.values[len(tc.values)-1] {
						t.Fatalf("%d: %v %v values %v want %v", budget, v, err, got, tc.values)
					}
				}
			}
		})
	}
}

func TestDebugFailedAssignment(t *testing.T) {
	p := ixgotest.Compile(t, `func run(z int)int{
 x:=42
 x/=z-z
 return x
 }`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		_, events, err := traceWrite(t, prog, 1, x.Int(3))
		var values []any
		var attempted bool
		for _, d := range events {
			if v, val, ok := compiler.AsVar(&d); ok && v.Name() == "x" {
				values = append(values, val)
			}
			if d.Position.Line == 4 && d.Position.Column == 2 {
				attempted = true
			}
		}
		var fault *x.PanicError
		if !errors.As(err, &fault) || !attempted || !reflect.DeepEqual(values, []any{42}) {
			t.Fatal(err, values, attempted)
		}
	}
}

func TestIndexedAssignmentPanicPosition(t *testing.T) {
	p := ixgotest.Compile(t, `
		var a [1]int
		var s []int
		var nested [1][1]int
		var m map[int]int
		var i = 2
		var first int
		func array()    { a /*line :42:1*/[/*line :99:1*/i] = 1 }
		func parallel() { first, s /*line :42:1*/[/*line :99:1*/i] = 1, 2 }
		func compound() { s /*line :42:1*/[/*line :99:1*/i] += 1 }
		func unsigned() { a /*line :42:1*/[/*line :99:1*/uint64(i)]++ }
		func inner()    { nested /*line :42:1*/[/*line :99:1*/i][0] = 1 }
		func mapWrite() { m /*line :42:1*/[/*line :99:1*/i] = 1 }
		func address()  { _ = &s /*line :42:1*/[/*line :99:1*/i] }
	`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		for _, name := range []string{"array", "parallel", "compound", "unsigned", "inner", "mapWrite", "address"} {
			fault := callPanic(t, ixgotest.Bind(t, i, name))
			if fault.Position.Line != 42 {
				t.Errorf("%s: panic at %v, want opening bracket on line 42", name, fault.Position)
			}
		}
		if first, _ := i.Global("first"); first.Int() != 1 {
			t.Error("bounds check ran before the first assignment")
		}
	}
}

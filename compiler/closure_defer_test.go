package compiler

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

const deferredSrc = `package main
var total int
func add(n int) { defer func(){ total += n }() }
func sum(n int)int {total=0;for j:=0;j<n;j++{add(1)};return total}
func nested(n int)(out int) {
	for i:=0;i<n;i++ { x:=i;defer func(){out=out*10+x}();x++ }
	return
}
func hold()(out int){
	n:=1
	defer func(){out+=n}()
	defer func(){n=39}()
	defer func(){if recover()!=nil{out=3}}()
	panic(7)
}
func wide()int{a,b,c:=1,2,3; defer func(){total+=a+b+c}();c++;return a+b+c}
func param(x,y int){defer func(n int){total+=x+n}(y); y++}
func entry()int {total=0;wide();param(1,2);return nested(3)+hold()+total}
`

// Exercise the plan and its budget fallback in both source and relinked code.
// The deferred calls outlive loop variables and observe mutations in LIFO order.
func TestDeferredClosureFrames(t *testing.T) {
	p, err := Compile("defer.go", deferredSrc, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range engine.CodeOf(p).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	var trace leafTrace
	for _, prog := range programVariants(t, deferredSrc) {
		for _, name := range []string{"add", "nested", "hold", "wide", "param"} {
			fn := compiledFunc(prog, name)
			if !slices.ContainsFunc(fn.ExecutionCode(), func(in engine.Instruction) bool { return in.Op == engine.OpClosureCall }) {
				t.Fatalf("%s: no deferred closure plan", name)
			}
		}
		fast, slow := bindProgram(t, prog)("entry"), bindProgram(t, p)("entry")
		for budget := 1; budget <= 64; budget++ {
			a, b := trace.run(fast, budget), trace.run(slow, budget)
			if a.result != 373 || !reflect.DeepEqual(a, b) {
				t.Fatalf("budget %d: %+v, %+v", budget, a, b)
			}
		}
	}
}

func BenchmarkDeferredClosure(b *testing.B) {
	p, err := Compile("defer.go", deferredSrc, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"sum", "nested", "hold", "wide"} {
		b.Run(name, func(b *testing.B) {
			f := bindProgram(b, p)(name)
			var args []engine.Value
			switch name {
			case "sum":
				args = []engine.Value{engine.Int(1000)}
			case "nested":
				args = []engine.Value{engine.Int(8)}
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.Call(args...); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

package runtime_test

import (
	"fmt"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/runtime"
)

func ExampleProgram() {
	p, err := compiler.Compile("app.go", `package main
import "os"
func main() { os.Exit(7) }`, nil)
	if err != nil {
		panic(err)
	}
	i, err := p.Instantiate(runtime.InstanceConfig{})
	if err != nil {
		panic(err)
	}
	if err := i.RunInit(); err != nil {
		panic(err)
	}
	// RunMain reports os.Exit as a status code with no error.
	fmt.Println(i.RunMain())
	// Output: 7 <nil>
}

func ExampleFunc() {
	p, err := compiler.Compile("game.go", `package main
var score int
func Start(n int) { score = n }
func Step() int { frame(); score++; return score }`, runtime.Bindings{"frame": runtime.Yield{}})
	if err != nil {
		panic(err)
	}
	i, err := p.New()
	if err != nil {
		panic(err)
	}
	if _, err := i.CallOnce("Start", runtime.Int(41)); err != nil {
		panic(err)
	}
	step, err := i.Bind("Step")
	if err != nil {
		panic(err)
	}
	defer step.Release()
	defer step.Cancel() // Discard any suspension before releasing the handle.

	v, err := step.Call()
	for err == runtime.ErrYield {
		// An event loop would resume on the next frame.
		v, err = step.Resume()
	}
	if err != nil {
		panic(err)
	}
	fmt.Println(v.Int())
	// Output: 42
}

func ExampleCallFrame_BindCallback() {
	var work *runtime.Func
	p, err := compiler.Compile("worker.go", `package main
func install() {
    save(func(n int) int {
        sum := 0
        for i := 0; i < n; i++ { sum += i }
        return sum
    })
}`, runtime.Bindings{
		"save": runtime.HostFunc[func(func(int) int)](func(f runtime.CallFrame) {
			var err error
			work, err = f.BindCallback(0)
			if err != nil {
				panic(err)
			}
		}),
	})
	if err != nil {
		panic(err)
	}
	i, err := p.New()
	if err != nil {
		panic(err)
	}
	if _, err := i.CallOnce("install"); err != nil {
		panic(err)
	}
	defer work.Release()
	defer work.Cancel() // Also clean up if the loop exits early.
	work.Budget = 128

	// The queue stands in for a host event loop. Post one continuation
	// per budget stop so another event can run before the next slice.
	queue := make(chan func(), 2)
	queue <- func() { fmt.Println("input") }
	var handle func(runtime.Value, error)
	resume := func() { handle(work.Resume()) }
	handle = func(v runtime.Value, err error) {
		switch err {
		case runtime.ErrBudget:
			queue <- resume
		case nil:
			fmt.Println(v.Int())
		default:
			panic(err)
		}
	}
	handle(work.Call(runtime.Int(1000)))
	for len(queue) > 0 {
		event := <-queue
		event()
	}
	// Output:
	// input
	// 499500
}

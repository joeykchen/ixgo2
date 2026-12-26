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

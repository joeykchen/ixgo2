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
	code, err := i.RunMain()
	if err != nil {
		panic(err)
	}
	fmt.Println(code)
	// Output: 7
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
	defer step.Cancel()

	v, err := step.Call()
	if err == runtime.ErrYield {
		v, err = step.Resume()
	}
	if err != nil {
		panic(err)
	}
	fmt.Println(v.Int())
	// Output: 42
}

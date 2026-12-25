//go:build ignore

// One process per program so an unresponsive program cannot stall the suite.
// Build this file by name from corpus.py.
package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strconv"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	ix "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/common"
	"github.com/joeykchen/ixgo2/stdlib/extended"
	"github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

// Exit codes match the stages in corpus.py. Both init and main can exit,
// exhaust their instruction budget or block.
func check(err error, stage int) {
	if err == nil {
		return
	}
	if ex, ok := errors.AsType[*ix.ExitError](err); ok && ex.Code == 0 {
		os.Exit(0)
	}
	switch {
	case errors.Is(err, ix.ErrBudget):
		stage = 17
	case errors.Is(err, ix.ErrWouldBlock):
		stage = 18
	case errors.Is(err, context.DeadlineExceeded):
		stage = 19
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(stage)
}

func main() {
	name, profile, mode := os.Args[1], os.Args[2], os.Args[3]
	budget, err := strconv.Atoi(os.Args[4])
	check(err, 10)
	timeout, err := time.ParseDuration(os.Args[5])
	check(err, 10)
	src, err := os.ReadFile(name)
	check(err, 10)
	b := ix.PrintBindings(os.Stdout)
	if profile == "std" {
		maps.Copy(b, common.Bindings())
		maps.Copy(b, extended.Bindings())
		maps.Copy(b, jsonv1.Bindings())
	}
	p, err := compiler.Compile(name, string(src), b)
	check(err, 11)
	if mode == "image" {
		data, err := ix.MarshalBytecode(p)
		check(err, 12)
		p, err = (ix.LoadOptions{}).LoadBytecode(data, b)
		check(err, 13)
	}
	i, err := p.NewWithConfig(ix.InstanceConfig{InitBudget: budget})
	check(err, 14)
	main, err := i.Bind("main")
	check(err, 15)
	main.Budget = budget
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err = main.CallContext(ctx)
	check(err, 16)
}

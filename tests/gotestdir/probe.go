//go:build ixgo2_gotestdir

// One process per program so an unresponsive program cannot stall the suite.
// The -list mode verifies the corpus before corpus.py starts any cases.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	ix "github.com/joeykchen/ixgo2/runtime"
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
	if len(os.Args) == 2 && os.Args[1] == "-list" {
		cases, err := readCases(".")
		check(err, 10)
		check(json.NewEncoder(os.Stdout).Encode(cases), 10)
		return
	}
	name, profile, mode := os.Args[1], os.Args[2], os.Args[3]
	budget, err := strconv.Atoi(os.Args[4])
	check(err, 10)
	timeout, err := time.ParseDuration(os.Args[5])
	check(err, 10)
	src, err := os.ReadFile(name)
	check(err, 10)
	b := bindings(profile, os.Stdout)
	p, err := compiler.Compile(name, string(src), b)
	check(err, 11)
	if mode == "image" {
		data, err := ix.MarshalBytecode(p)
		check(err, 12)
		p, err = (ix.LoadOptions{}).LoadBytecode(data, b)
		check(err, 13)
	}
	i, err := p.NewWithConfig(ix.InstanceConfig{Budget: budget})
	check(err, 14)
	main, err := i.Bind("main")
	check(err, 15)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err = main.CallContext(ctx)
	check(err, 16)
}

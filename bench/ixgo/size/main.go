//go:build ignore

// The size script builds separate main packages by naming input files.
// Source, image writer and loader must never pull one another into the host.
package main

import (
	"os"

	"github.com/joeykchen/ixgo2/bench/workload"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func main() {
	data := must(os.ReadFile(os.Args[1]))
	if got := run(data, workload.N); got != workload.WantNumeric(workload.N) {
		panic("wrong Frame result")
	}
}

// Command workflow runs the embedded example or a directory of XGo scripts.
package main

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/joeykchen/ixgo2/examples/workflow/host"
)

//go:embed scripts
var scripts embed.FS

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	var dir fs.FS
	switch len(args) {
	case 0:
		var err error
		if dir, err = fs.Sub(scripts, "scripts"); err != nil {
			return err
		}
	case 1:
		dir = os.DirFS(args[0])
	default:
		return fmt.Errorf("usage: workflow [directory]")
	}
	files, err := host.ReadFiles(dir)
	if err != nil {
		return err
	}
	var writeErr error
	h := host.Host{
		Emit: func(n int) {
			if writeErr == nil {
				_, writeErr = fmt.Fprintln(out, n)
			}
		},
		Methods: map[string]func(int) int{"Triple": func(n int) int { return 3 * n }},
	}
	program, err := h.Compile(files)
	if err != nil {
		return err
	}
	if err := host.Run(program); err != nil {
		return err
	}
	return writeErr
}

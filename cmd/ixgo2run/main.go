// Command ixgo2run executes precompiled ixgo2 bytecode.
package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/joeykchen/ixgo2/cmd/internal/cli"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	_ "github.com/joeykchen/ixgo2/runtime/exactconst"
	_ "github.com/joeykchen/ixgo2/runtime/scriptreflect"
)

const usage = `usage: ixgo2run [run] [-budget n] [-func name] file.ixb [-- args...]
       ixgo2run version`

func main() {
	os.Exit(cli.Status(execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr), os.Stderr))
}

func execute(args []string, in io.Reader, out, diag io.Writer) error {
	if len(args) != 0 {
		switch args[0] {
		case "version":
			return cli.Version("ixgo2run", args[1:], out)
		case "run":
			args = args[1:]
		}
	}
	flags := cli.NewFlags("run", usage, diag)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Inputs) != 1 || filepath.Ext(flags.Inputs[0]) != ".ixb" {
		return errors.New(usage)
	}
	p, err := cli.LoadBytecode(flags.Inputs[0], ixgo2.PrintBindings(out))
	if err != nil {
		return err
	}
	return flags.Run(p, in, out)
}

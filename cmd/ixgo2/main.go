// Command ixgo2 compiles and runs Go and XGo programs and inspects bytecode.
package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/joeykchen/ixgo2/cmd/internal/cli"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/fsys"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func main() {
	os.Exit(cli.Status(run(os.Args[1:]), os.Stderr))
}

func run(args []string) error {
	return execute(args, os.Stdin, os.Stdout, os.Stderr)
}

const usage = `usage: ixgo2 [run] [flags] dir|file.txtar|file.ixb|sources... [-- args...]
       ixgo2 build [-xgo] [-modversion] [-goos os -goarch arch] [-tags list] [-o file.ixb] [-plan file.json] source...
       ` + dumpUsage + `
       ixgo2 repl [-xgo] [-budget n] [-e code]
       ixgo2 version
Sources are .go files or .xgo/.gop files from one package.
Run without arguments for the Go REPL. Type :help for commands.
Only load trusted .ixb files from the same VM version and target.`

func execute(args []string, in io.Reader, out, diag io.Writer) error {
	mode := "run"
	if len(args) == 0 {
		mode = "repl"
	} else {
		switch args[0] {
		case "dump":
			return dumpCommand(args[1:], out, diag)
		case "version":
			return cli.Version("ixgo2", args[1:], out)
		case "run", "build", "repl":
			mode, args = args[0], args[1:]
		}
	}
	flags := cli.NewFlags(mode, usage, diag)
	var output, plan, tags string
	var options compiler.Options
	var expression *string
	var useXGo bool
	flags.BoolVar(&useXGo, "xgo", false, "use XGo for directories, archives or interactive input")

	if mode != "repl" {
		flags.BoolVar(&options.UseModuleVersion, "modversion", false, "apply the go.mod language version to local packages")
		flags.StringVar(&options.Target.GOOS, "goos", "", "script target GOOS, paired with -goarch")
		flags.StringVar(&options.Target.GOARCH, "goarch", "", "script target GOARCH, paired with -goos")
		flags.StringVar(&tags, "tags", "", "comma-separated Go build tags for directories and .txtar files")
	}
	switch mode {
	case "build":
		flags.StringVar(&plan, "plan", "", "write the linked bytecode plan as JSON")
		flags.StringVar(&output, "o", "a.ixb", "bytecode output file (.ixb)")
	case "repl":
		flags.Func("e", "evaluate a single input", func(src string) error { expression = &src; return nil })
	}

	if err := flags.Parse(args); err != nil {
		return err
	}
	if mode == "repl" {
		if len(flags.Inputs) != 0 {
			return errors.New(usage)
		}
		shell := session{out: out, xgo: useXGo}
		return shell.run(in, diag, flags.Budget, expression)
	}
	if len(flags.Inputs) == 0 {
		return errors.New(usage)
	}
	if mode == "build" && filepath.Ext(output) != ".ixb" {
		return errors.New("-o requires a .ixb file")
	}
	options.BuildTags = sourcefs.Tags(tags)
	host := xgo.Host{Bindings: ixgo2.PrintBindings(out), Options: options}
	p, err := compileInputs(flags.Inputs, host, useXGo, output, plan)
	if err != nil {
		return err
	}
	if mode != "build" {
		return flags.Run(p, in, out)
	}
	data, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		return err
	}
	var linked *ixgo2.Program
	if plan != "" {
		linked, err = host.Options.LoadBytecode(data, host.Bindings)
		if err != nil {
			return err
		}
	}
	report, err := fsys.PlanOutput(plan, linked, "ixgo2")
	if err != nil {
		return err
	}
	return fsys.WriteOutputs(report, fsys.Output{Path: output, Data: data, Mode: 0600})
}

// Command ixgo2 compiles and runs Go and XGo programs and inspects bytecode.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/goplus/ixgo2/cmd/internal/cli"
	"github.com/goplus/ixgo2/compiler"
	ixgo2 "github.com/goplus/ixgo2/runtime"
	"github.com/goplus/ixgo2/xgo"
)

func main() {
	cli.Exit(run(os.Args[1:]))
}

func run(args []string) error {
	return execute(args, os.Stdin, os.Stdout, os.Stderr)
}

const usage = `usage: ixgo2 [run] [flags] dir|file.txtar|file.ixb|sources...
       ixgo2 build [-xgo] [-tags list] [-o file.ixb] [-plan file.json] source...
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
	var expression *string
	var useXGo bool
	flags.BoolVar(&useXGo, "xgo", false, "use XGo for directories, archives or interactive input")

	if mode != "repl" {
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
		if flags.NArg() != 0 {
			return errors.New(usage)
		}
		shell := session{out: out, xgo: useXGo}
		return shell.run(in, diag, flags.Budget, expression)
	}
	if flags.NArg() == 0 {
		return errors.New(usage)
	}
	if mode == "build" && filepath.Ext(output) != ".ixb" {
		return errors.New("-o requires a .ixb file")
	}
	host := xgo.Host{
		Bindings: ixgo2.PrintBindings(out),
		Options:  compiler.Options{BuildTags: strings.Fields(strings.ReplaceAll(tags, ",", " "))},
	}
	p, err := compileInputs(flags.Args(), host, useXGo, output, plan)
	if err != nil {
		return err
	}
	if mode != "build" {
		return flags.Run(p, out)
	}
	data, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		return err
	}
	if plan != "" {
		if err := checkOutput(plan, append(flags.Args(), output)...); err != nil {
			return err
		}
		linked, err := host.Options.LoadBytecode(data, host.Bindings)
		if err != nil {
			return err
		}
		snapshot, err := ixgo2.SnapshotPlan(linked, "ixgo2")
		if err != nil {
			return err
		}
		report, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if err := os.WriteFile(plan, report, 0600); err != nil {
			return err
		}
	}
	return os.WriteFile(output, data, 0600)
}

// Check both pending output names and aliases of existing inputs.
func checkOutput(path string, inputs ...string) error {
	dst, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	target, err := os.Stat(dst)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, input := range inputs {
		if input == "" {
			continue
		}
		src, err := filepath.Abs(input)
		if err != nil {
			return err
		}
		info, err := os.Stat(src)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if src == dst || os.SameFile(info, target) {
			return fmt.Errorf("output would overwrite %s", input)
		}
	}
	return nil
}

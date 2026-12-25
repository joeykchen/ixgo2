// Package cli shares bytecode loading and invocation between ixgo2 and ixgo2run.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"slices"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// flag.FlagSet has already printed this diagnostic and the usage text.
type flagError struct{ error }

func (e flagError) Unwrap() error { return e.error }

// Status converts one completed command to a process status. An explicit
// script exit carries no diagnostic, even when it occurred during init.
func Status(err error, diag io.Writer) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if script, ok := errors.AsType[*ixgo2.ExitError](err); ok {
		return script.Code
	}
	if _, printed := errors.AsType[flagError](err); !printed {
		fmt.Fprintln(diag, err)
	}
	return 1
}

func Version(name string, args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: %s version", name)
	}
	version := "(devel)"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}
	_, err := fmt.Fprintln(out, name, version, runtime.Version(), runtime.GOOS+"/"+runtime.GOARCH)
	return err
}

// Flags lets the source command add its own flags to the shared execution options.
type Flags struct {
	*flag.FlagSet
	Budget int
	Inputs []string
	argv   []string
	entry  string
	usage  string
}

func NewFlags(mode, usage string, diag io.Writer) *Flags {
	f := &Flags{
		FlagSet: flag.NewFlagSet(mode, flag.ContinueOnError),
		Budget:  ixgo2.DefaultBudget,
		entry:   "main",
		usage:   usage,
	}
	f.SetOutput(diag)
	f.Usage = func() {
		fmt.Fprintln(diag, usage)
		f.PrintDefaults()
	}
	if mode == "run" || mode == "repl" {
		f.IntVar(&f.Budget, "budget", f.Budget, "maximum bytecodes per invocation, including initializers")
	}
	if mode == "run" {
		f.StringVar(&f.entry, "func", f.entry, "entry function (no arguments)")
	}
	return f
}

func (f *Flags) Parse(args []string) error {
	if err := f.FlagSet.Parse(args); err != nil {
		return flagError{err}
	}
	if f.Budget < 1 {
		return errors.New("-budget must be positive")
	}
	f.Inputs = f.Args()
	if f.Name() == "run" && len(f.Inputs) > 0 {
		f.argv = []string{f.Inputs[0]}
		if n := slices.Index(f.Inputs, "--"); n >= 0 {
			f.argv = append(f.argv, f.Inputs[n+1:]...)
			f.Inputs = f.Inputs[:n]
		}
	}
	if f.entry == "" {
		return errors.New(f.usage)
	}
	return nil
}

func LoadBytecode(path string, bindings ixgo2.Bindings) (*ixgo2.Program, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return (ixgo2.LoadOptions{}).LoadBytecode(data, bindings)
}

func (f *Flags) Run(p *ixgo2.Program, in io.Reader, out io.Writer) error {
	instance, err := p.NewWithConfig(ixgo2.InstanceConfig{
		Budget: f.Budget, Args: f.argv,
		Stdin: in, Stdout: out, Stderr: f.Output(),
	})
	if err != nil {
		return err
	}
	fn, err := instance.Bind(f.entry)
	if err != nil {
		return err
	}
	v, err := fn.Call()
	if err != nil {
		fn.Cancel() // The CLI never hands a suspended call back to its caller.
		return err
	}
	if v.Type() != "void" {
		_, err = fmt.Fprintln(out, v.Interface())
	}
	return err
}

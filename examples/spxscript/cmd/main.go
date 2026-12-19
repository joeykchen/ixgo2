// Command spxscript runs a single SPX script without a graphics engine.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/joeykchen/ixgo2/examples/spxscript"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("spxscript", flag.ContinueOnError)
	event := flags.String("event", "onStart", "SPX event name")
	key := flags.String("key", "", "SPX key or message name")
	frames := flags.Int("frames", 1, "maximum SPX frames")
	budget := flags.Int("budget", ixgo2.DefaultBudget, "bytecodes per invocation or resume")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || *frames < 1 || *budget < 1 {
		return errors.New("usage: spxscript [flags] sprite.spx (frames and budget must be positive)")
	}
	name := flags.Arg(0)
	if filepath.Ext(name) != ".spx" {
		return errors.New("expected a .spx file")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	script, err := spxscript.Compile(name, string(data), ixgo2.Bindings{
		"say": func(s any, _ ...float64) { fmt.Println(s) },
	})
	if err != nil {
		return err
	}
	var names []string
	for _, e := range script.Events() {
		if e.Name == *event && e.Key == *key {
			names = append(names, e.Func)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("no handler for %s %q", *event, *key)
	}
	instance, err := script.New()
	if err != nil {
		return err
	}
	active := make([]*ixgo2.Func, 0, len(names))
	for _, name := range names {
		f, err := instance.Bind(name)
		if err != nil {
			return err
		}
		f.Budget = *budget
		active = append(active, f)
	}
	for frame := 0; frame < *frames && len(active) > 0; frame++ {
		pending := active[:0]
		for _, f := range active {
			if frame == 0 {
				_, err = f.Call()
			} else {
				_, err = f.Resume()
			}
			if errors.Is(err, ixgo2.ErrYield) {
				pending = append(pending, f)
				continue
			}
			if err != nil {
				return err
			}
		}
		active = pending
	}
	return nil
}

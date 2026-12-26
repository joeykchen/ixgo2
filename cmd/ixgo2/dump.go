package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joeykchen/ixgo2/cmd/internal/cli"
	"github.com/joeykchen/ixgo2/fsys"
	"github.com/joeykchen/ixgo2/internal/inspect"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

//go:embed dump.html
var dumpHTML string

const dumpUsage = "ixgo2 dump [-func name|#id] [-html] [-plan file.json] [-o file] file.ixb"

func dumpCommand(args []string, out, diag io.Writer) error {
	const synopsis = "usage: " + dumpUsage
	flags := cli.NewFlags("dump", synopsis, diag)
	match := flags.String("func", "", "filter by function name substring or exact #id")
	plan := flags.String("plan", "", "overlay a host plan snapshot for this image")
	html := flags.Bool("html", false, "write a self-contained viewer to file.ixb.html")
	output := flags.String("o", "", "output file (- for stdout)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	path := flags.Arg(0)
	if flags.NArg() != 1 || filepath.Ext(path) != ".ixb" {
		return errors.New(synopsis)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var overlay *ixgo2.PlanSnapshot
	if *plan != "" {
		overlay, err = readPlan(*plan)
		if err != nil {
			return err
		}
	}
	decoded, err := inspect.Read(data, *match, overlay)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	report := dumpReport{filepath.Base(path), decoded}
	var buf bytes.Buffer
	if *html {
		t, err := template.New("dump").Parse(dumpHTML)
		if err != nil {
			return err
		}
		if err := t.Execute(&buf, report); err != nil {
			return err
		}
		if *output == "" {
			*output = path + ".html"
		}
	} else {
		writeText(&buf, report, *match == "")
	}
	if *output == "" || *output == "-" {
		_, err := buf.WriteTo(out)
		return err
	}
	if err := fsys.CheckOutputs([]string{path, *plan}, *output); err != nil {
		return err
	}
	if err := os.WriteFile(*output, buf.Bytes(), 0600); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, *output)
	return err
}

type dumpReport struct {
	File string
	*inspect.Report
}

func writeText(w io.Writer, r dumpReport, full bool) {
	fmt.Fprintf(w, "%s  %s\n", r.File, r.Summary)
	if r.Host != "" {
		fmt.Fprintln(w, "Static plan for", r.Host)
	}
	if full {
		for _, group := range []struct {
			name  string
			lines []string
		}{
			{"Entry points", r.Entries}, {"Imports", r.Imports}, {"Files", r.Files},
		} {
			if len(group.lines) > 0 {
				fmt.Fprintf(w, "\n%s\n  %s\n", group.name, strings.Join(group.lines, "\n  "))
			}
		}
	}
	for _, f := range r.Functions {
		fmt.Fprintf(w, "\n#%d  %s  %s\n", f.ID, f.Name, f.Info)
		if p := f.Plan; p != nil {
			fmt.Fprintf(w, "  Frame=%s  FastPath=%s  EntryGuard=%s  Memoized=%t  DirectHosts=%d  HostChains=%d  GuardCalls=%d\n", p.Frame, cmp.Or(p.FastPath, "-"), cmp.Or(p.EntryGuard, "-"), p.Memoized, p.DirectHosts, p.HostChains, p.GuardCalls)
			if p.ReflectedHosts > 0 {
				fmt.Fprintf(w, "  ReflectedHosts=%d  %s\n", p.ReflectedHosts, p.ReflectedSites)
			}
			if p.SlotReason != "" {
				fmt.Fprintln(w, "  SlotReason", p.SlotReason)
			}
			if p.LeafReason != "" {
				fmt.Fprintln(w, "  LeafReason", p.LeafReason)
			}
		}
		fmt.Fprint(w, f.Code)
	}
}

func readPlan(path string) (*ixgo2.PlanSnapshot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var plan ixgo2.PlanSnapshot
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &plan, nil
}

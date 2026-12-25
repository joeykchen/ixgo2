package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"go/token"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/cmd/internal/cli"
	"github.com/joeykchen/ixgo2/fsys"
	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/vm"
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
	report, err := inspectImage(data, *match, *plan)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	report.File = filepath.Base(path)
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
		report.text(&buf, *match == "")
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
	File, Summary, Host     string
	Entries, Imports, Files []string
	Functions               []dumpFunction
}

type dumpFunction struct {
	ID               int
	Name, Info, Code string
	Targets          []int
	Plan             *ixgo2.FunctionPlan `json:",omitempty"`
}

func (r *dumpReport) text(w io.Writer, full bool) {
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

func readPlan(path string, data []byte, img *image.Program) (*ixgo2.PlanSnapshot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var plan ixgo2.PlanSnapshot
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if plan.ImageID != fmt.Sprintf("%x", data[:bytecode.HeaderSize]) {
		return nil, fmt.Errorf("%s: plan belongs to a different image", path)
	}
	if plan.Target != img.Target {
		return nil, fmt.Errorf("%s: plan target %q does not match image target %q", path, plan.Target, img.Target)
	}
	if plan.Host == "" || len(plan.Functions) != len(img.Functions) {
		return nil, fmt.Errorf("%s: incomplete plan", path)
	}
	for i, p := range plan.Functions {
		if p.Name != img.Functions[i].Qualified || (p.Frame != "word" && p.Frame != "slot") {
			return nil, fmt.Errorf("%s: invalid plan for function #%d", path, i)
		}
	}
	return &plan, nil
}

// Inspect the serialized program directly. Linking would require the same
// host bindings as the original application and would build execution plans.
func inspectImage(data []byte, match, planPath string) (*dumpReport, error) {
	var img image.Program
	files, err := image.Decode(data, &img)
	if err != nil {
		return nil, err
	}
	imports, err := img.Imports()
	if err != nil {
		return nil, err
	}
	r := &dumpReport{Imports: imports}
	var plan *ixgo2.PlanSnapshot
	if planPath != "" {
		plan, err = readPlan(planPath, data, &img)
		if err != nil {
			return nil, err
		}
		r.Host = plan.Host + " (" + plan.Target + ")"
	}
	files.Iterate(func(file *token.File) bool {
		r.Files = append(r.Files, file.Name())
		return true
	})
	for _, e := range img.Names {
		r.Entries = append(r.Entries, fmt.Sprintf("%s -> #%d", e.Key, e.Value))
	}
	for _, id := range img.Init {
		r.Entries = append(r.Entries, fmt.Sprintf("init -> #%d", id))
	}
	names := make([]string, len(img.Functions))
	total := 0
	for id := range img.Functions {
		f := &img.Functions[id]
		names[id] = cmp.Or(f.Qualified, f.Name)
		total += len(f.Code)
	}
	r.Summary = fmt.Sprintf("IXG%d  %d-bit  %s  %d bytes  %d functions  %d instructions  %d imports", bytecode.Version, strconv.IntSize, img.Target, len(data), len(names), total, len(imports))
	for id, name := range names {
		if strings.HasPrefix(match, "#") {
			if match != "#"+strconv.Itoa(id) {
				continue
			}
		} else if !strings.Contains(name, match) && !strings.Contains(img.Functions[id].Name, match) {
			continue
		}
		fn := dumpFunction{ID: id, Name: name}
		if plan != nil {
			fn.Plan = &plan.Functions[id]
		}
		if err := fn.disassemble(&img.Functions[id], files, names); err != nil {
			return nil, fmt.Errorf("function #%d %s: %w", id, name, err)
		}
		r.Functions = append(r.Functions, fn)
	}
	if match != "" && len(r.Functions) == 0 {
		return nil, fmt.Errorf("no function matches %q", match)
	}
	return r, nil
}

func (fn *dumpFunction) disassemble(f *engine.FunctionImage, files *token.FileSet, names []string) error {
	if len(f.Locations) != len(f.Code) {
		return errors.New("instruction and source location counts differ")
	}
	var b strings.Builder
	seen := map[int]bool{}
	fmt.Fprintln(&b, "   PC  Wire  Opcode                  D     A     B   Operand notes / source")
	for pc, in := range f.Code {
		op, name := engine.DescribeOpcode(in.Op)
		fmt.Fprintf(&b, "%5d  %4d  %-18s  %5d %5d %5d", pc, in.Op, name, in.D, in.A, in.B)
		switch {
		case engine.HasFunctionID(op):
			id := int(in.A)
			if id >= len(names) {
				return fmt.Errorf("pc %d: invalid function #%d", pc, id)
			}
			fmt.Fprintf(&b, "   -> #%d %s", id, names[id])
			if !seen[id] {
				seen[id] = true
				fn.Targets = append(fn.Targets, id)
			}
		case op == vm.Host:
			if int(in.A) >= len(f.Calls) {
				return fmt.Errorf("pc %d: invalid host call %d", pc, in.A)
			}
			fmt.Fprintf(&b, "   -> %s", f.Calls[in.A].Origin.Name)
		}
		if op.IsJump() {
			fmt.Fprintf(&b, "   -> pc %d", in.D)
		}
		if op == vm.IAddImm || op == vm.NextImm || vm.JumpIEqImm <= op && op <= vm.JumpIGeImm {
			fmt.Fprintf(&b, "   imm %d", vm.Immediate(in.B))
		}
		if pos := files.Position(f.Locations[pc]); pos.IsValid() {
			fmt.Fprintf(&b, "   %s", pos)
		}
		b.WriteByte('\n')
	}
	if len(f.Literals) > 0 {
		fmt.Fprintln(&b, "\nLiterals")
		for i := range f.Literals {
			x := &f.Literals[i]
			fmt.Fprintf(&b, "  r%d = %s\n", x.Index, literalText(x))
		}
	}
	fn.Code = b.String()
	fn.Info = fmt.Sprintf("%d instructions  %d slots  %v -> %v", len(f.Code), f.Size, f.Params, f.Results)
	if pos := files.Position(f.Entry); pos.IsValid() {
		fn.Info += "  " + pos.String()
	}
	return nil
}

func literalText(x *engine.ImageLiteral) string {
	v := x.Slot()
	if k, ok := x.BoxedKind(); ok && k.IsScalar() && !k.IsComplex() {
		return fmt.Sprintf("box %s(%#v)", k, engine.UnboxConstant(v, k))
	}
	switch v.Kind {
	case vm.IntKind:
		return strconv.Itoa(v.I)
	case vm.FloatKind:
		return strconv.FormatFloat(v.F, 'g', -1, 64)
	case vm.TextKind:
		return strconv.Quote(v.Text)
	case vm.BoolKind:
		return strconv.FormatBool(v.B)
	}
	switch {
	case x.Closure != 0:
		return fmt.Sprintf("closure #%d", x.Closure-1)
	case x.Method != nil:
		return "method " + x.Method.ID
	case x.Reentry != nil:
		return "callback " + x.Reentry.Origin.Name
	case x.Address != nil:
		return "address " + x.Address.Name
	case x.Direct != nil:
		return "function " + x.Direct.Origin.Name
	case x.Adapter != nil:
		return "adapter " + x.Adapter.Name
	case x.Factory != nil:
		return "factory " + x.Factory.Name
	case x.Dynamic != nil:
		return "type " + x.Dynamic.Name
	case x.Bound != 0:
		return fmt.Sprintf("type id %d", x.Bound)
	case x.Select != nil:
		return fmt.Sprintf("select (%d arms)", len(x.Select.Arms))
	case x.Record != nil:
		return fmt.Sprintf("record (%d entries)", len(x.Record))
	case x.Query != "":
		return "query " + x.Query
	case x.Error != "":
		return "error " + strconv.Quote(x.Error)
	}
	return "nil"
}

// Package inspect disassembles trusted bytecode without linking or running it.
package inspect

import (
	"cmp"
	"errors"
	"fmt"
	"go/token"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/vm"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type Report struct {
	File, Summary, Host     string
	Entries, Imports, Files []string
	Functions               []Function
}

type Function struct {
	ID               int
	Name, Info, Code string
	Targets          []int
	Plan             *ixgo2.FunctionPlan `json:",omitempty"`
}

func validatePlan(plan *ixgo2.PlanSnapshot, data []byte, img *image.Program) error {
	if plan.ImageID != fmt.Sprintf("%x", data[:bytecode.HeaderSize]) {
		return fmt.Errorf("plan belongs to a different image")
	}
	if plan.Target != img.Target {
		return fmt.Errorf("plan target %q does not match image target %q", plan.Target, img.Target)
	}
	if plan.Host == "" || len(plan.Functions) != len(img.Functions) {
		return fmt.Errorf("incomplete plan")
	}
	for i, p := range plan.Functions {
		if p.Name != img.Functions[i].Qualified || (p.Frame != "word" && p.Frame != "slot") {
			return fmt.Errorf("invalid plan for function #%d", i)
		}
	}
	return nil
}

// Read returns the functions matching a name fragment or exact #id.
// An empty filter includes every function. An optional host plan must
// describe the exact image, including functions outside the filter.
func Read(data []byte, match string, plan *ixgo2.PlanSnapshot) (*Report, error) {
	var img image.Program
	files, err := image.Decode(data, &img)
	if err != nil {
		return nil, err
	}
	imports, err := img.Imports()
	if err != nil {
		return nil, err
	}
	r := &Report{Imports: imports}
	if plan != nil {
		if err := validatePlan(plan, data, &img); err != nil {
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
		fn := Function{ID: id, Name: name}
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

func (fn *Function) disassemble(f *engine.FunctionImage, files *token.FileSet, names []string) error {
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

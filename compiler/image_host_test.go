package compiler

import (
	"go/types"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/runtime"
)

func TestImageCallbackLayout(t *testing.T) {
	h := engine.Bindings{"Visit": func(func()) {}, "Hold": engine.Await(func() <-chan struct{} { return nil })}
	p, err := Compile("cb.go", "package main;func Visit(func());func Hold()", h)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Visit")
	// A static adapter may replace a concrete function with the same
	// signature. A method callback also takes func() but needs a receiver.
	cb := engine.ImageCallback{Origin: f.Literals[0].Val.X.(*engine.CallbackHost).Origin}
	rebind := func(value any) error {
		_, err := f.LoadCallback(&cb, engine.Bindings{"Visit": value})
		return err
	}
	if err := rebind(engine.HostFunc[func(func())](func(engine.CallFrame) {})); err != nil {
		t.Fatal(err)
	}
	if err := rebind(engine.MethodCallback{Name: "Step", Invoke: func(func()) {}}); err == nil {
		t.Fatal("accepted method callback without receiver")
	}
	cb.Origin.Linked = true
	if err := rebind(h["Visit"]); err == nil {
		t.Fatal("accepted linked callback")
	}
	for _, bad := range []engine.Instruction{
		{Op: engine.OpHostCallback, A: 0, D: 3},
		{Op: engine.OpHostCallback, A: 1, D: 2},
		{Op: engine.OpHostCallback, A: 1, D: 3, B: 1},
	} {
		if f.ValidImageInstruction(0, bad) {
			t.Fatal("accepted", bad)
		}
	}
	if f.ValidImageInstruction(1, f.Code[0]) {
		t.Fatal("callback outside wrapper entry")
	}
	wait := compiledFunc(p, "Hold")
	if wait.ValidImageInstruction(1, wait.Code[0]) {
		t.Fatal("await outside wrapper entry")
	}
	plan := wait.CallPlans[0]
	if _, err := plan.Link(h); err != nil || !plan.Valid(1, 0) || plan.Valid(1, 1) {
		t.Fatal(err, plan)
	}
	for _, mutate := range []func(*engine.HostCallPlan){
		func(s *engine.HostCallPlan) { s.Origin.Linked = true },
		func(s *engine.HostCallPlan) { s.Origin.Private = true },
		func(s *engine.HostCallPlan) { s.Origin.External = false },
		func(s *engine.HostCallPlan) { s.X = 1 },
		func(s *engine.HostCallPlan) { s.Boxed = &engine.BoxedCallPlan{} },
	} {
		bad := plan
		mutate(&bad)
		if _, err := bad.Link(h); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestImageFactoryLayout(t *testing.T) {
	h := engine.Bindings{"Visit": func(func() any, []any) {}}
	p, err := Compile("cb.go", "package main;func Visit(func()any,[]any)", h)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Visit")
	for j := range f.Params {
		old := f.Params[j]
		f.Params[j] = f.Params[1-j]
		if f.ValidImageInstruction(0, f.Code[0]) {
			t.Fatalf("accepted invalid factory parameter %d", j)
		}
		f.Params[j] = old
	}
}

func TestImageCallbackResultLayout(t *testing.T) {
	h := engine.Bindings{"Pred": func(f func() bool) bool { return f() }}
	p, err := Compile("cb.go", "package main;func Pred(func()bool)bool", h)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Pred")
	f.Code[2].D = 0
	if f.ValidImageInstruction(0, f.Code[0]) {
		t.Fatal("accepted result in argument register")
	}
	f.Code[2].D = f.Code[0].A + 1
	f.Results[0] = engine.Integer
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Options{}).LoadBytecode(data, h); err == nil {
		t.Fatal("accepted wrong type for callback result")
	}
}

func TestImageFactoryValidation(t *testing.T) {
	type Table struct{ Run func(int) int }
	hosts := engine.Bindings{"Get": func() *Table { return nil }}
	p, err := Compile("table.go", `package p
    type Table struct {Run func(int)int}
    func Get()*Table`, hosts)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Get")
	literal := f.Literals[0]
	factory := literal.Val.X.(*engine.TableFactory)
	for _, edit := range []func(*engine.ImageFactory){
		func(v *engine.ImageFactory) { v.Fields = nil },
		func(v *engine.ImageFactory) { v.Table = "Other" },
		func(v *engine.ImageFactory) { v.Fields[0].Name = "Other" },
		func(v *engine.ImageFactory) { v.Fields[0].Tag = "invalid" },
		func(v *engine.ImageFactory) { v.Fields[0].Type = "Named" },
		func(v *engine.ImageFactory) { v.Fields[0].Signature = "func()" },
		func(v *engine.ImageFactory) { v.Fields[0].Function = f.ID },
		func(v *engine.ImageFactory) { v.Fields[0].Function = ^engine.Reg(0) },
	} {
		v := factory.SaveImage()
		edit(v)
		if _, err := v.Link(f, literal.Index, hosts); err == nil {
			t.Fatalf("accepted %+v", v)
		}
	}
	field := factory.Fields[0].Fn
	if !field.ValidImageInstruction(0, field.Code[0]) {
		t.Fatal("invalid original table call")
	}
	field.Captures = nil
	if field.ValidImageInstruction(0, field.Code[0]) {
		t.Fatal("accepted field call without a capture")
	}
	plan := engine.HostCallPlan{HostCall: engine.HostCall{Origin: engine.HostOrigin{Name: "Get"}, Table: true}}
	if _, err := plan.Link(hosts); err == nil {
		t.Fatal("accepted ambiguous host call")
	}
}

func TestImageMethodCallbackLayout(t *testing.T) {
	h := engine.Bindings{"Visit": engine.MethodCallback{Name: "Step", Invoke: func(func()) {}}}
	p, err := Compile("cb.go", "package main;func Visit(any)", h)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Visit")
	method := f.Literals[0].Val.X.(*engine.CallbackHost).Method
	for _, mutate := range []func(*engine.Function){
		func(v *engine.Function) { v.Name = "Other" },
		func(v *engine.Function) { v.Params = []engine.Kind{engine.Integer} },
		func(v *engine.Function) { v.Captures = nil },
		func(v *engine.Function) { v.Literals = nil },
		func(v *engine.Function) { v.Code = v.Code[:1] },
		func(v *engine.Function) { v.Code = append([]engine.Instruction(nil), v.Code...); v.Code[2].A++ },
	} {
		bad := *method
		mutate(&bad)
		f.Literals[0].Val.X.(*engine.CallbackHost).Method = &bad
		if f.ValidImageInstruction(0, f.Code[0]) {
			t.Fatal("accepted malformed method callback")
		}
	}
}

func TestImageRejectsInvalidQueries(t *testing.T) {
	p, err := Compile("query.go", `package main
 import "runtime"
 func Run() { var m runtime.MemStats; runtime.ReadMemStats(&m) }
 `, nil)
	if err != nil {
		t.Fatal(err)
	}
	var query *engine.Function
	for _, f := range engine.CodeOf(p).Funcs {
		if f.Name == engine.QueryFrameName("ReadMemStats") {
			query = f
			break
		}
	}
	if query == nil {
		t.Fatal("missing query")
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	var img image.Program
	files, err := bytecode.Unmarshal(data, &img)
	if err != nil {
		t.Fatal(err)
	}
	fn := &img.Functions[query.ID]
	if len(fn.Literals) != 1 || fn.Literals[0].Query != "runtime.ReadMemStats" {
		t.Fatal(fn.Literals)
	}
	check := func(valid bool) {
		t.Helper()
		wire, e := image.Encode(files, &img)
		if e != nil {
			t.Fatal(e)
		}
		got, err := runtime.LoadBytecode(wire)
		if valid {
			if got == nil || err != nil {
				t.Fatal(got, err)
			}
		} else if got != nil || err == nil || !strings.Contains(err.Error(), "invalid bytecode") {
			t.Fatal(got, err)
		}
	}
	check(true)
	for _, name := range []string{"runtime.NoSuchQuery", "runtime.GC", "reflect.ValueOf", ""} {
		fn.Literals[0].Query = name
		check(false)
	}
	fn.Literals[0].Query = "runtime.ReadMemStats"
	fn.Params[0] = engine.Integer
	check(false)
	fn.Params[0] = engine.PointerKind
	fn.Code[0].D = 0
	check(false)
	fn.Code[0].D = fn.Literals[0].Index
	fn.Literals = append(fn.Literals, fn.Literals[0])
	check(false)
	query.Literals[0].Val.X = engine.NativeQuery{}
	if wire, err := runtime.MarshalBytecode(p); wire != nil || err == nil {
		t.Fatal("empty query saved")
	}
}

// A runtime-only loader needs exactly the standard native functions and
// error identities. Importing the compiler must not add declaration markers.
func TestStandardBindings(t *testing.T) {
	for name, value := range engine.StandardBindings() {
		path := name[:strings.LastIndexByte(name, '.')]
		if _, ok := standard[path][name]; !ok {
			t.Errorf("missing compiler declaration for %s", name)
		}
		if _, ok := value.(engine.LibraryError); ok {
			continue
		}
		if _, err := engine.BindNative(name, value); err != nil {
			t.Errorf("non-runtime binding %s: %v", name, err)
		}
	}
}

func TestImageQueryIdentity(t *testing.T) {
	// Check the loader against the compiler's actual declarations, including
	// methods whose first register is the implicit Go receiver.
	declared := make(map[engine.NativeQuery]*types.Signature)
	for _, pkg := range standard {
		for _, binding := range pkg {
			if fn, ok := binding.(*libraryFunction); ok {
				declared[fn.run] = fn.sig
			}
		}
	}
	for _, methods := range queryInterfaces {
		for _, fn := range methods {
			declared[fn.run] = fn.sig
		}
	}
	for fn, run := range queryMethods {
		declared[run] = fn.Signature()
	}
	for _, s := range streamMethods {
		declared[s.Run] = streamSignature(s).Signature()
	}
	c := compiler{compilation: new(compilation)}
	for name, q := range engine.NativeQueries() {
		sig := declared[q.Run]
		if got, err := engine.QueryName(q.Run); err != nil || got != name || q.Sig == nil || !q.Run.Valid() || sig == nil {
			t.Fatalf("lost query %q", name)
		}
		f := &engine.Function{Name: engine.QueryFrameName(name[strings.LastIndexByte(name, '.')+1:])}
		f.Variadic = sig.Variadic()
		if recv := sig.Recv(); recv != nil {
			f.Params = append(f.Params, c.kind(recv.Type(), 0))
		}
		for p := range sig.Params().Variables() {
			f.Params = append(f.Params, c.kind(p.Type(), 0))
		}
		for r := range sig.Results().Variables() {
			f.Results = append(f.Results, c.kind(r.Type(), 0))
		}
		if got, err := f.QueryTarget(name); err != nil || got != q.Run || q.Selects != reflectAPI.selects[sig] {
			t.Errorf("query %s disagrees with %s: %v", name, sig, err)
		}
	}
	for fn := range queryMethods {
		name := fn.FullName()
		f := &engine.Function{Name: engine.QueryFrameName(fn.Name())}
		if got, err := f.QueryTarget(name); got.Valid() || err == nil {
			t.Errorf("missing receiver accepted for %s", name)
		}
	}
}

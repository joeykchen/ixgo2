package compiler

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	"github.com/joeykchen/ixgo2/runtime"
)

// A dependency can box a function before the root package has been checked.
// Reading a signature needs the same types as a call, but no executable bridge.
func TestImageReflectSignatures(t *testing.T) {
	const dep = `package lib
func first(n int, tail ...int)int{return n}
func Box()any{return first}
type F func() int
func FactoryType()any{return (func() F)(nil)}
func Slice()any{return []F{}}
func Next()any{return func() int{return 42}}`
	const src = `package main
import "lib"
import "reflect"
func run()int{`
	const inspect = `
	t:=reflect.TypeOf(lib.Box())
	if t.NumIn()!=2 || t.NumOut()!=1 || t.In(0)!=t.Out(0) || !t.IsVariadic(){return -1}
	if t.ConvertibleTo(reflect.TypeOf((func(int,[]int)int)(nil))){return -2}
	if reflect.TypeOf(func(){}).NumIn()!=0{return -3}
	`
	const factory = `
	f:=reflect.MakeFunc(reflect.TypeOf(lib.Box()),func([]reflect.Value)[]reflect.Value{return []reflect.Value{reflect.ValueOf(42)}})
	return f.Interface().(func(int,...int)int)(1)`
	for _, tc := range []struct {
		name, body, adapter string
		signature           bool
	}{
		{"box only", `if reflect.ValueOf(lib.Box()).IsValid(){return 42};return 0`, "", false},
		{"factory only", factory, "reflect.makeFunc", true},
		{"factory assigns function", `
            f:=reflect.MakeFunc(reflect.TypeOf(lib.FactoryType()),func([]reflect.Value)[]reflect.Value{return []reflect.Value{reflect.ValueOf(lib.Next())}})
            return f.Interface().(func() lib.F)()()`, "reflect.makeFunc", true},
		{"append function", `
            v:=reflect.Append(reflect.ValueOf(lib.Slice()),reflect.ValueOf(lib.Next()))
            return v.Interface().([]lib.F)[0]()`, "", true},
		{"set function", `
            var f lib.F
            reflect.ValueOf(&f).Elem().Set(reflect.ValueOf(lib.Next()))
            return f()`, "", true},
		{"unrelated methods", `
			var x interface { MethodByName(string) int; Call(int) int; MakeFunc() }
			if x!=nil { x.MakeFunc(); return x.Call(x.MethodByName("M")) }
			if reflect.ValueOf(lib.Box()).IsValid(){return 42};return 0`, "", false},
		{"interface query", `
			var x interface{ NumIn() int } = reflect.TypeOf(lib.Box())
			return 40+x.NumIn()`, "", true},
		{"interface call", `
			var x interface{ Call([]reflect.Value) []reflect.Value } = reflect.ValueOf(lib.Box())
			return int(x.Call([]reflect.Value{reflect.ValueOf(42)})[0].Int())`, "<reflect.Call>", true},
		{"query only", inspect + "return 42", "", true},
		{"query and factory", inspect + factory, "reflect.makeFunc", true},
		{"query and call", inspect + `return int(reflect.ValueOf(lib.Box()).Call([]reflect.Value{reflect.ValueOf(42)})[0].Int())`, "<reflect.Call>", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Compile("main.go", src+tc.body+"}", runtime.Bindings{"lib": runtime.SourcePackage{"lib.go": dep}})
			if err != nil {
				t.Fatal(err)
			}
			for pass := range 3 {
				if pass > 0 {
					p = reloadEntry(t, p, "run")
				}
				code := engine.CodeOf(p)
				for _, fn := range code.Funcs {
					if (fn.Name == "reflect.makeFunc" || fn.Name == "<reflect.Call>") && fn.Name != tc.adapter {
						t.Fatalf("unexpected %s adapter on pass %d", fn.Name, pass)
					}
				}
				for _, d := range code.Reflected {
					if d.Kind == engine.Callable && (d.Signature != nil) != tc.signature {
						t.Fatalf("wrong signature retention for %s on pass %d", d.Name, pass)
					}
				}
				checkReferenceResult(t, p, 42)
			}
		})
	}
}

func TestReflectGenericInterface(t *testing.T) {
	const src = `package main
import "reflect"
func invoke[T any](f interface{ Call([]T) []T }, args []T) []T { return f.Call(args) }
func run() int {
	f:=reflect.ValueOf(func(n int) int{return n})
	x:=invoke[reflect.Value](f,[]reflect.Value{reflect.ValueOf(42)})
	return int(x[0].Int())
}`
	for _, p := range programVariants(t, src) {
		checkReferenceResult(t, p, 42)
	}
}

func reloadEntry(t *testing.T, p *engine.Program, entry string) *engine.Program {
	t.Helper()
	data, err := runtime.MarshalEntryPoints(p, entry)
	if err != nil {
		t.Fatal(err)
	}
	q, err := runtime.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

const reflectAdapterSource = `package main
import "reflect"
type Count int
func(c Count) Add(n int)int{return int(c)+n}
type Sum func(int, ...int) int
func Run()int{
    m:=reflect.ValueOf(new(Count)).Elem().MethodByName("Add")
    n:=m.Call([]reflect.Value{reflect.ValueOf(40)})[0]
    f:=reflect.MakeFunc(reflect.TypeOf(Sum(nil)),func(xs []reflect.Value)[]reflect.Value{
        return []reflect.Value{reflect.ValueOf(int(xs[0].Int()+xs[1].Index(0).Int()))}
    })
    return int(f.CallSlice([]reflect.Value{n,reflect.ValueOf([]int{2})})[0].Int())
}`

func TestImageReflectAdapterBudget(t *testing.T) {
	p, err := Compile("link.go", reflectAdapterSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	var want int
	for pass := range 3 {
		if pass > 0 {
			p = reloadEntry(t, p, "Run")
		}
		v, steps, err := frames.Invoke(bindProgram(t, p)("Run"), 1)
		if err != nil || v.Int() != 42 || pass > 0 && steps != want {
			t.Fatalf("pass %d: result=%v steps=%d want=%d err=%v", pass, v, steps, want, err)
		}
		want = steps
	}
}

// Mutate an otherwise valid table and regenerate the checksum. Loading
// must reject the broken link, even when the script is never called.
func TestImageRejectsInvalidReflectionLinks(t *testing.T) {
	p, err := Compile("link.go", reflectAdapterSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runtime.LoadBytecode(data); err != nil {
		t.Fatal(err)
	}
	var img image.Program
	fs, err := image.Decode(data, &img)
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*testing.T){}
	for _, v := range img.Symbols.Views {
		a := v.Adapter
		if a == nil {
			continue
		}
		if a.Elem != 0 {
			bad["element"] = corruptField(&a.Elem, -1)
		}
		for j := range a.Methods {
			m := &a.Methods[j]
			bad["wrapper"] = corruptField(&m.Wrapper, -1)
			bad["target"] = corruptField(&m.Target, -1)
			bad["signature"] = corruptField(&m.Signature, -1)
			bad["expression"] = corruptField(&m.Expression, -1)
		}
		if v.Name != "Sum" {
			continue
		}
		sig := a.Signature
		if sig == nil || sig.Variadic == 0 || len(sig.In) != 2 || len(sig.Out) != 1 || sig.Invoke == 0 || sig.Factory == 0 {
			t.Fatal("missing Sum signature or adapters")
		}
		inv, factory := &img.Functions[sig.Invoke-1], &img.Functions[sig.Factory-1]
		if len(inv.Operations) != 0 || len(factory.Operations) != 0 {
			t.Fatal("serialized derived reflection operations")
		}
		bad["missing signature"] = corruptField(&a.Signature, nil)
		bad["input"] = corruptField(&sig.In[0], -1)
		bad["output"] = corruptField(&sig.Out[0], -1)
		bad["variadic"] = corruptField(&sig.Variadic, -1)
		bad["invoke"] = corruptField(&sig.Invoke, sig.Factory)
		bad["factory"] = corruptField(&sig.Factory, sig.Invoke)
		bad["invoker frame"] = corruptField(&inv.Size, inv.Size-1)
		bad["invoker result window"] = corruptField(&inv.Code[1].D, inv.Code[1].D-1)
		bad["invoker operations"] = corruptField(&inv.Operations, []engine.ImageOperation{{Print: &engine.PrintPlan{Op: engine.RenderNil}}})
		bad["factory return"] = corruptField(&factory.Code[3].D, 0)
		bad["factory capture"] = corruptField(&factory.Captures[0][1], 0)
		bad["factory result"] = corruptField(&factory.Results[0], engine.Boolean)
	}
	if len(bad) != 17 {
		t.Fatal("missing reflection links")
	}
	for label, mutate := range bad {
		t.Run(label, func(t *testing.T) {
			mutate(t)
			blob, err := image.Encode(fs, &img)
			if err != nil {
				t.Fatal(err)
			}
			if q, err := runtime.LoadBytecode(blob); q != nil || err == nil {
				t.Fatal("accepted invalid link")
			}
		})
	}
}

func corruptField[T any](field *T, value T) func(*testing.T) {
	return func(t *testing.T) {
		old := *field
		t.Cleanup(func() { *field = old })
		*field = value
	}
}

func TestImageRejectsMissingSelectStep(t *testing.T) {
	p, err := Compile("select.go", `package main
import "reflect"
func Run(c chan int){reflect.ValueOf(c).Recv()}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range engine.CodeOf(p).Funcs {
		if f.Name == engine.QueryFrameName("Recv") && f.IsSelectQuery() {
			f.Code[1] = engine.Instruction{Op: engine.OpReturn}
			checkBadImage(t, p)
			return
		}
	}
	t.Fatal("missing reflected receive")
}

const imageSelectSource = `package main
 func Run(r,s chan int)int{
  select{case v,ok:=<-r:if !ok{return -1};return v;default:return 0;case s<-42:return 2}
 }
 func Wait(c chan int)int{var disabled chan int;select{case v:=<-c:return v;case <-disabled:return 0}}
 func Empty(){select{}}
 func Default()int{select{default:return 42}}
 `

func TestSelectImage(t *testing.T) {
	p, err := Compile("select.go", imageSelectSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		data, err := runtime.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		p, err = runtime.LoadBytecode(data)
		if err != nil {
			t.Fatal(err)
		}
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		bind := func(name string) *engine.Func {
			t.Helper()
			f, err := i.Bind(name)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		run := bind("Run")
		r, s := make(chan int, 1), make(chan int, 1)
		check := func(want int) {
			t.Helper()
			v, err := run.Call(engine.Chan(r), engine.Chan(s))
			if err != nil || v.Int() != want {
				t.Fatal(v, err, want)
			}
		}
		check(2)
		if len(s) != 1 {
			t.Fatal("missing send")
		}
		check(0)
		r <- 7
		check(7)
		close(r)
		check(-1)
		if <-s != 42 {
			t.Fatal("wrong send")
		}
		wait := bind("Wait")
		if _, err = wait.Call(engine.Chan(s)); err != engine.ErrWouldBlock {
			t.Fatal(err)
		}
		s <- 42
		if v, err := wait.Resume(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
		empty := bind("Empty")
		if _, err = empty.Call(); err != engine.ErrWouldBlock {
			t.Fatal(err)
		}
		if err = empty.Cancel(); err != nil {
			t.Fatal(err)
		}
		if v, e := bind("Default").Call(); e != nil || v.Int() != 42 {
			t.Fatal(v, e)
		}
	}
}

func TestImageRejectsUnknownOpcode(t *testing.T) {
	p, err := Compile("select.go", imageSelectSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	var img image.Program
	fs, err := image.Decode(data, &img)
	if err != nil {
		t.Fatal(err)
	}
	f := &img.Functions[engine.CodeOf(p).Names["Run"]]
	var arm *bytecode.Instruction
	for _, lit := range f.Literals {
		if lit.Select != nil {
			arm = &lit.Select.Arms[0].Code
			break
		}
	}
	if arm == nil {
		t.Fatal("missing select arm")
	}
	for name, in := range map[string]*bytecode.Instruction{"body": &f.Code[0], "select": arm} {
		t.Run(name, func(t *testing.T) {
			old := in.Op
			defer func() { in.Op = old }()
			in.Op = 0xffff
			bad, err := image.Encode(fs, &img)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = runtime.LoadBytecode(bad); err == nil {
				t.Fatal("loaded unknown opcode")
			}
			if _, err = runtime.BytecodeImports(bad); err == nil {
				t.Fatal("scanned unknown opcode")
			}
		})
	}
}

func TestInvalidSelectImage(t *testing.T) {
	p, err := Compile("select.go", imageSelectSource, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Run")
	pc := slices.IndexFunc(f.Code, func(op engine.Instruction) bool { return op.Op == engine.OpSelect })
	if pc < 0 {
		t.Fatal("missing select")
	}
	op := f.Code[pc]
	s := f.ImageSelection(op.D)
	if s == nil {
		t.Fatal("missing select literal")
	}
	arms, fallback := slices.Clone(s.Arms), s.Fallback
	for name, bad := range map[string]func(){
		"missing literal": func() { f.Code[pc].D = 0 },
		"unused operand":  func() { f.Code[pc].B = 1 },
		"arm opcode":      func() { s.Arms[0].Op = engine.OpSelect },
		"element":         func() { s.Arms[0].B = ^engine.Reg(0) },
		"payload":         func() { s.Arms[1].D = engine.Reg(f.Size) },
		"tuple":           func() { s.Arms[0].D = engine.Reg(f.Size - 1) },
		"channel":         func() { s.Arms[0].A = engine.Reg(f.Size) },
		"target":          func() { s.Arms[1].PC = engine.Reg(len(f.Code)) },
		"duplicate":       func() { s.Arms[0].PC = s.Arms[1].PC },
		"fallback":        func() { s.Fallback = engine.Reg(pc) },
		"overlap":         func() { s.Fallback = s.Arms[0].PC },
		"alias":           func() { s.Arms[0].A = op.D },
	} {
		t.Run(name, func(t *testing.T) {
			copy(s.Arms, arms)
			s.Fallback = fallback
			f.Code[pc] = op
			bad()
			checkBadImage(t, p)
		})
	}
}

func TestImageChannelDirection(t *testing.T) {
	p, err := Compile("channel.go", `package main
import "reflect"
func Run() bool {
	c := make(chan int)
	var send chan<- int = c
	var recv <-chan int = c
	return reflect.TypeOf(send) != reflect.TypeOf(recv) && reflect.TypeOf(send) != reflect.TypeOf(c)
}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	var img image.Program
	fs, err := image.Decode(data, &img)
	if err != nil {
		t.Fatal("channel image", err)
	}
	load := func() error {
		t.Helper()
		b, err := image.Encode(fs, &img)
		if err != nil {
			t.Fatal(err)
		}
		_, err = runtime.LoadBytecode(b)
		return err
	}
	views := map[reflect.ChanDir]*engine.ImageView{}
	for i := range img.Symbols.Views {
		v := &img.Symbols.Views[i]
		if v.Native && v.Kind == reflect.Chan {
			views[v.ChanDir] = v
			v.Display = "ignored"
		}
	}
	for _, dir := range []reflect.ChanDir{reflect.BothDir, reflect.SendDir, reflect.RecvDir} {
		if views[dir] == nil {
			t.Fatalf("missing channel direction %v", dir)
		}
	}
	if err := load(); err != nil {
		t.Fatal(err)
	}
	send := views[reflect.SendDir]
	for _, dir := range []reflect.ChanDir{0, 4, reflect.RecvDir} {
		send.ChanDir = dir
		if err := load(); err == nil {
			t.Errorf("accepted invalid send direction %v", dir)
		}
	}

}

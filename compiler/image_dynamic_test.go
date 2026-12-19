package compiler

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/runtime"
)

// Mutate an otherwise valid table and regenerate the checksum. Loading
// must reject the broken link, even when the script is never called.
func TestImageRejectsInvalidReflectionLinks(t *testing.T) {
	p, err := Compile("link.go", `package main
 import "reflect"
 type Count int
 func(c Count) Add(n int)int{return int(c)+n}
 func Run(){
   v:=reflect.ValueOf(new(Count)).Elem()
   v.MethodByName("Add").Call([]reflect.Value{reflect.ValueOf(1)})
   reflect.MakeFunc(reflect.TypeOf(Run),func(args []reflect.Value)[]reflect.Value{return nil})
 }
 `, nil)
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
	fs, err := bytecode.Unmarshal(data, &img)
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string]*int{}
	for _, v := range img.Symbols.Views {
		if a := v.Adapter; a != nil {
			if a.Elem != 0 {
				bad["element"] = &a.Elem
			}
			if a.Factory != 0 {
				bad["factory"] = &a.Factory
			}
			if a.Invoke != 0 {
				bad["invoke"] = &a.Invoke
			}
			for j := range a.Methods {
				m := &a.Methods[j]
				bad["wrapper"], bad["target"], bad["signature"], bad["expression"] = &m.Wrapper, &m.Target, &m.Signature, &m.Expression
			}
		}
	}
	for _, f := range img.Functions {
		for _, op := range f.Operations {
			if s := op.Reflect; s != nil && len(s.Types) > 0 {
				bad["argument"] = &s.Types[0]
			}
		}
	}
	if len(bad) != 8 {
		t.Fatal("missing reference", bad)
	}
	for label, id := range bad {
		t.Run(label, func(t *testing.T) {
			old := *id
			*id = -1
			blob, err := image.Encode(fs, &img)
			*id = old
			if err != nil {
				t.Fatal(err)
			}
			if q, err := runtime.LoadBytecode(blob); q != nil || err == nil {
				t.Fatal("accepted invalid link")
			}
		})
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
	fs, err := bytecode.Unmarshal(data, &img)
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
	fs, err := bytecode.Unmarshal(data, &img)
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

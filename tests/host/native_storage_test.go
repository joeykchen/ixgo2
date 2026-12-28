package host_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func managedCounterHandles() x.Bindings {
	b := sharedCounterHandles()
	delete(b, "counter")
	b["counter.Base"] = x.NativeHandle{Access: x.OptionalHandle}
	b["counter.Counter"] = x.NativeHandle{Access: x.ManagedHandle, Embed: "Base", Init: "Create",
		Methods: []x.NativeMethodSet{{Prefix: "Use", Names: []string{"Add", "Read"}}}}
	b["counter.Create"] = x.HostFunc[func(...string) any](func(f x.CallFrame) {
		if x.HostSlice[string](f, 0) != nil {
			panic("expected nil variadic argument")
		}
		f.SetAny(0, new(counterState))
	})
	return b
}

func TestManagedHandle(t *testing.T) {
	checkNativeHandleDispatch(t, managedCounterHandles())
}

func TestManagedStorage(t *testing.T) {
	b := managedCounterHandles()
	b["counter.Panel"] = x.NativeHandle{Access: x.ManagedHandle}
	c := b["counter.Counter"].(x.NativeHandle)
	c.Fields = []x.NativeField{
		{Name: "ID", Type: "int"},
		{Name: "Left", Type: "Panel", View: "Project"},
		{Name: "Ready", Type: "bool"},
		{Name: "Right", Type: "Panel"},
	}
	b["counter.Counter"] = c
	b["counter.Project"] = x.HostFunc[func(any) any](func(f x.CallFrame) {
		if h := f.Any(0); h != nil {
			f.SetAny(0, h.(*counterState).n+1)
		} else {
			f.SetAny(0, nil)
		}
	})
	b["counter"] = x.SourcePackage{"init.go": `package counter
var Owner Counter
var attempts int
func Create() any {
	attempts++
	Owner.ID=attempts
	if attempts==1 { return nil }
	return Make(attempts)
}`}
	delete(b, "counter.Create")
	p := ixgotest.Compile(t, `import "counter"
type Setter interface { XgoAttach(any) }
func run() bool {
	c:=&counter.Owner
	if _,ok:=any(&c.Left).(Setter);ok {return false}
	c.Ready=true
	get:=c.XgoNative
	if get()!=nil || c.ID!=1 || !c.Ready || c.Left.XgoNative()!=nil {return false}
	h:=get()
	if h==nil || c.ID!=2 || !c.Ready || c.Read()!=2 || c.Left.XgoNative()!=3 || c.Right.XgoNative()!=h {return false}
	set:=c.XgoAttach
	old:=&c.Left
	set(counter.Make(9),5,false)
	if old.XgoNative()!=10 || c.Right.XgoNative()!=get() || c.ID!=5 || c.Ready || c.Read()!=9 {return false}
	set(nil,6,true)
	return c.Left.XgoNative()==nil && c.Right.XgoNative()==nil && c.Read()==3 && c.Ready && c.ID==3
}`, b)
	for name, v := range b {
		switch v.(type) {
		case x.SourcePackage, x.NativeHandle:
			delete(b, name)
		}
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		ixgotest.CheckRun(t, prog)
	}
}

func TestManagedHandleReachability(t *testing.T) {
	b := managedCounterHandles()
	p := ixgotest.Compile(t, `import "counter"
func run() bool {
	var c counter.Counter
	c.XgoAttach(counter.Make(4))
	return c.Base.XgoNative()!=nil
}`, b)
	data := ixgotest.Marshal(t, p)
	names, err := x.BytecodeImports(data)
	if err != nil || slices.Contains(names, "counter.Create") {
		t.Fatal(names, err)
	}
	delete(b, "counter.Create")
	ixgotest.CheckRun(t, ixgotest.Rebind(t, p, b))
}

func TestManagedScalarInitializer(t *testing.T) {
	b := x.Bindings{
		"items.Number": x.NativeHandle{Access: x.ManagedHandle, Init: "Next"},
		"items.Next":   func() int { return 27 },
	}
	p := ixgotest.Compile(t, `import "items"
func run() bool {
	var n items.Number
	if n.XgoNative()!=27 { return false }
	var p *int
	n.XgoAttach(p)
	return n.XgoNative()!=nil && n.XgoNative().(*int)==nil
}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		ixgotest.CheckRun(t, prog)
	}
}

func TestInvalidManagedHandle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		handle x.NativeHandle
		want   string
	}{
		{"mode", x.NativeHandle{Access: 42}, "invalid native handle access"},
		{"no storage", x.NativeHandle{Init: "Make"}, "requires managed"},
		{"nested initializer", x.NativeHandle{Access: x.ManagedHandle, Embed: "Counter"}, "plain embedded"},
		{"stateful view", x.NativeHandle{Access: x.ManagedHandle, Fields: []x.NativeField{{Name: "Bad", Type: "Counter"}}}, "plain handle"},
		{"projection of scalar", x.NativeHandle{Access: x.ManagedHandle, Fields: []x.NativeField{{Name: "Bad", Type: "int", View: "Make"}}}, "scalar or plain handle"},
		{"missing", x.NativeHandle{Access: x.ManagedHandle, Init: "None"}, "missing native storage function"},
		{"needs an argument", x.NativeHandle{Access: x.ManagedHandle, Init: "Make"}, "invalid arguments"},
		{"wrong projection", x.NativeHandle{Access: x.ManagedHandle, Init: "Create", Fields: []x.NativeField{{Name: "View", Type: "Base", View: "Create"}}}, "invalid arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := managedCounterHandles()
			b["counter.Owner"] = tc.handle
			_, err := compiler.Compile("main.go", `package main; import "counter"; func run(){var o counter.Owner; o.XgoNative()}`, b)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type paintPoint struct{ X, Y int }
type paintOptions struct {
	Name string
	Size float64
	Tick int64
	Bold bool
}

func recordBindings() x.Bindings {
	return x.Bindings{
		"paint.Point":       x.NativeRecord{Fields: []string{"X", "Y"}, Pack: "PackPoint"}.Bind(x.RecordType[paintPoint]()),
		"paint.PackPoint":   x.HostFunc[func(int, int) any](func(f x.CallFrame) { f.SetAny(0, paintPoint{f.Int(0), f.Int(1)}) }),
		"paint.Options":     x.NativeRecord{Fields: []string{"Name", "Size", "Tick", "Bold"}, Pack: "PackOptions", Pointer: true},
		"paint.PackOptions": x.HostFunc[func(string, float64, int64, bool) any](func(f x.CallFrame) { f.SetAny(0, &paintOptions{f.String(0), f.Float64(1), int64(f.Int(2)), f.Bool(3)}) }),
		"paint.Read":        x.HostFunc[func(any) int](func(f x.CallFrame) { p := f.Any(0).(paintPoint); f.SetInt(0, p.X*10+p.Y) }),
		"paint.Match": x.HostFunc[func(any) bool](func(f x.CallFrame) {
			p := f.Any(0).(*paintOptions)
			f.SetBool(0, p.Name == "box" && p.Size == 2.5 && p.Tick == 1<<45 && p.Bold)
		}),
	}
}

func TestNativeRecord(t *testing.T) {
	b := recordBindings()
	env, err := x.NewHost(x.LoadOptions{}, b)
	if err != nil {
		t.Fatal(err)
	}
	_, bindings, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	b["paint.Point"].(x.NativeRecord).Fields[0] = "Broken"
	b = bindings
	p := ixgotest.Compile(t, `import "paint"
type Native interface { XgoNative() any }
func run() bool {
	p:=paint.Point{3,4}
	var v Native=p
	saved:=p.XgoNative
	p.X=8
	if paint.Read(v.XgoNative())!=34 || paint.Read(p.XgoNative())!=84 || paint.Read(saved())!=34 {return false}
	var opt *paint.Options
	if opt.XgoNative()!=nil {return false}
	opt=&paint.Options{Name:"box", Bold:true,Tick:1<<45}
	get:=opt.XgoNative
	opt.Size=2.5
	return paint.Match(get())
}`, b)
	delete(b, "paint.Options")
	b["paint.Point"] = x.RecordType[paintPoint]()
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		f := ixgotest.Func(t, prog, "run")
		f.Budget = 1
		v, err := f.Call()
		for i := 0; err == x.ErrBudget && i < 300; i++ {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}

func TestInvalidNativeRecord(t *testing.T) {
	for _, tc := range []struct {
		v    x.NativeRecord
		want string
	}{
		{x.NativeRecord{Pack: "Bad", Fields: []string{"Name"}}, "record field"},
		{x.NativeRecord{Pack: "Missing"}, "adapter"},
		{x.NativeRecord{Pack: "Read", Fields: []string{"X"}}, "adapter"},
		{x.NativeRecord{Pack: "PackPoint", Fields: []string{"X"}}, "adapter"},
		{x.NativeRecord{Pack: "PackPoint", Fields: []string{"X", "X"}}, "redeclared"},
		{x.NativeRecord{Pack: "PackPoint", Fields: []string{"x", "Y"}}, "record field"},
		{x.NativeRecord{Pack: "PackPoint", Fields: []string{"X", "XgoNative"}}, "record field"},
		{x.NativeRecord{}.Bind(x.WrappedType[paintPoint](nil, nil)), "wrapped type"},
	} {
		b := recordBindings()
		b["paint.Bad"] = x.HostFunc[func(any) any](func(x.CallFrame) {})
		b["paint.Point"] = tc.v
		if _, err := compiler.Compile("main.go", `package main; import "paint";var _ paint.Point`, b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", tc.v, err, tc.want)
		}
	}
}

func TestNativeMethodRecordInputs(t *testing.T) {
	b := recordBindings()
	b["paint"] = x.SourcePackage{"custom.go": `package paint
var Order int
func (p *Brush) XgoNative() any { Order = Order*10+4; return "brush" }
func unwrap(v any) any { Order = Order*10+v.(int); return v }
func arg(i int) int { Order = Order*10+i; return i }
func First() int { return arg(1) }
func Next() Point { return Point{arg(2),arg(3)} }
`}
	h := x.NativeHandle{Methods: []x.NativeMethodSet{
		{Prefix: "Do", Interface: "Painter", Inputs: []string{"", "Point", "*Options", "Point"}, Unwrap: "unwrap", Names: []string{"Paint"}},
	}}
	b["paint.Brush"] = h
	b["paint.DoPaint"] = x.HostFunc[func(any, any, any, any, any, int) bool](func(f x.CallFrame) {
		opt, ok := f.Any(3).(*paintOptions)
		good := f.Any(3) == nil && f.Int(5) == 0 || ok && opt.Tick == 99 && f.Int(5) == 1
		f.SetBool(0, good && f.Any(0) == "brush" && f.Any(1) == 1 && f.Any(2) == (paintPoint{2, 3}) && f.Any(4) == (paintPoint{6, 7}))
	})
	p := ixgotest.Compile(t, `import "paint"
func run() bool {
	var b paint.Painter = &paint.Brush{}
	q:=paint.Point{6,7}
	if !b.Paint(paint.First(),paint.Next(),nil,q,0) || paint.Order != 12341 { return false }
	f:=b.Paint
	return f(1,paint.Point{X:2,Y:3},&paint.Options{Tick:99},q,1)
}`, b)
	_, err := compiler.Compile("main.go", `package main; import "paint";func F(b paint.Painter){ b.Paint(1, 2, nil, paint.Point{},0) }`, b)
	if err == nil || !strings.Contains(err.Error(), "paint.Point") {
		t.Fatal("accepted arbitrary any in a projected input", err)
	}
	for _, input := range [][]string{{"*Point"}, {"Options"}, {"Missing"}, {"", "", "", "", "Point"}, {"", "", "", "", "", "Point"}} {
		h.Methods[0].Inputs = input
		_, err := compiler.Compile("main.go", `package main; import "paint";var _ paint.Painter`, b)
		if err == nil || !strings.Contains(err.Error(), "input") {
			t.Fatalf("invalid inputs %q: %v", input, err)
		}
	}
	delete(b, "paint.Brush")
	delete(b, "paint.Options")
	delete(b, "paint")
	b["paint.Point"] = x.RecordType[paintPoint]()
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if !ixgotest.Call(t, ixgotest.Func(t, prog, "run")).Bool() {
			t.Fatal("record input or ordering changed")
		}
	}
}

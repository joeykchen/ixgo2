package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type total struct{ amount int }
type amount struct{ data any }

func nativeValues() x.Bindings {
	return x.Bindings{
		"store": x.SourcePackage{"values.go": `package store
func raw(v any) any {if a,ok:=v.(Amount);ok{return a.native};return v}`},
		"store.Total": x.NativeValueType{Prefix: "Total", Methods: []x.NativeMethod{
			{Name: "Add", Pointer: true, Writeback: true, Unwrap: "raw"},
			{Name: "Split", Pointer: true, Writeback: true},
			{Name: "Read", Pointer: true, Result: "Amount"},
			{Name: "Reset", Pointer: true, Writeback: true},
		}}.Bind(x.WrappedType[total](nil, nil)),
		"store.Amount": x.NativeValueType{Prefix: "Amount", Methods: []x.NativeMethod{
			{Name: "Int"}, {Name: "XgoNative"},
		}}.Bind(x.WrappedType[amount](func(a amount) any { return a.data }, func(v any) amount { return amount{v} })),
		"store.AmountXgoNative": x.HostFunc[func(any) any](func(f x.CallFrame) {
			v, _ := f.Any(0).(int)
			f.SetAny(0, -v) // Distinguish the adapter result from the raw payload.
		}),
		"store.TotalAdd": x.HostFunc[func(any, any) any](func(f x.CallFrame) {
			v, _ := f.Any(0).(total)
			v.amount += f.Any(1).(int)
			f.SetAny(0, v)
		}),
		"store.TotalSplit": x.HostFunc[func(any, int, int) (int, any)](func(f x.CallFrame) {
			v, _ := f.Any(0).(total)
			f.SetInt(0, v.amount)
			v.amount = v.amount/f.Int(1) + f.Int(2)
			f.SetAny(1, v)
		}),
		"store.TotalRead":  x.HostFunc[func(any) any](func(f x.CallFrame) { v, _ := f.Any(0).(total); f.SetAny(0, v.amount) }),
		"store.TotalReset": x.HostFunc[func(any) any](func(f x.CallFrame) { f.SetAny(0, total{}) }),
		"store.AmountInt":  x.HostFunc[func(any) int](func(f x.CallFrame) { f.SetInt(0, f.Any(0).(int)) }),
	}
}

func TestNativeValueMethods(t *testing.T) {
	b := nativeValues()
	p := ixgotest.Compile(t, `import "store"
type Reader interface { Read() store.Amount }
type Native interface { XgoNative() any }
func run() bool {
   var c store.Total
   var zero store.Amount
   if zero.XgoNative() != 0 {return false}
   c.Add(5)
   copy:=c
   saved:=c.Read()
   var n Native = saved
   get:=n.XgoNative
   c.Add(saved)
   c.Add(c.Read())
   if get()!=-5 || c.Read().XgoNative()!=-20 {return false}
   var r Reader=&c
   f:=saved.Int
   if r.Read().Int()!=20 || copy.Read().Int()!=5 || f()!=5 {return false}
   add:=c.Add
   add(4)
   if c.Split(3,1)!=24 || c.Read().Int()!=9 {return false}
   c.Reset()
   return c.Read().Int()==0 && copy.Read().Int()==5
}`, b)
	b["store.Total"] = x.WrappedType[total](nil, nil)
	b["store.Amount"] = x.WrappedType[amount](func(a amount) any { return a.data }, func(v any) amount { return amount{v} })
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		f := ixgotest.Func(t, prog, "run")
		if !ixgotest.Call(t, f).Bool() {
			t.Fatal("lost value semantics")
		}
		f.Budget = 1
		v, err := f.Call()
		for n := 0; err == x.ErrBudget && n < 500; n++ {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}

func TestNativeValueGetterGrant(t *testing.T) {
	const script = `package main; import "store"; func Run() any { var v store.Total; return v.XgoNative() }`
	get := []x.NativeMethod{{Name: "XgoNative"}}
	adapter := x.HostFunc[func(any) any](func(x.CallFrame) {})
	for _, tc := range []struct {
		name    string
		methods []x.NativeMethod
		adapter any
		want    string
	}{
		{"unlisted", nil, adapter, "XgoNative"},
		{"pointer", []x.NativeMethod{{Name: "XgoNative", Pointer: true}}, adapter, "value getter"},
		{"extra argument", get, x.HostFunc[func(any, int) any](func(x.CallFrame) {}), "value getter"},
		{"scalar result", get, x.HostFunc[func(any) int](func(x.CallFrame) {}), "value getter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := nativeValues()
			b["store.TotalXgoNative"] = tc.adapter
			b["store.Total"] = x.NativeValueType{Prefix: "Total", Methods: tc.methods}.Bind(b["store.Total"])
			if _, err := compiler.Compile("main.go", script, b); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want diagnostic containing %q", err, tc.want)
			}
		})
	}
}

func TestInvalidNativeValue(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method x.NativeMethod
		want   string
	}{
		{"value writeback", x.NativeMethod{Name: "Read", Writeback: true}, "writeback"},
		{"non-opaque writeback", x.NativeMethod{Name: "Count", Pointer: true, Writeback: true}, "writeback"},
		{"no writeback slot", x.NativeMethod{Name: "Nothing", Pointer: true, Writeback: true}, "writeback"},
		{"missing result type", x.NativeMethod{Name: "Read", Result: "Bogus"}, "Bogus"},
		{"non-opaque result", x.NativeMethod{Name: "Count", Result: "Amount"}, "Amount"},
		{"missing conversion", x.NativeMethod{Name: "Add", Unwrap: "missing"}, "missing"},
		{"bad conversion", x.NativeMethod{Name: "Add", Unwrap: "invalid"}, "invalid"},
		{"callback", x.NativeMethod{Name: "Visit"}, "reenter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := nativeValues()
			b["store"] = x.SourcePackage{"api.go": "package store; func invalid(int)any{return nil}"}
			b["store.TotalCount"] = x.HostFunc[func(any) int](func(x.CallFrame) {})
			b["store.TotalNothing"] = x.HostFunc[func(any)](func(x.CallFrame) {})
			b["store.TotalVisit"] = x.HostFunc[func(any, func())](func(x.CallFrame) {})
			b["store.Total"] = x.NativeValueType{Prefix: "Total", Methods: []x.NativeMethod{tc.method}}.Bind(b["store.Total"])
			_, err := compiler.Compile("main.go", `package main; import "store"; func Run(){var v store.Total; _=v.`+tc.method.Name+`}`, b)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
	for _, v := range []any{nil, 1, x.RecordType[struct{ N int }]()} {
		if _, err := x.NewHost(x.LoadOptions{}, x.Bindings{"store.Total": x.NativeValueType{}.Bind(v)}); err == nil || !strings.Contains(err.Error(), "store.Total") {
			t.Fatal(v, err)
		}
	}
}

func TestNativeValueIsolation(t *testing.T) {
	b := nativeValues()
	env, err := x.NewHost(x.LoadOptions{}, b)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(b x.Bindings) {
		v := b["store.Total"].(hostabi.ValueType).Declaration
		v.Prefix = "Other"
		v.Methods[0].Name = "Changed"
	}
	mutate(b.Clone())
	original := b["store.Total"].(hostabi.ValueType).Declaration
	if original.Prefix != "Total" || original.Methods[0].Name != "Add" {
		t.Fatal(original)
	}
	mutate(b)
	_, first, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	mutate(first)
	_, next, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p := ixgotest.Compile(t, `import "store"
func run() int { var v store.Total; v.Add(3); return v.Read().Int() }
func invalid() { var v *store.Total; v.Add(5) }`, next)
	i := ixgotest.New(t, p)
	if _, err := ixgotest.Bind(t, i, "invalid").Call(); err == nil {
		t.Fatal("accepted nil receiver")
	}
	if n := ixgotest.Invoke(t, i, "run").Int(); n != 3 {
		t.Fatal(n)
	}
}

func TestNativeHandleValueResult(t *testing.T) {
	b := nativeValues()
	h := x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{
		{Prefix: "Query", Interface: "Reader", Names: []string{"AmountAt"}, Result: "Amount"},
	}}
	b["store.Index"] = h
	b["store.QueryAmountAt"] = x.HostFunc[func(any, int) any](func(f x.CallFrame) {
		f.SetAny(0, f.Any(0).(int)+f.Int(1))
	})
	p := ixgotest.Compile(t, `import "store"
func run() bool {
	i := new(store.Index)
	i.XgoAttach(5)
	var r store.Reader = i
	f := r.AmountAt
	saved := f(7)
	i.XgoAttach(8)
	return saved.Int() == 12 && i.AmountAt(3).Int() == 11 && r.AmountAt(2).Int() == 10
}`, b)
	delete(b, "store.Index")
	delete(b, "store")
	b["store.Amount"] = x.WrappedType[amount](func(a amount) any { return a.data }, func(v any) amount { return amount{v} })
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if !ixgotest.Call(t, ixgotest.Func(t, prog, "run")).Bool() {
			t.Fatal("projected result lost its payload")
		}
	}
	b["store.Index"] = h
	h.Methods[0].Result = "Index"
	_, err := compiler.Compile("bad.go", `package main; import "store"; var _ store.Index`, b)
	if err == nil || !strings.Contains(err.Error(), "cannot wrap result") {
		t.Fatalf("allowed a handle as a packed value: %v", err)
	}
}

package host_test

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostScalarPointer(t *testing.T) {
	var ptr []any
	b := x.Bindings{"save": x.HostSpec{GoFunc: (func(any))(nil), Invoke: func(f x.CallFrame) {
		ptr = append(ptr, f.ScalarPointer(0))
	}}}
	const code = `
import "unsafe"
type fields struct{i int; flag bool; s string; f float64; v any}
type state struct {inner fields}
var owner=new(state)
func pass(p *int) { save(p) }
func watch(){
    save(&owner.inner.i)
    save(&owner.inner.flag)
    save(&owner.inner.s)
    save(&owner.inner.f)
    save(&owner.inner.v)
    n:=1
    a:=[]int{2}
    save(&n)
    save(unsafe.SliceData(a))
    n,a[0]=11,12
    save((*int)(nil))
    save(owner)
    save(new([]int))
    save(1)
    *owner=state{inner:fields{41,true,"hi",3.5,"a"}}
}
func read() int{
    if !owner.inner.flag && owner.inner.v=="b" && owner.inner.s=="x" && owner.inner.f==2.5{return owner.inner.i}
    return -1
}`
	p := ixgotest.Compile(t, code, b)
	q := ixgotest.Rebind(t, p, b)
	var last *int
	for _, prog := range []*x.Program{p, q} {
		inst := ixgotest.New(t, prog)
		ptr = nil
		var native int
		ixgotest.Invoke(t, inst, "pass", x.Pointer(&native))
		if ptr[0] != &native {
			t.Fatalf("native scalar returned %T", ptr[0])
		}
		ptr = nil
		ixgotest.Invoke(t, inst, "watch")
		i, flag, s, f, v := ptr[0].(*int), ptr[1].(*bool), ptr[2].(*string), ptr[3].(*float64), ptr[4].(*any)
		if *i != 41 || !*flag || *s != "hi" || *f != 3.5 || *v != "a" || i == last {
			t.Fatal("stale or shared address")
		}
		*i, *flag, *s, *f, *v = 42, false, "x", 2.5, "b"
		if got := ixgotest.Invoke(t, inst, "read").Int(); got != 42 {
			t.Fatal(got)
		}
		if *ptr[5].(*int) != 11 || *ptr[6].(*int) != 12 {
			t.Fatal("detached scalar view")
		}
		for _, item := range ptr[7:] {
			if item != nil {
				t.Fatalf("unexpected pointer %T", item)
			}
		}
		last = i
	}
}

type valueLog []any

func (l *valueLog) Store(v any) { *l = append(*l, v) }

func TestWatchAny(t *testing.T) {
	var first, second valueLog
	var seen []x.AnyObserver
	var raw []any
	b := x.Bindings{
		"same": func(v, w any) bool { return v == w },
		"watch": x.HostSpec{GoFunc: (func(any))(nil), Invoke: func(f x.CallFrame) {
			var obs x.AnyObserver = &second
			if len(seen) == 0 {
				obs = &first
			}
			seen = append(seen, f.WatchAny(0, obs))
		}},
		"share": x.HostSpec{GoFunc: (func(any))(nil), Invoke: func(f x.CallFrame) { raw = append(raw, f.ScalarPointer(0)) }},
	}
	p := ixgotest.Compile(t, `
	type Field struct { Value any }
 func(f *Field) matches(v any)bool{return same(f.Value,v)}
	type Row struct { A,B,C Field }
	var r=Row{A:Field{10},B:Field{20}}
	func pair()(any,any){return 1,2}
	func run()bool{
		x,y:=&r.A.Value,&r.B.Value
		watch(x);watch(y)
		share(x)
		copy:=r; copy.A.Value=99
		*x,*y=*y,*x
		r.A.Value,r.B.Value=pair()
		share(&r.C.Value)
		watch(&r.C.Value)
		r=Row{B:Field{"b"},C:Field{30}}
		watch(&r.A.Value)
		share(&r.C.Value)
		var local any
		watch(&local);watch(&r);watch(nil);watch((*any)(nil))
		*x=42
		return r.A.matches(42) && r.B.matches("b") && r.C.matches(30) && r.A.Value==42 && *y=="b" && r.C.Value==30 && copy.B.Value==20 && r.A==(Field{42}) && r.C==(Field{30})
	}
	func read()any{return r.C.Value}
	`, b)
	q := ixgotest.Rebind(t, p, b)
	for _, prog := range []*x.Program{p, q} {
		for _, budget := range []int{1, x.DefaultBudget} {
			first, second, seen, raw = nil, nil, nil, nil
			i := ixgotest.New(t, prog)
			f := ixgotest.Bind(t, i, "run")
			f.Budget = budget
			v, err := f.Call()
			for n := 0; n < 1000 && err == x.ErrBudget; n++ {
				v, err = f.Resume()
			}
			if err != nil || !v.Bool() {
				t.Fatal(v, err)
			}
			if !slices.Equal(seen, []x.AnyObserver{&first, &second, nil, &first, nil, nil, nil, nil}) {
				t.Fatalf("observers %v", seen)
			}
			if !slices.Equal([]any(first), []any{10, 20, 1, nil, 42}) || !slices.Equal([]any(second), []any{20, 10, 2, "b"}) {
				t.Fatalf("updates %v %v", first, second)
			}
			if len(raw) != 3 || raw[0] != nil || raw[1] != raw[2] || *raw[1].(*any) != 30 {
				t.Fatalf("raw %v", raw)
			}
			*raw[1].(*any) = 31
			if got := ixgotest.Invoke(t, i, "read").Interface(); got != 31 {
				t.Fatal(got)
			}
		}
	}
}

func TestWatchValue(t *testing.T) {
	type token struct{ id int }
	var saved []*token
	var mixed *string
	b := x.Bindings{
		"makeToken": x.HostFunc[func(int) any](func(f x.CallFrame) { f.SetAny(0, token{f.Int(0)}) }),
		"watch": x.HostFunc[func(any)](func(f x.CallFrame) {
			saved = append(saved, x.WatchValue[token](f, 0))
		}),
		"other": x.HostFunc[func(any)](func(f x.CallFrame) { mixed = x.WatchValue[string](f, 0) }),
		"share": x.HostFunc[func(any)](func(f x.CallFrame) { f.ScalarPointer(0) }),
	}
	p := ixgotest.Compile(t, `
	type Field struct{ Value any }
	var original, copy, shared Field
	func setup() {
		watch(&original.Value)
		original.Value = makeToken(1)
		copy = original
		watch(&copy.Value)
		watch(&original.Value)
		other(&original.Value)
		share(&shared.Value)
		watch(&shared.Value)
		watch((*any)(nil))
		watch(&original)
	}
	func replace() {
		original = Field{makeToken(2)}
		copy.Value = nil
	}
	func reset() { original.Value = "unrelated" }
	`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		saved = nil
		mixed = new(string)
		inst := ixgotest.New(t, prog)
		ixgotest.Invoke(t, inst, "setup")
		if len(saved) != 6 || saved[0] == nil || saved[1] == nil || saved[0] == saved[1] || saved[2] != saved[0] ||
			saved[3] != nil || saved[4] != nil || saved[5] != nil || mixed != nil || saved[0].id != 1 || saved[1].id != 1 {
			t.Fatalf("unexpected watches %v and %v", saved, mixed)
		}
		ixgotest.Invoke(t, inst, "replace")
		if saved[0].id != 2 || saved[1].id != 0 {
			t.Fatal("stale mirror or shared copy")
		}
		ixgotest.Invoke(t, inst, "reset")
		if saved[0].id != 0 {
			t.Fatal("stale mirror after a type change")
		}
	}
}

// A class field can be observed before the first native pointer call.
// Replacing the field or its owner must keep both addresses valid.
func TestValuePointer(t *testing.T) {
	type count struct{ n int }
	unpack := func(v any) count { n, _ := v.(int); return count{n} }
	pack := func(c count) any { return c.n }
	var observed, saved *count
	b := x.Bindings{
		"watch": x.HostFunc[func(any)](func(f x.CallFrame) { observed = x.WatchValue[count](f, 0) }),
		"save":  x.HostFunc[func(any)](func(f x.CallFrame) { saved = x.ValuePointer(f, 0, unpack, pack) }),
	}
	p := ixgotest.Compile(t, `
	type Row struct{ N any }
	var r = Row{1}
	func setup() { watch(&r.N); save(&r.N) }
	func read() int { return r.N.(int) }
	func replace() { r = Row{3}; watch(&r.N) }
	func clear() { save((*any)(nil)) }
	`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "setup")
		if saved == nil || saved != observed || saved.n != 1 {
			t.Fatal("expected a shared typed field")
		}
		saved.n++
		if got := ixgotest.Invoke(t, i, "read").Int(); got != 2 {
			t.Fatal(got)
		}
		ixgotest.Invoke(t, i, "replace")
		if saved != observed || saved.n != 3 {
			t.Fatal("stale pointer after replacement")
		}
		ixgotest.Invoke(t, i, "clear")
		if saved != nil {
			t.Fatal("nil argument retained a pointer")
		}
	}
}

package host_test

import (
	"math"
	"reflect"
	"strconv"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

type HostID int
type HostRecord struct{ N int }

func (r *HostRecord) Read() int { return r.N }

func TestRegisteredTypeIdentity(t *testing.T) {
	checkHostResult(t, `import "example/host"
	type Other int
	func run()int{
		v,ok:=host.Echo(host.ID(42)).(host.ID)
		if !ok{return -1}
		if _,ok:=host.Echo(v).(Other);ok{return -2}
		r,ok:=host.Echo(host.Record{N:int(v)}).(host.Record)
		if !ok{return -3}
		return r.N
	}`, x.Bindings{
		"example/host.ID":     reflect.TypeFor[HostID](),
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Echo": func(a any) any {
			switch a.(type) {
			case HostID, HostRecord:
				return a
			}
			t.Fatalf("unexpected %T", a)
			return nil
		},
	}, 42)
}

func TestRegisteredContainers(t *testing.T) {
	checkHostResult(t, `import "example/host"
	func run() int {
		s:=[]host.ID{20}
		m:=map[string]host.ID{"a":20}
		if !host.Change(s,m){return -1}
		return int(s[0]+m["a"])
	}`, x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"example/host.Change": func(a, b any) bool {
			a.([]HostID)[0]++
			b.(map[string]HostID)["a"]++
			return true
		},
	}, 42)
}

func TestNamedScalarSequences(t *testing.T) {
	type Byte uint8
	type Large uint64
	type Float float32
	type Label string
	type Flag bool
	type Ratio float64
	type Complex complex128
	checkNamedSequence(t, HostID(-42), nil)
	checkNamedSequence(t, Byte(255), nil)
	checkNamedSequence(t, Label("abc"), nil)
	checkNamedSequence(t, Flag(true), nil)
	checkNamedSequence(t, Ratio(-0.5), nil)
	checkNamedSequence(t, Complex(1+2i), nil)
	if strconv.IntSize == 64 {
		checkNamedSequence(t, Large(math.MaxUint64), nil)
	}
	const nan = 0x7f800001 // A float64 round trip would quiet this signaling NaN.
	checkNamedSequence(t, Float(math.Float32frombits(nan)), func(f Float) bool {
		return math.Float32bits(float32(f)) == nan
	})
}

func checkNamedSequence[T comparable](t *testing.T, want T, match func(T) bool) {
	t.Helper()
	if match == nil {
		match = func(got T) bool { return got == want }
	}
	var zero T
	checkHostResult(t, `import "example/host"
	func run() int {
		var a [2]host.T
		s := make([]host.T, 2)
		host.Touch(&a, s)
		if !host.Touch(&a, s) { return -1 }
		return 42
	}`, x.Bindings{
		"example/host.T": reflect.TypeFor[T](),
		"example/host.Touch": func(a, b any) bool {
			x, y := a.(*[2]T), b.([]T)
			ok := x[0] == zero && y[0] == zero && match(x[1]) && match(y[1])
			x[1], y[1] = want, want
			return ok
		},
	}, 42)
}

func TestVariadicNativeArgs(t *testing.T) {
	checkHostResult(t, `func run()int{
		v:=struct{N int}{41}
		update(&v,&v.N,&v.N)
		return v.N
	}`, x.Bindings{
		"update": x.HostFunc[func(...any)](func(f x.CallFrame) {
			err := f.WithNativeArgs(0, func(v []any) error {
				if v[1] != v[2] || reflect.ValueOf(v[0]).Elem().Field(0).Addr().Interface() != v[1] {
					t.Fatal("detached field")
				}
				*v[1].(*int)++
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}),
	}, 42)
}

// A full slice expression can hide a shared suffix until append.
func TestNativeSliceWindows(t *testing.T) {
	checkHostResult(t, `import "example/host"
	func run()int{
		x:=[]host.ID{0,39,0,1}
		m:=map[string][]host.ID{"tail": x[1:3:3]}
		if !host.Apply(x[:1:3],m,x[2:2],x[:0:0],[]host.ID(nil)){return -1}
		return int(x[1]+x[2]+x[3])
	}`, x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"example/host.Apply": x.HostFunc[func(...any) bool](func(f x.CallFrame) {
			err := f.WithNativeArgs(0, func(xs []any) error {
				head := xs[0].([]HostID)
				middle := xs[1].(map[string][]HostID)["tail"]
				end := xs[2].([]HostID)
				middle[0]++
				end = append(end, 1)
				f.SetBool(0, len(end) == 1 && cap(head) == 3 && head[:3][1] == 40 && middle[1] == 1 &&
					xs[3].([]HostID) != nil && xs[4].([]HostID) == nil)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}),
	}, 42)
}

func TestSliceWindowPanic(t *testing.T) {
	checkHostResult(t, `type Item struct{N int}
	func update(x []Item){
		defer func(){recover()}()
		fail(x[1:],x[:1:2])
	}
	func run()int{x:=[]Item{{},{40}};update(x);return x[1].N}`,
		x.Bindings{"fail": func(a, b any) bool {
			x, y := a.([]struct{ N int }), b.([]struct{ N int })
			x[0].N++
			y[:2][1].N++
			panic("after update")
		}}, 42)
}

func TestSliceElementAliases(t *testing.T) {
	inspect := func(check func(a, b, c any) bool) x.HostSpec {
		return x.HostFunc[func(...any) bool](func(f x.CallFrame) {
			if err := f.WithNativeArgs(0, func(args []any) error {
				f.SetBool(0, check(args[0], args[1], args[2]))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	checkHostResult(t, `import "example/host"
	func run()int{
		v:=[]host.ID{0,1}
		a:=[]any{v[1:]}
		if !host.Change(v,&v[1],a){return -1}
		a[0].([]host.ID)[0]++
		return int(v[1])
	}`, x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"example/host.Change": inspect(func(x, y, z any) bool {
			a, b, p := x.([]HostID), z.([]any)[0].([]HostID), y.(*HostID)
			*p = 40
			b[0]++
			return &a[1] == p && &b[0] == p
		}),
	}, 42)
	checkHostResult(t, `import "example/host"
	func run()int{
		s:=[]host.Record{{0},{1}}
		if !host.Touch(&s[1].N,s,&s[1]){return -1}
		return s[1].N
	}`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Touch": inspect(func(field, all, elem any) bool {
			v, p := all.([]HostRecord), elem.(*HostRecord)
			p.N = 40
			v[1].N += 2
			return &v[1] == p && field == &p.N
		}),
	}, 42)
}

func TestNewSliceWindows(t *testing.T) {
	checkHostResult(t, `import "example/host"
	func run()int{
		var a,b []host.ID
		publish(&b,&a)
		if len(a)!=1||cap(a)!=3||len(b)!=2||cap(b)!=4{return -1}
		a=append(a,39)
		return int(b[0]+b[:4][3])
	}`, x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"publish": func(y, x any) bool {
			s := []HostID{0, 1, 0, 0, 3}
			*x.(*[]HostID) = s[:1:3]
			*y.(*[]HostID) = s[1:3]
			return true
		},
	}, 42)
}

func TestCyclicSliceWindows(t *testing.T) {
	checkHostResult(t, `type Row struct{ Items []any; N int }
	func run()int{
		s:=[]Row{{nil,40}}
		s[0].Items=[]any{s}
		if !visit(s,s[0].Items){return -1}
		s[0].Items[0].([]Row)[0].N++
		return s[0].N
	}`, x.Bindings{"visit": func(x, y any) bool {
		type row = struct {
			Items []any
			N     int
		}
		s := x.([]row)
		back := s[0].Items[0].([]row)
		back[0].N++
		return &back[0] == &s[0] && &s[0].Items[0] == &y.([]any)[0]
	}}, 42)
}

func TestNamedInterfaceKeys(t *testing.T) {
	checkHostResult(t, `import "example/host"
	func run() int {
		type ID int
		v:=host.Value()
		id:=host.ID(42)
		if v!=id||id!=v||v==ID(42)||v==42{return -1}
		m:=map[any]int{id:1}
		m[v]++
		if m[id]!=2||len(m)!=1{return -2}
		b:=host.Point()
		p:=host.Record{N:42}
		if p!=b||b!=p{return -3}
		m[b]=42
		return m[p]
	}`, x.Bindings{
		"example/host.ID":     reflect.TypeFor[HostID](),
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Value":  x.HostFunc[func() any](func(f x.CallFrame) { f.SetAny(0, HostID(42)) }),
		"example/host.Point":  x.HostFunc[func() any](func(f x.CallFrame) { f.SetAny(0, HostRecord{N: 42}) }),
	}, 42)
}

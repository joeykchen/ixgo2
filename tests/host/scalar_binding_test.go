package host_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScalarBinding(t *testing.T) {
	const src = `package time
 type Weekday int
 type Day = Weekday
 type Month int
 type Plain int
 var G Day = 5
 func One(i int) Day { return Day(i+1) }
 func Pair() (Weekday, int, Day, Month, Plain) { return 1,2,3,4,5 }
 func Boxed() any { return Day(2) }
 func Unbox(x any) Day { return x.(Day) }
 func Echo(x int) int { return x }
 func Unpack(xs ...any) Day {return xs[0].(Day)}
 func Store(v Day) { G=v }
 func Callback() func() Month { return func() Month{return 6} }
 `
	typ := reflect.TypeFor[time.Weekday]()
	months := reflect.TypeFor[time.Month]()
	calls := map[string]int{}
	opt := compiler.Options{ScalarType: func(pkg, name string, base reflect.Type) reflect.Type {
		if pkg != "time" || base != reflect.TypeFor[int]() {
			t.Fatal(pkg, name, base)
		}
		calls[name]++
		switch name {
		case "Weekday":
			return typ
		case "Month":
			return months
		}
		return nil
	}}
	p, e := opt.CompileFiles(map[string]string{"main.go": src}, nil)
	if e != nil {
		t.Fatal(e)
	}
	inst := ixgotest.New(t, p)
	one := ixgotest.Bind(t, inst, "One")
	val := ixgotest.Call(t, one, x.Int(2))
	if val.Int() != 3 || val.Type() != "time.Weekday" || val.Interface() != time.Wednesday {
		t.Fatal(val)
	}
	if got := ixgotest.Invoke(t, inst, "Echo", val); got.Interface() != 3 {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, inst, "Pair").Interface(); !reflect.DeepEqual(got, []any{time.Monday, 2, time.Wednesday, time.April, 5}) {
		t.Fatal(got)
	}
	boxed := ixgotest.Invoke(t, inst, "Boxed")
	if boxed.Interface() != time.Tuesday || boxed.Type() != "any" {
		t.Fatal(boxed)
	}
	if got := ixgotest.Invoke(t, inst, "Unbox", boxed); got.Interface() != time.Tuesday {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, inst, "Unpack", boxed); got.Interface() != time.Tuesday {
		t.Fatal(got)
	}
	ixgotest.Invoke(t, inst, "Store", val)
	if g, ok := inst.Global("G"); !ok || g.Interface() != time.Wednesday {
		t.Fatal(g)
	}
	if e := inst.SetGlobal("G", val); e != nil {
		t.Fatal(e)
	}
	if g, ok := inst.Global("G"); !ok || g.Interface() != time.Wednesday {
		t.Fatal(g)
	}
	cb := ixgotest.Invoke(t, inst, "Callback").Func()
	if got := ixgotest.Call(t, cb); got.Interface() != time.June {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(calls, map[string]int{"Weekday": 1, "Month": 1, "Plain": 1}) {
		t.Fatal(calls)
	}
	one.Budget = 1
	v, err := one.Call(x.Int(5))
	for errors.Is(err, x.ErrBudget) {
		v, err = one.Resume()
	}
	if err != nil || v.Interface() != time.Saturday {
		t.Fatal(v, err)
	}
	p, e = compiler.Compile("main.go", src, nil)
	if e != nil {
		t.Fatal(e)
	}
	if plain := ixgotest.Run(t, p, "One", x.Int(2)); plain.Interface() != 3 || plain.Type() != "int" {
		t.Fatal(plain)
	}
}

func TestScalarBindingMethods(t *testing.T) {
	const src = `package time
 type Weekday int
 func (x Weekday) Next() Weekday {return x+1}
 func Boxed() any { return Weekday(1) }
 func Direct() Weekday { return 1 }
 `
	opt := compiler.Options{ExposeMethods: true, ScalarType: func(pkg, name string, base reflect.Type) reflect.Type { return reflect.TypeFor[time.Weekday]() }}
	p, err := opt.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	inst := ixgotest.New(t, p)
	v := ixgotest.Invoke(t, inst, "Boxed")
	m, e := inst.BindMethod(v.Interface(), "Next")
	if e != nil {
		t.Fatal(e)
	}
	if got := ixgotest.Call(t, m.Func()); got.Interface() != time.Tuesday {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, inst, "Direct"); got.Interface() != time.Monday {
		t.Fatal(got)
	}
}

func TestScalarBindingInvalid(t *testing.T) {
	for _, tc := range []struct {
		pkg, decl string
		typ       reflect.Type
	}{
		{"time", "Weekday int", reflect.TypeFor[time.Month]()},
		{"time", "Weekday int", reflect.TypeFor[int]()},
		{"time", "Weekday uint", reflect.TypeFor[time.Weekday]()},
		{"main", "Weekday int", reflect.TypeFor[time.Weekday]()},
		{"time", "Weekday int", nil},
	} {
		opt := compiler.Options{ScalarType: func(string, string, reflect.Type) reflect.Type {
			if tc.typ == nil {
				panic("binding error")
			}
			return tc.typ
		}}
		_, err := opt.CompileFiles(map[string]string{"main.go": "package " + tc.pkg + ";type " + tc.decl + ";func Day()Weekday{return 0}"}, nil)
		if err == nil || !strings.Contains(err.Error(), "scalar") {
			t.Fatal(tc, err)
		}
	}
}

func TestScalarBindingNoLeak(t *testing.T) {
	const src = `package time
 type Duration int64
 func Get() Duration{return 42}
 func Echo(v int64) int64{return v}
 func Pack(a int64)(int64,Duration){return a,Duration(a)}
 var V int64
 `
	opt := compiler.Options{ScalarType: func(string, string, reflect.Type) reflect.Type { return reflect.TypeFor[time.Duration]() }}
	p, err := opt.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	inst := ixgotest.New(t, p)
	v := ixgotest.Invoke(t, inst, "Get")
	if v.Int64() != 42 || v.Interface() != time.Duration(42) {
		t.Fatal(v)
	}
	if got := ixgotest.Invoke(t, inst, "Echo", v); got.Interface() != int64(42) {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, inst, "Pack", v).Interface(); !reflect.DeepEqual(got, []any{int64(42), time.Duration(42)}) {
		t.Fatal(got)
	}
	if err := inst.SetGlobal("V", v); err != nil {
		t.Fatal(err)
	}
	if got, _ := inst.Global("V"); got.Interface() != int64(42) {
		t.Fatal(got)
	}
}

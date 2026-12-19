package host_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostMethodLookup(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
        type counter[T ~int] struct { n T }
        func(c counter[T]) Add(n T) T {c.n+=n; return c.n}
        func(c *counter[T]) Update(n T) T {c.n+=n; return c.n}
        type wrapper struct{counter[int]}
        func Value()any { return wrapper{counter[int]{40}} }
        func Pointer()any { return &wrapper{counter[int]{10}} }
        func Apply(f func(int)int)int {return f(2)}
        func Wrong(f func(string)int)int {return f("")}
    `)
	checkHostMethodLookup(t, p)
	checkHostMethodLookup(t, ixgotest.RoundTrip(t, p))
}

func checkHostMethodLookup(t *testing.T, p *x.Program) {
	t.Helper()
	i := ixgotest.New(t, p)
	value := ixgotest.Invoke(t, i, "Value").Interface()
	if _, err := i.BindMethod(value, "Update"); err == nil {
		t.Fatal("value exposed pointer receiver")
	}
	add, err := i.BindMethod(value, "Add")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := ixgotest.Call(t, add.Func(), x.Int(2)).Int(); got != 42 {
			t.Fatal(got)
		}
	}
	if got := ixgotest.Invoke(t, i, "Apply", add).Int(); got != 42 {
		t.Fatal(got)
	}
	if _, err := ixgotest.Bind(t, i, "Wrong").Call(add); err == nil {
		t.Fatal("accepted mismatched callback")
	}
	ptr := ixgotest.Invoke(t, i, "Pointer").Interface()
	update, err := i.BindMethod(ptr, "Update")
	if err != nil {
		t.Fatal(err)
	}
	f := update.Func()
	f.Budget = 1
	if _, err := f.Call(x.Int(1)); !errors.Is(err, x.ErrBudget) {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	f.Budget = x.DefaultBudget
	if got := ixgotest.Call(t, f, x.Int(30)).Int(); got != 40 {
		t.Fatal(got)
	}
	if got := ixgotest.Invoke(t, i, "Apply", update).Int(); got != 42 {
		t.Fatal(got)
	}
}

func TestHostMethodGuards(t *testing.T) {
	const src = `
        type box struct{}
        func(box) private(){}
        func(box) Public(){}
        func(box) Unsafe() box {return box{}}
        func New()any{return box{}}
        func Store()[]any{return []any{box{}}}
        func Echo(x any)any{return x}
    `
	plain := ixgotest.New(t, ixgotest.Compile(t, src, nil))
	if _, err := ixgotest.Bind(t, plain, "New").Call(); err == nil {
		t.Fatal("default host boundary changed")
	}
	if _, err := plain.BindMethod(ixgotest.Invoke(t, plain, "Store").Anys()[0], "Public"); err == nil {
		t.Fatal("implicit method exposure")
	}
	p := ixgotest.CompileMethods(t, src)
	i, j := ixgotest.New(t, p), ixgotest.New(t, p)
	obj := ixgotest.Invoke(t, i, "New").Interface()
	if _, err := j.BindMethod(obj, "Public"); err == nil {
		t.Fatal("foreign receiver")
	}
	if _, err := ixgotest.Bind(t, j, "Echo").Call(x.Any(obj)); err == nil {
		t.Fatal("foreign receiver returned")
	}
	for _, name := range []string{"private", "Missing", "Unsafe"} {
		if _, err := i.BindMethod(obj, name); err == nil {
			t.Fatal("unexpected method", name)
		}
	}
	typ := reflect.TypeOf(obj)
	for _, bad := range []any{nil, 1, reflect.Zero(typ).Interface(), reflect.New(typ.Elem()).Interface()} {
		if _, err := i.BindMethod(bad, "Public"); err == nil {
			t.Fatal("invalid receiver")
		}
	}
}

func TestHostAndScriptMethodLookup(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
        import "reflect"
        type box int
        func(b box) Pair(x ...int)(int,int){ return int(b),len(x) }
        func New()any{return box(40)}
        func Call(b any)int{
            pair:=reflect.ValueOf(b).MethodByName("Pair").Interface().(func(...int)(int,int))
            x,y:=pair(1,2)
            return x+y
        }
    `)
	i := ixgotest.New(t, p)
	obj := ixgotest.Invoke(t, i, "New")
	pair, err := i.BindMethod(obj.Interface(), "Pair")
	if err != nil {
		t.Fatal(err)
	}
	got := ixgotest.Call(t, pair.Func(), x.Int(1), x.Int(2)).Results()
	if len(got) != 2 || got[0].Int() != 40 || got[1].Int() != 2 {
		t.Fatal(got)
	}
	if n := ixgotest.Invoke(t, i, "Call", obj).Int(); n != 42 {
		t.Fatal(n)
	}
}

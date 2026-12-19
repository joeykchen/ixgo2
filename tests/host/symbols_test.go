package host_test

import (
	"go/constant"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestNamedReceivers(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 type T int
 type Alias = T
 func(t T) Add(n int)int{return int(t)+n}
 func(t *T) Inc(n int)int{*t+=T(n);return int(*t)}
 type Wrapped struct{ T }
 type Box[T any]struct{ N T }
 func(v Box[T]) Get()T{return v.N}
 type IntBox = Box[int]
 const Big = 1<<100
 `)
	checkNamedReceivers(t, p)
	checkNamedReceivers(t, ixgotest.RoundTrip(t, p))
}

func checkNamedReceivers(t *testing.T, p *x.Program) {
	t.Helper()
	i := ixgotest.New(t, p)
	typ, ok := p.Type("Alias")
	if !ok || typ.Name() != "T" || typ.PkgPath() != "main" {
		t.Fatal(typ)
	}
	big, ok := p.Const("Big")
	if !ok || constant.BitLen(big) != 101 {
		t.Fatal(big)
	}
	for _, tc := range []struct {
		name, method string
		input        x.Value
	}{
		{"Alias", "Add", x.Int(40)},
		{"*T", "Add", x.Int(40)},
		{"Wrapped", "Add", x.Record(x.Int(40))},
		{"*Wrapped", "Inc", x.Record(x.Int(40))},
	} {
		obj, err := i.Named(tc.name, tc.input)
		if err != nil {
			t.Fatal(err)
		}
		m, err := i.BindMethod(obj.Interface(), tc.method)
		if err != nil {
			t.Fatal(err)
		}
		if n := ixgotest.Call(t, m.Func(), x.Int(2)).Int(); n != 42 {
			t.Fatal(tc.name, n)
		}
	}
	if _, ok := p.Type("Box"); ok {
		t.Fatal("uninstantiated type")
	}
	box, err := i.Named("IntBox", x.Record(x.Int(42)))
	if err != nil {
		t.Fatal(err)
	}
	get, err := i.BindMethod(box.Interface(), "Get")
	if err != nil {
		t.Fatal(err)
	}
	if n := ixgotest.Call(t, get.Func()).Int(); n != 42 {
		t.Fatal(n)
	}
	for _, bad := range []x.Value{x.Int(1), x.Record(), x.Record(x.String("bad")), x.Record(x.Int(1), x.Int(2))} {
		if _, err := i.Named("Wrapped", bad); err == nil {
			t.Fatal("accepted invalid record", bad)
		}
	}
}

func TestFindMethodIdentity(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 type T int
 type Alias = int
 func(t T) Sum(xs []Alias)int{return int(t)+xs[0]}
 func(t T) Apply(f func(n Alias) Alias)int{return f(int(t))}
  func(t T) Add(n int)int{return int(t)+n}
 `)
	checkFindMethodIdentity(t, p)
	checkFindMethodIdentity(t, ixgotest.RoundTrip(t, p))
}

func checkFindMethodIdentity(t *testing.T, p *x.Program) {
	t.Helper()
	i := ixgotest.New(t, p)
	recv, err := i.Named("T", x.Int(40))
	if err != nil {
		t.Fatal(err)
	}
	query := func(path, name, method string, arg types.Type) *types.Func {
		pkg := types.NewPackage(path, "main")
		typ := types.NewNamed(types.NewTypeName(0, pkg, name, nil), types.Typ[types.Int], nil)
		recv := types.NewVar(0, pkg, "receiver", typ)
		params := types.NewTuple(types.NewParam(0, pkg, "other", arg))
		result := types.NewTuple(types.NewParam(0, pkg, "out", types.Typ[types.Int]))
		return types.NewFunc(0, pkg, method, types.NewSignatureType(recv, nil, nil, params, result, false))
	}
	integer := types.Typ[types.Int]
	q := query("main", "T", "Add", integer)
	m, err := compiler.FindMethod(i, recv.Interface(), q)
	if err != nil {
		t.Fatal(err)
	}
	if n := ixgotest.Call(t, m.Func(), x.Int(2)).Int(); n != 42 {
		t.Fatal(n)
	}
	sum, err := compiler.FindMethod(i, recv.Interface(), query("main", "T", "Sum", types.NewSlice(integer)))
	if err != nil {
		t.Fatal(err)
	}
	if n := ixgotest.Call(t, sum.Func(), x.Ints([]int{2})).Int(); n != 42 {
		t.Fatal(n)
	}
	arg := types.NewTuple(types.NewParam(0, nil, "", integer))
	fn := types.NewSignatureType(nil, nil, nil, arg, arg, false)
	if _, err := compiler.FindMethod(i, recv.Interface(), query("main", "T", "Apply", fn)); err != nil {
		t.Fatal(err)
	}
	for _, other := range []*types.Func{
		nil, new(types.Func),
		query("main", "T", "Sum", types.NewSlice(types.Typ[types.Uint])),
		query("other", "T", "Add", integer),
		query("main", "Other", "Add", integer),
		query("main", "T", "add", integer),
		query("main", "T", "Add", types.Typ[types.String]),
	} {
		if _, err := compiler.FindMethod(i, recv.Interface(), other); err == nil {
			t.Fatal("accepted non-matching declaration", other)
		}
	}
	j := ixgotest.New(t, p)
	if _, err := compiler.FindMethod(j, recv.Interface(), q); err == nil {
		t.Fatal("foreign receiver")
	}
}

func TestNamedOptIn(t *testing.T) {
	const src = `type Foo int;const K=7;func(Foo) M(){}`
	p := ixgotest.Compile(t, src, nil)
	if _, ok := p.Const("K"); ok {
		t.Fatal("unexpected metadata")
	}
	if _, ok := p.Type("Foo"); ok {
		t.Fatal("unexpected metadata")
	}
	i := ixgotest.New(t, p)
	if _, err := i.Named("Foo", x.Int(3)); err == nil {
		t.Fatal("unexpected exposure")
	}
}

func TestNamedEmptyFields(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 type Marker struct{}
 type Alias=Marker
 func (Marker) Value() int{return 42}
 type T struct{ Alias; N int; Empty struct{} }
 func(t *T) Add(n int)int{ t.N+=n;return t.N }
 type Child struct{ V int }
 type Nested struct{ Child }
 type Ptr struct{ *Marker }
 `)
	i := ixgotest.New(t, p)
	for _, name := range []string{"T", "*T"} {
		obj, err := i.Named(name, x.Record(x.Record(), x.Int(40), x.Record()))
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.BindMethod(obj.Interface(), "Value")
		if err != nil || ixgotest.Call(t, f.Func()).Int() != 42 {
			t.Fatal("promoted method", name, err)
		}
		if _, ok := i.ReceiverField(obj.Interface(), "Alias"); ok {
			t.Fatal("exported non-scalar")
		}
		if name == "*T" {
			add, err := i.BindMethod(obj.Interface(), "Add")
			if err != nil || ixgotest.Call(t, add.Func(), x.Int(2)).Int() != 42 {
				t.Fatal("add", err)
			}
			v, ok := i.ReceiverField(obj.Interface(), "N")
			if !ok || v.Int() != 42 {
				t.Fatal("wrong field offset")
			}
		}
	}
	for _, bad := range []x.Value{x.Int(0), x.Record(x.Int(1)), x.Value{}} {
		if _, err := i.Named("T", x.Record(bad, x.Int(0), x.Record())); err == nil {
			t.Fatal("invalid empty field accepted")
		}
	}
	for _, name := range []string{"Nested", "Ptr"} {
		if _, ok := p.Type(name); ok {
			t.Fatal("unexpected expansion", name)
		}
	}
}

package host

import (
	"reflect"
	"testing"
)

func TestLayout(t *testing.T) {
	slot := func(t reflect.Type) (reflect.Kind, bool) { return t.Kind(), t.Kind() != reflect.Array }
	fn := reflect.TypeFor[func(int, func(bool) (int, string)) bool]()
	p, err := LayoutFor(fn, Static, slot)
	if err != nil {
		t.Fatal(err)
	}
	cb := p.Callbacks[1]
	if p.Exchange != 2 || p.Type != fn || p.In[0] != reflect.Int || p.Out[0] != reflect.Bool || cb == nil || cb.Type != fn.In(1) || cb.Out[1] != reflect.String {
		t.Fatalf("layout: %+v, callback: %+v", p, cb)
	}
	p.In = append(p.In, reflect.Uint)
	cb.In = append(cb.In, reflect.Float64)
	if p.Out[0] != reflect.Bool || cb.Out[0] != reflect.Int {
		t.Fatal("appending inputs changed output kinds")
	}
	factory := reflect.TypeFor[func() func(int) bool]()
	result, err := LayoutFor(factory, Reflected, slot)
	if err != nil || result.Functions[0] == nil || result.Functions[0].Type != factory.Out(0) {
		t.Fatalf("factory: %+v, %v", result, err)
	}
	for _, tt := range []struct {
		fn   reflect.Type
		mode Mode
	}{
		{factory, Static},
		{fn, Callback},
		{reflect.TypeFor[func(func()) func()](), Reflected},
		{reflect.TypeFor[func(func([1]int))](), Reflected},
		{reflect.TypeFor[func() func(chan int)](), Reflected},
	} {
		if _, err := LayoutFor(tt.fn, tt.mode, slot); err == nil {
			t.Errorf("accepted %v in mode %v", tt.fn, tt.mode)
		}
	}
}

func TestLayoutValidatesCallbackFields(t *testing.T) {
	fn := reflect.TypeFor[func(func(Row))]()
	slot := func(t reflect.Type) (reflect.Kind, bool) { return t.Kind(), true }
	p, err := LayoutFor(fn, Static, slot)
	if err != nil || p.Callbacks[0] == nil || len(p.Callbacks[0].Fields[0]) != 1 || p.Callbacks[0].Fields[0][0] != reflect.Int {
		t.Fatalf("record layout %v, %v", p, err)
	}
	rejectInt := func(t reflect.Type) (reflect.Kind, bool) { return t.Kind(), t.Kind() != reflect.Int }
	if _, err := LayoutFor(fn, Static, rejectInt); err == nil {
		t.Fatal("accepted an unsupported callback field")
	}
}

func TestMethodBindings(t *testing.T) {
	type method int
	const path = "example.org/x.y"
	b := map[string]any{
		path + ".(*Row).M":         method(1),
		path + ".Row.N":            method(2),
		"(" + path + ".Row).Other": 3,
	}
	if err := CheckMethods[method](b); err != nil {
		t.Fatal(err)
	}
	if pkg, selector := SplitMethod(path + ".(*Row).M"); pkg != path || selector != "(*Row).M" {
		t.Fatal(pkg, selector)
	}
	for _, key := range []string{"(*" + path + ".Row).M", path + ".(Row).N", "(" + path + ".Row).N", path + "._.M", path + ".Row.private"} {
		if err := CheckMethods[method](map[string]any{key: method(1)}); err == nil {
			t.Errorf("accepted %q", key)
		}
	}
}

func TestResolveTypesSkipsOrdinaryBindings(t *testing.T) {
	bindings := map[string]any{"Read": func() {}, "Max": 42, "Title": "demo"}
	if n := testing.AllocsPerRun(100, func() {
		ResolveTypes(bindings, nil, nil)
	}); n != 0 {
		t.Fatalf("scanning ordinary symbols allocated %v times", n)
	}
	v := ValueType{Type: reflect.TypeFor[Counter]()}
	bindings["A"], bindings["B"] = v, v
	values := ResolveTypes(bindings, nil, nil).Values
	for _, name := range []string{"A", "B"} {
		if got := values[name]; got == nil || got.Key != name || got.Type != v.Type {
			t.Fatalf("adapter for %q = %+v", name, got)
		}
	}
}

func TestBindingTypes(t *testing.T) {
	type Empty struct{}
	empty, id := reflect.TypeFor[Empty](), reflect.TypeFor[ID]()
	types := ResolveTypes(map[string]any{"blank": empty, "id": id}, nil, nil)
	if got, err := types.Resolve(empty.PkgPath(), empty.Name(), nil, []reflect.StructField{}); err != nil || got != empty {
		t.Fatal(got, err)
	}
	if got, err := types.Resolve(id.PkgPath(), id.Name(), reflect.TypeFor[int](), nil); err != nil || got != id {
		t.Fatal(got, err)
	}
	if _, err := types.Resolve(empty.PkgPath(), empty.Name(), nil, []reflect.StructField{{Name: "X", Type: id}}); err == nil {
		t.Fatal("accepted mismatched field count")
	}
}

type Counter struct{ N int }

func (c Counter) Count() int { return c.N }
func (c *Counter) Reset()    { c.N = 0 }

func TestContractReceivers(t *testing.T) {
	type contract interface {
		Count() int
		Reset()
	}
	typ := reflect.TypeFor[Counter]()
	bindings := map[string]any{"Counter": typ, "Row": reflect.TypeFor[Row]()}
	if ContractMethods(bindings) != nil {
		t.Fatal("exposed methods without a contract")
	}
	bindings["Contract"] = reflect.TypeFor[contract]()
	collect := func() { ContractMethods(bindings) }
	before := testing.AllocsPerRun(20, collect)
	bindings["OtherCounter"] = typ
	bindings["OtherContract"] = bindings["Contract"]
	if after := testing.AllocsPerRun(20, collect); after > before {
		t.Fatalf("aliases increased method collection from %v to %v allocations", before, after)
	}
	methods := ContractMethods(bindings)
	prefix := "#" + typ.PkgPath() + ".Counter."
	if len(methods) != 2 || methods[prefix+"Count"].Type != reflect.TypeOf(Counter.Count) || methods[prefix+"Reset"].Type != reflect.TypeOf((*Counter).Reset) {
		t.Fatal(methods)
	}
}

func TestTableSignature(t *testing.T) {
	type Add func(int, int) int
	typ := reflect.TypeFor[Add]()
	if got := TableSignature(typ, "Add", typ.PkgPath()); got != reflect.TypeFor[func(int, int) int]() {
		t.Fatal(got)
	}
	if TableSignature(typ, "Add", "other") != nil || TableSignature(typ, "", "") != nil || TableSignature(reflect.TypeFor[func(...int)](), "", "") != nil {
		t.Fatal("accepted incompatible table signature")
	}
}

func BenchmarkLayoutFor(b *testing.B) {
	slot := func(t reflect.Type) (reflect.Kind, bool) { return t.Kind(), true }
	for _, tc := range []struct {
		name string
		sig  reflect.Type
	}{
		{"ordinary", reflect.TypeFor[func(any, int, string) (bool, error)]()},
		{"callback", reflect.TypeFor[func(string, func(int, bool) (bool, error)) bool]()},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := LayoutFor(tc.sig, Static, slot); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestResolveBindingValues(t *testing.T) {
	b := map[string]any{"a": ValueType{}, "b": ValueType{}, "other": 1}
	got := ResolveTypes(b, nil, nil).Values
	if len(got) != 2 || got["a"].Key != "a" || got["b"].Key != "b" || b["a"].(ValueType).Key != "" {
		t.Fatal("value declarations must be independent of the input and each other", got)
	}
	delete(b, "a")
	delete(b, "b")
	if n := testing.AllocsPerRun(20, func() { ResolveTypes(b, nil, nil) }); n != 0 {
		t.Fatalf("unrelated bindings allocated %g objects", n)
	}
}

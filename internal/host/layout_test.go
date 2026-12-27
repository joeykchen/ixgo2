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

func TestMethodBindings(t *testing.T) {
	type method int
	const path = "example.org/x.y"
	b := map[string]any{
		"(*" + path + ".Row).M":    method(1),
		path + ".(Row).N":          method(2),
		"(" + path + ".Row).Other": 3,
	}
	normalized, err := NormalizeMethods[method](b)
	if err != nil || normalized[path+".(*Row).M"] != method(1) || normalized[path+".Row.N"] != method(2) || normalized["("+path+".Row).Other"] != 3 {
		t.Fatal(normalized, err)
	}
	if pkg, selector := SplitMethod(path + ".(*Row).M"); pkg != path || selector != "(*Row).M" {
		t.Fatal(pkg, selector)
	}
	b[path+".Row.N"] = method(3)
	if _, err := NormalizeMethods[method](b); err == nil {
		t.Fatal("accepted duplicate spellings or modified original map")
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

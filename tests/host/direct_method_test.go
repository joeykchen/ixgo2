package host_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const counterPkg = "test.example/sequence"
const counterSource = `package sequence
type Number int
func (n Number) Read() int { return int(n) }
func (n *Number) Add(i int) int { *n += Number(i); return int(*n) }
type Buffer struct { Data chan int; Total int }
func (b *Buffer) Send(v int) { b.Data <- v }
`

func runDirect(t *testing.T, p *x.Program, want int) {
	t.Helper()
	f := ixgotest.Func(t, p, "run")
	for _, budget := range []int{x.DefaultBudget, 1} {
		f.Budget = budget
		v, err := f.Call()
		for i := 0; errors.Is(err, x.ErrBudget) && i < 1000; i++ {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != want {
			t.Fatalf("budget %d: got %v, %v want %d", budget, v, err, want)
		}
	}
}

func readWithOffset(n int) x.DirectMethod {
	return func(c x.MethodCall) x.Value { return x.Int(c.Receiver().Int() + n) }
}

func TestDirectMethodSelectors(t *testing.T) {
	const source = `import s "test.example/sequence"
    type reader interface{Read() int}
    type local int
    func (x local) Read()int{return int(x)}
    func read(i reader)int{return i.Read()}
    func run()int{
        n:=s.Number(3)
        if n.Read()!=13 || s.Number.Read(n)!=13 || (*s.Number).Read(&n)!=23 { panic("static") }
        if read(n)!=13 || read(&n)!=23 || read(local(5))!=5 { panic("dynamic") }
        saved:=n.Read
        method:=s.Number.Read
        var i reader=n
        other:=i.Read
        return saved()+method(n)+other()
    }`
	hosts := x.Bindings{
		counterPkg:                     x.SourcePackage{"n.go": counterSource},
		counterPkg + ".Number.Read":    readWithOffset(10),
		counterPkg + ".(*Number).Read": readWithOffset(20),
	}
	p := ixgotest.Compile(t, source, hosts)
	if len(hosts) != 3 {
		t.Fatal("modified caller bindings")
	}
	hosts[counterPkg+".Number.Read"] = readWithOffset(100)
	runDirect(t, p, 9)
}

func twiceNumber(c x.MethodCall) x.Value {
	if c.Nil() {
		return x.Int(-1)
	}
	c.SetReceiver(x.Int(c.Receiver().Int() + 2*c.Arg(0).Int()))
	return c.Receiver()
}

func TestDirectMethodReceiver(t *testing.T) {
	p := ixgotest.Compile(t, `import s "test.example/sequence"
    type adder interface { Add(int) int }
    func add(v adder) int { return v.Add(3) }
    func run()int{
        var zero *s.Number
        if zero.Add(1)!=-1 || add(zero)!=-1 {panic("typed nil")}
        n:=s.Number(2)
        if n.Add(4)!=10 || add(&n)!=16 {panic("mutation")}
        return int(n)
    }`, x.Bindings{counterPkg: x.SourcePackage{"n.go": counterSource}, counterPkg + ".(*Number).Add": x.DirectMethod(twiceNumber)})
	runDirect(t, p, 16)
}

func TestDirectMethodRegularCalls(t *testing.T) {
	p := ixgotest.Compile(t, `import s "test.example/sequence"
    type sender interface{Send(int)}
    func deferred(ch sender){defer ch.Send(2)}
    func run()int{
        b:=s.Buffer{Data:make(chan int,2)}
        var ch sender=&b
        b.Send(7)
        ch.Send(3)
        if <-b.Data!=70 || <-b.Data!=30 {panic("direct")}
        go b.Send(1)
        if <-b.Data!=1{panic("go")}
        deferred(ch)
        if <-b.Data!=2{panic("defer")}
        return b.Total
    }`, x.Bindings{counterPkg: x.SourcePackage{"n.go": counterSource}, counterPkg + ".(*Buffer).Send": x.DirectMethod(func(c x.MethodCall) x.Value {
		i := c.Arg(0).Int()
		c.Field(0).Interface().(chan int) <- i * 10
		c.SetField(1, x.Int(c.Field(1).Int()+i))
		return x.Value{}
	})})
	runDirect(t, p, 10)
}

func TestUnusedDirectMethodRegistration(t *testing.T) {
	const key = counterPkg + ".Number.Read"
	for _, bindings := range []x.Bindings{
		{key: readWithOffset(1)},
		{counterPkg: x.SourcePackage{"n.go": counterSource}, key: x.DirectMethod(nil)},
	} {
		if _, err := compiler.Compile("main.go", "package main", bindings); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("unused method: %v", err)
		}
	}
}

func TestDirectMethodErrors(t *testing.T) {
	const main = `import s "test.example/sequence"; func run()int{return s.Number(1).Read()}`
	bad := x.DirectMethod(func(c x.MethodCall) x.Value { return x.String("bad") })
	const invalid = `
    func(n Number) Pair()(int,int){return 0,0}
    func(n Number) Many(v ...int){}
    type Outer struct{Number}
    type Hidden struct { private int }
    func(Hidden) Foo(){}
    `
	for _, name := range []string{"Number.Add", "Other.Read", "Number.Missing", "Number.Many", "Number.Pair", "Outer.Read", "Hidden.Foo"} {
		_, err := compiler.Compile("script.go", "package main\n"+main, x.Bindings{counterPkg: x.SourcePackage{"n.go": counterSource + invalid}, counterPkg + "." + name: bad})
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	p := ixgotest.Compile(t, main, x.Bindings{counterPkg: x.SourcePackage{"n.go": counterSource}, counterPkg + ".Number.Read": bad})
	_, err := ixgotest.Func(t, p, "run").Call()
	if err == nil || !strings.Contains(err.Error(), "got string, expected int") {
		t.Fatal(err)
	}
}

// TestDirectCallMethodRegistrationDoesNotDependOnPackageOrder uses an
// unexported receiver whose exported method is reached through its package.
func TestDirectMethodPrivateReceiver(t *testing.T) {
	const library = `package sequence
 type number int
 func (n number) Read()int{return int(n)}
 func (n number) hidden()int{return int(n)}
 func Fetch()interface{Read()int}{return number(7)}
 `
	const src = `import s "test.example/sequence"
    func run()int{return s.Fetch().Read()}`
	const canonical = counterPkg + ".number.Read"
	const qualified = "(" + counterPkg + ".number).Read"
	hosts := x.Bindings{}
	replace := func(n int) x.DirectMethod { return func(x.MethodCall) x.Value { return x.Int(n) } }
	hosts[canonical] = replace(1)
	hosts[counterPkg] = x.SourcePackage{"n.go": library}
	hosts[canonical] = replace(2)
	p := ixgotest.Compile(t, src, hosts)
	runDirect(t, p, 2)
	if _, ok := hosts[qualified]; ok || hosts[canonical] == nil {
		t.Fatal("changed caller bindings")
	}
	wire := ixgotest.Marshal(t, p)
	opt := x.LoadOptions{}
	q, e := opt.LoadBytecode(wire, x.Bindings{canonical: replace(3)})
	if e != nil {
		t.Fatal(e)
	}
	runDirect(t, q, 3)
	player := x.PublicationHost{Entries: []string{"run"}, Bindings: hosts, Contracts: map[string]uint64{canonical: 1}}
	_, manifest, err := player.Inspect(wire)
	if err != nil || len(manifest.Imports) != 1 || manifest.Imports[0].Name != canonical || manifest.Imports[0].Contract != 1 {
		t.Fatal(manifest.Imports, err)
	}
	player.Contracts[canonical] = 2
	if _, err := player.Load(wire, manifest); err == nil {
		t.Fatal("ignored a changed method revision")
	}
	player.Contracts[qualified] = 1
	if _, _, err := player.Inspect(wire); err == nil {
		t.Fatal("accepted a malformed method contract")
	}
	hosts[qualified] = replace(4)
	if _, e := compiler.Compile("main.go", "package main\n"+src, hosts); e == nil || !strings.Contains(e.Error(), "invalid method binding") {
		t.Fatalf("conflicting method names: %v", e)
	}
	if _, e := opt.LoadBytecode(wire, hosts); e == nil || !strings.Contains(e.Error(), "invalid method binding") {
		t.Fatalf("loaded conflicting method names: %v", e)
	}
	delete(hosts, qualified)
	hosts[counterPkg+".number.hidden"] = replace(5)
	if _, e := compiler.Compile("main.go", "package main\n"+src, hosts); e == nil {
		t.Fatal("bound unexported method")
	}
}

// Binding the declaration must cover all ordinary calls through embedding.
// A method value and deferred calls still execute the source implementation.
func TestDirectMethodPromotion(t *testing.T) {
	const script = `import s "test.example/sequence"
	type alias = s.Number
	type middle struct{ X int; alias }
	type outer struct{ Y string; middle }
	type pointer struct{ *alias }
	type local struct{ outer }
	func (local) Read() int { return 7 }
	type reader interface{ Read() int }
	type adder interface{ Add(int) int }
	func via(v reader) int { return v.Read() }
	func inc(v adder) int { return v.Add(1) }
	func later(v adder) { defer v.Add(1) }
	func nilOuter() (panicked bool) {
		defer func(){panicked = recover()!=nil}()
		inc((*outer)(nil))
		return false
	}
	func run()int{
		if !nilOuter() || via(local{})!=7 {panic("outer")}
		var o outer
		o.alias = 3
		o.X = 100
		saved := o.Read
		expr := outer.Read
		var v reader = o
		indirect := v.Read
		if saved()!=3 || expr(o)!=3 || indirect()!=3 {panic("method values")}
		if o.Add(1)!=5 || (*outer).Add(&o,1)!=7 || inc(&o)!=9 {panic("pointer")}
		later(&o)
		if o.alias!=10 || o.X!=100 {panic("deferred")}
		var nilPtr pointer
		if nilPtr.Add(1)!=-1 || pointer.Add(nilPtr,1)!=-1 || inc(nilPtr)!=-1 {panic("nil")}
		p := pointer{&o.alias}
		if inc(p)!=12 || pointer.Add(p,1)!=14 || o.alias!=14 {panic("embedded pointer")}
		return o.Read()+outer.Read(o)+(*outer).Read(&o)+via(o)+via(&o)+via(p)
	}`
	const read = counterPkg + ".Number.Read"
	const add = counterPkg + ".(*Number).Add"
	bindings := x.Bindings{
		counterPkg: x.SourcePackage{"n.go": counterSource},
		add:        x.DirectMethod(twiceNumber),
		read:       readWithOffset(10),
	}
	p := ixgotest.Compile(t, script, bindings)
	runDirect(t, p, 6*24)
	bindings[read] = readWithOffset(100)
	delete(bindings, counterPkg)
	q := ixgotest.Rebind(t, p, bindings)
	runDirect(t, q, 6*114)
}

func TestDirectMethodPromotionReflection(t *testing.T) {
	const src = `package main
	import (
		"reflect"
		s "test.example/sequence"
	)
	type Outer struct{ s.Number }
	func run() int {
		var r interface{ Read() int } = Outer{3}
		saved := r.Read
		if saved() != 3 { panic("saved method") }
		v := reflect.ValueOf(r)
		bound := v.MethodByName("Read").Call(nil)[0].Int()
		expr := v.Type().Method(0).Func.Call([]reflect.Value{v})[0].Int()
		if bound != expr || int(bound) != r.Read() { panic("reflected method") }
		return int(bound)
	}`
	const name = counterPkg + ".Number.Read"
	check := func(p *x.Program, expose bool, want int) {
		t.Helper()
		runDirect(t, p, want)
		i := ixgotest.New(t, p)
		r, err := i.Named("Outer", x.Record(x.Int(3)))
		if !expose {
			if err == nil {
				t.Fatal("exposed a receiver without ExposeMethods")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		m, err := i.BindMethod(r.Interface(), "Read")
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Call(t, m.Func()).Int(); got != want {
			t.Errorf("BindMethod = %d, want %d", got, want)
		}
	}
	for _, expose := range []bool{false, true} {
		opt := compiler.Options{ExposeMethods: expose}
		p, err := opt.CompileFiles(map[string]string{"main.go": src}, x.Bindings{
			counterPkg: x.SourcePackage{"n.go": counterSource},
			name:       readWithOffset(10),
		})
		if err != nil {
			t.Fatal(err)
		}
		check(p, expose, 13)
		check(ixgotest.Rebind(t, p, x.Bindings{name: readWithOffset(100)}), expose, 103)
	}
}

// Generated proxies can omit the method body. In this case even a saved
// method value or deferred interface call must use the bound declaration.
func TestDirectMethodDeclaration(t *testing.T) {
	const proxy = `package sequence
	type Base struct { Count int }
	func (b *Base) Add(n int) int
	func (b Base) Read() int
	`
	const script = `import s "test.example/sequence"
	type Icon struct{ Name string; s.Base }
	type counter interface{ Add(int) int; Read() int }
	func update(x counter) {defer x.Add(4); x.Add(3)}
	func run()int{
		var icon Icon
		icon.Name = "test"
		saved := icon.Add
		saved(1)
		old := icon.Read
		(*Icon).Add(&icon,2)
		update(&icon)
		if icon.Name != "test" {panic("wrong field")}
		return 1000*old()+icon.Read()
	}`
	const ptr = counterPkg + ".(*Base).Add"
	const val = counterPkg + ".Base.Read"
	bindings := x.Bindings{
		counterPkg: x.SourcePackage{"proxy.go": proxy},
		ptr: x.DirectMethod(func(c x.MethodCall) x.Value {
			c.SetField(0, x.Int(c.Field(0).Int()+c.Arg(0).Int()))
			return c.Field(0)
		}),
		val: x.DirectMethod(func(c x.MethodCall) x.Value { return c.Field(0) }),
	}
	p := ixgotest.Compile(t, script, bindings)
	runDirect(t, p, 1010)
	wire := ixgotest.Marshal(t, p)
	delete(bindings, val)
	if _, err := compiler.Compile("main.go", "package main\n"+script, bindings); err == nil || !strings.Contains(err.Error(), "missing function body") {
		t.Fatalf("missing binding: %v", err)
	}
	if _, err := (x.LoadOptions{}).LoadBytecode(wire, bindings); err == nil {
		t.Fatal("loaded unbound declaration")
	}
	delete(bindings, counterPkg)
	bindings[val] = x.DirectMethod(func(c x.MethodCall) x.Value { return x.Int(2 * c.Field(0).Int()) })
	q, err := (x.LoadOptions{}).LoadBytecode(wire, bindings)
	if err != nil {
		t.Fatal(err)
	}
	runDirect(t, q, 2020)
}

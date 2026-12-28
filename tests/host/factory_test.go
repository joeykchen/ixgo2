package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type Transform func(int) int
type Operators struct {
	Run      Transform
	Pair     func(int) (int, int)
	Optional func()
}

const operators = `
type Transform func(int) int
type Callback = Transform
type Pair = func(int) (int,int)
type Operators struct { Run Callback; Pair Pair; Optional func() }
type Alias = Operators
type Ptr = *Alias
func Get() Ptr
`

func TestFactoryFields(t *testing.T) {
	n := 0
	p := ixgotest.Compile(t, operators+`
    func makeRun() Callback { return Get().Run }
    func apply(f Callback)int {return f(10)}
    func test()int{
        f:=Get
        a,b:=f(),Get()
        if a==b||a.Optional!=nil {panic("pointer or nil")}
        first:=a.Run
        a.Run=b.Run
        x,y:=a.Pair(3)
        return first(1)*100+a.Run(1)*10+x+y
    }`, x.Bindings{"Get": x.BindTable(func() *Operators {
		n++
		count := n
		return &Operators{Run: func(v int) int { return count + v }, Pair: func(v int) (int, int) { return count, v }}
	})})
	inst := ixgotest.New(t, p)
	if n != 0 {
		t.Fatal("factory called before invocation")
	}
	if got := ixgotest.Invoke(t, inst, "test").Int(); got != 234 || n != 2 {
		t.Fatalf("got %d after %d calls", got, n)
	}
	cb := ixgotest.Invoke(t, inst, "makeRun")
	if got := ixgotest.Invoke(t, inst, "apply", cb).Int(); got != 13 {
		t.Fatal(got)
	}
}

func TestFactoryAliases(t *testing.T) {
	shared := &Operators{Run: func(v int) int { return v }}
	get := x.BindTable(func() *Operators { return shared })
	p := ixgotest.Compile(t, "import \"runtime\"\n"+operators+`
    func field()*Transform{return &Get().Run}
    func Next()*Operators
    func Fresh()*Operators
    func test()bool{
        addr:=field()
        runtime.GC()
        a:=Get()
        if addr!=&a.Run{return false}
        for range 150 { _=Fresh() }
        b:=Next()
        if a!=b||b.Run(11)!=11{return false}
        a.Run=nil
        return b.Run==nil&&Get().Run==nil
    }`, x.Bindings{"Get": get, "Next": get, "Fresh": x.BindTable(func() *Operators { return &Operators{} })})
	for range 2 {
		if !ixgotest.Run(t, p, "test").Bool() {
			t.Fatal("inconsistent pointers or shared script storage")
		}
	}
	if shared.Run == nil {
		t.Fatal("modified host function table")
	}
}

func TestFactoryNil(t *testing.T) {
	p := ixgotest.Compile(t, operators+`
    func test()bool{return Get()==nil}
    func bad(){Get().Optional()}
    func Empty()*Operators
    func nilField(){Empty().Optional()}
    `, x.Bindings{"Get": x.BindTable(func() *Operators { return nil }), "Empty": x.BindTable(func() *Operators { return &Operators{} })})
	i := ixgotest.New(t, p)
	if !ixgotest.Invoke(t, i, "test").Bool() {
		t.Fatal("nil return")
	}
	for _, name := range []string{"bad", "nilField"} {
		if _, err := ixgotest.Bind(t, i, name).Call(); err == nil {
			t.Fatalf("%s did not panic", name)
		}
	}
}

func TestFactoryCheck(t *testing.T) {
	get := x.BindTable(func() *Operators { t.Fatal("factory called while compiling"); return nil })
	for _, change := range [][2]string{
		{"Operators", "Wrong"},
		{"Run Callback", "Foo Callback"},
		{"Run Callback;", ""},
		{"Optional func()", "Optional func(); Extra func()"},
		{"Transform", "Other"},
		{"Run Callback", "Run func(int) int"},
		{"Run Callback", "Run Callback `json:\"run\"`"},
		{"func(int) int", "func(string) int"},
		{"Get()", "Get(int)"},
		{"Get() Ptr", "Get() Alias"},
		{"Get() Ptr", "Get() (Ptr,int)"},
	} {
		src := strings.ReplaceAll(operators, change[0], change[1])
		if _, err := compiler.Compile("bad.go", "package main\n"+src, x.Bindings{"Get": get}); err == nil || !strings.Contains(err.Error(), "Get") {
			t.Errorf("change %v: %v", change, err)
		}
	}
	for _, invalid := range []any{(func() *Operators)(nil), x.BindTable[Operators](nil)} {
		if _, err := compiler.Compile("bad.go", "package main\n"+operators, x.Bindings{"Get": invalid}); err == nil {
			t.Fatal("nil factory accepted")
		}
	}
}

func TestFactoryPanic(t *testing.T) {
	for _, kind := range []string{"factory", "field"} {
		t.Run(kind, func(t *testing.T) {
			get := func() *Operators {
				if kind == "factory" {
					panic(kind)
				}
				return &Operators{Optional: func() { panic(kind) }}
			}
			p := ixgotest.Compile(t, operators+"func test(){defer Get().Optional()}", x.Bindings{"Get": x.BindTable(get)})
			f := ixgotest.Func(t, p, "test")
			f.PropagateHostPanics = true
			defer func() {
				if v := recover(); v != kind {
					t.Fatalf("panic = %v", v)
				}
			}()
			_, _ = f.Call()
		})
	}
}

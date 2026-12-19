package xgo_test

import (
	"bytes"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func checkScript(t *testing.T, b ixgo2.Bindings, src string, check func(*testing.T, *ixgo2.Instance)) {
	t.Helper()
	host := xgo.Host{Bindings: b}
	p, err := host.Compile(map[string][]byte{"main.xgo": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	q, err := host.LoadBytecode(ixgotest.Marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("source", func(t *testing.T) { check(t, ixgotest.New(t, p)) })
	t.Run("image", func(t *testing.T) { check(t, ixgotest.New(t, q)) })
}

func stepCall(t *testing.T, f *ixgo2.Func) ixgo2.Value {
	t.Helper()
	f.Budget = 1
	v, err := f.Call()
	for n := 0; err == ixgo2.ErrBudget && n < 10000; n++ {
		v, err = f.Resume()
	}
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPackageInitialization(t *testing.T) {
	const src = `package main
	var x = start()
	var y = 11
	var z int
	func start() int { return y+1 }
	func init(){ x++; z=2 }
	func init(){ x=x*10+z }
	func Frame() int { x++; return x }`
	checkScript(t, nil, src, func(t *testing.T, i *ixgo2.Instance) {
		frame := ixgotest.Bind(t, i, "Frame")
		for _, want := range []int{133, 134} {
			if got := stepCall(t, frame).Int(); got != want {
				t.Fatalf("Frame() = %d, want %d", got, want)
			}
		}
		if _, err := i.Bind("init"); err == nil {
			t.Fatal("exposed init")
		}
	})
}

func TestPackageFunctionAndMethod(t *testing.T) {
	const pkg = "func Value() int { return 9 }\n"
	const method = "func (f *Flow) Value() int { return 4 }\n"
	for name, decl := range map[string]string{"functionFirst": pkg + method, "methodFirst": method + pkg} {
		t.Run(name, func(t *testing.T) {
			src := "package main\ntype Flow struct{}\n" + decl + `
			func (f *Flow) Run() int { return Value()*10 + f.Value() }
			func (f *Flow) Shadow() bool {
				Value := func() bool {return true}
				return Value() && f.Value()==4
			}
			func Read() int {return Value()}
			type Job struct{ *Flow }
			type Task struct{ Job }
			func Check() bool {
				t:=&Task{Job{new(Flow)}}
				v:=t.Value
				return t.Run()==94 && t.Shadow() && Read()==9 && v()==4
			}`
			checkScript(t, nil, src, func(t *testing.T, i *ixgo2.Instance) {
				if !stepCall(t, ixgotest.Bind(t, i, "Check")).Bool() {
					t.Error("incorrect method selection")
				}
			})
		})
	}
}

func TestNumericConstants(t *testing.T) {
	const src = `package main
	const rate = 0.1
	func run() bool {
		const rate, before = rate+0.1, rate
		const (
			first = iota+1
			second
		)
		if rate+before != 0.3 || first != 1 || second != 2 { return false }
		{ rate := 0.29; if int(rate*100)!=28 {return false} }
		{ const rate = 0.29; if rate*100!=29 {return false} }
		check := func() bool { return rate+before == 0.3 }
		return check() && rate == 0.2
	}
	const big = 9007199254740993.0
	func Check() bool {
		return run() && big-9007199254740992.0==1 && int(0.29*100)==29
	}`
	checkScript(t, nil, src, func(t *testing.T, i *ixgo2.Instance) {
		if !stepCall(t, ixgotest.Bind(t, i, "Check")).Bool() {
			t.Error("lost constant precision or scope")
		}
	})
}

func TestExplicitFloat64(t *testing.T) {
	const script = `
func scale(x float64) float64 { return x/2*4 }
func one() float64 { return 1 }
func apply(a, b float64) float64 {
	var x float64 = 1
	var y float64
	y = 1
	a = 1
	{ x := 1; y += float64(x/2) }
	return (a/2 + b/2 + x/2 + y/2)*4
}
echo scale(1), one()/2*4, apply(5,1), 1/2*4
`
	var out bytes.Buffer
	checkScript(t, ixgo2.PrintBindings(&out), script, func(t *testing.T, i *ixgo2.Instance) {
		out.Reset()
		stepCall(t, ixgotest.Bind(t, i, "main"))
		if got := out.String(); got != "2 2 8 0\n" {
			t.Errorf("float arguments and integer division: %q", got)
		}
	})
}

func TestForwardCallsAndControlFlow(t *testing.T) {
	const script = `
		const last = 5
		func run() int {
			var n int
			{ n := 3; n-- }
			for i := 0; i <= last; i++ {
				switch i {
				case 1, 3: continue
				case 4: break
				default: n += i
				}
				n++
			}
			a, b := n, 9
			a, b = b, a
			return choose(func() bool { return a < b && b != 0 }, a, b)
		}
		func choose(test func() bool, a, b int) int {
			if test() { return report(a, b) }
			return 0
		}`
	b := ixgo2.Bindings{"report": func(a, b int) int { return 100*a + b }}
	checkScript(t, b, script, func(t *testing.T, i *ixgo2.Instance) {
		if got := stepCall(t, ixgotest.Bind(t, i, "run")).Int(); got != 911 {
			t.Errorf("run() = %d, want 911", got)
		}
	})
}

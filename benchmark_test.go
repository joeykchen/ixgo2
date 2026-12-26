package ixgo2_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/bench/workload"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func bindFrame(t testing.TB, p *x.Program, err error) *x.Func {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Frame")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func loadFrame(t testing.TB, source string) func(int) float64 {
	t.Helper()
	p, err := compiler.Compile("frame.go", source, workload.Bindings())
	frame := bindFrame(t, p, err)
	t.Cleanup(func() {
		if err := frame.Release(); err != nil {
			t.Error(err)
		}
	})
	return func(n int) float64 {
		got, err := frame.Call(x.Int(n))
		if err != nil {
			t.Fatalf("Frame(%d): %v", n, err)
		}
		return got.Float()
	}
}

func BenchmarkSource(b *testing.B) {
	benchmarkStart(b, func() (*x.Program, error) {
		return compiler.Compile("frame.go", workload.Numeric, nil)
	})
}

func BenchmarkReload(b *testing.B) {
	p, err := compiler.Compile("frame.go", workload.Numeric, nil)
	if err != nil {
		b.Fatal(err)
	}
	data := ixgotest.Marshal(b, p)
	benchmarkStart(b, func() (*x.Program, error) { return x.LoadBytecode(data) })
}

func benchmarkStart(b *testing.B, load func() (*x.Program, error)) {
	workload.BenchmarkStart(b, func(n int) float64 {
		p, err := load()
		f := bindFrame(b, p, err)
		v, err := f.Call(x.Int(n))
		if err != nil {
			b.Fatal(err)
		}
		if err := f.Release(); err != nil {
			b.Fatal(err)
		}
		return v.Float()
	})
}

func TestFrames(t *testing.T)         { workload.CheckFrames(t, loadFrame) }
func BenchmarkNumeric(b *testing.B)   { workload.BenchmarkNumeric(b, loadFrame) }
func BenchmarkHost(b *testing.B)      { workload.BenchmarkHost(b, loadFrame) }
func BenchmarkTick(b *testing.B)      { workload.BenchmarkTick(b, loadFrame) }
func BenchmarkComposite(b *testing.B) { workload.BenchmarkComposite(b, loadFrame) }

func TestCompositeAllocation(t *testing.T) {
	for _, tc := range workload.Composites {
		frame := loadFrame(t, tc.Source)
		allocs := func(n int) float64 {
			return testing.AllocsPerRun(10, func() {
				if got := frame(n); got != float64(n*n) {
					t.Fatalf("%s(%d) = %v, want %d", tc.Name, n, got, n*n)
				}
			})
		}
		if one, many := allocs(1), allocs(workload.N); many > one {
			t.Errorf("%s allocations grew from %g to %g", tc.Name, one, many)
		}
	}
}

func BenchmarkLeaves(b *testing.B) {
	i := ixgotest.New(b, ixgotest.Compile(b, `
 type Vec2 struct{X,Y float64}
 func(v Vec2) LenSq()float64{return v.X*v.X+v.Y*v.Y}
 func(v Vec2) XValue()float64{return v.X}
 func sq(x int)int{return x*x}
 func norm(n int)float64{v:=Vec2{3,4};s:=0.;for i:=0;i<n;i++{s+=v.LenSq()};return s}
 func get(n int)float64{v:=Vec2{3,4};s:=0.;for i:=0;i<n;i++{s+=v.XValue()};return s}
 func series(n int)int{s:=0;for i:=0;i<n;i++{s+=sq(i)};return s}
 `, nil))
	for name, want := range map[string]float64{"norm": 25 * 1024, "get": 3 * 1024} {
		b.Run(name, func(b *testing.B) {
			f := ixgotest.Bind(b, i, name)
			b.ReportAllocs()
			for b.Loop() {
				if v, e := f.Call(x.Int(1024)); e != nil || v.Float() != want {
					b.Fatal(v, e)
				}
			}
		})
	}
	b.Run("series", func(b *testing.B) {
		f := ixgotest.Bind(b, i, "series")
		b.ReportAllocs()
		for b.Loop() {
			if v, e := f.Call(x.Int(1024)); e != nil || v.Int() != 357389824 {
				b.Fatal(v, e)
			}
		}
	})
}

func BenchmarkCopies(b *testing.B) {
	i := ixgotest.New(b, ixgotest.Compile(b, `
 func sum(n int)int{ s:=0; for i:=0;i<n;i++{ a:=n; a=i; i=a; a=i; s+=a };return s }
 func mixed(n int, x,y string)string{ for i:=0;i<n;i++{ z:=x; z=y; x=z; z=x };return x }
 `, nil))
	b.Run("word", func(b *testing.B) {
		f := ixgotest.Bind(b, i, "sum")
		b.ReportAllocs()
		for b.Loop() {
			if v, e := f.Call(x.Int(1024)); e != nil || v.Int() != 523776 {
				b.Fatal(v, e)
			}
		}
	})
	b.Run("mixed", func(b *testing.B) {
		f := ixgotest.Bind(b, i, "mixed")
		b.ReportAllocs()
		for b.Loop() {
			if v, e := f.Call(x.Int(1024), x.String("a"), x.String("b")); e != nil || v.Text() != "b" {
				b.Fatal(v, e)
			}
		}
	})
}

const closureWorkload = `
func reuse(n int) int {
	sum := 0
	add := func(i int) { sum += i }
	for i := 0; i < n; i++ { add(i) }
	return sum
}
func rebuild(n int) int {
	sum := 0
	for i := 0; i < n; i++ {
		add := func(i int) { sum += i }
		add(i)
	}
	return sum
}
`

// The captured sum and the closure itself can allocate once per invocation.
// Calling the same closure more times must not allocate a new environment.
func TestClosureAllocation(t *testing.T) {
	p := ixgotest.Compile(t, closureWorkload, nil)
	for _, code := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for _, name := range []string{"reuse", "rebuild"} {
			fn := ixgotest.Func(t, code, name)
			allocs := func(n int) float64 {
				arg := x.Int(n)
				return testing.AllocsPerRun(10, func() {
					if v, err := fn.Call(arg); err != nil || v.Int() != n*(n-1)/2 {
						t.Fatalf("%s(%d) = %v, %v", name, n, v, err)
					}
				})
			}
			one := allocs(1)
			for _, n := range []int{32, 1024} {
				if many := allocs(n); many > one {
					t.Errorf("%s(%d) allocations grew from %g to %g", name, n, one, many)
				}
			}
		}
	}
}

func BenchmarkClosures(b *testing.B) {
	i := ixgotest.New(b, ixgotest.Compile(b, closureWorkload, nil))
	for _, name := range []string{"reuse", "rebuild"} {
		b.Run(name, func(b *testing.B) {
			fn := ixgotest.Bind(b, i, name)
			const n = 1024
			arg := x.Int(n)
			b.ReportAllocs()
			for b.Loop() {
				if v, err := fn.Call(arg); err != nil || v.Int() != n*(n-1)/2 {
					b.Fatal(v, err)
				}
			}
		})
	}
}

func BenchmarkGoFunc(b *testing.B) {
	i := ixgotest.New(b, ixgotest.Compile(b, `func add(n int)int{return n+1}`, nil))
	add := ixgotest.GoFunc(b, ixgotest.Bind(b, i, "add")).(func(int) int)
	b.ReportAllocs()
	for b.Loop() {
		if add(41) != 42 {
			b.Fatal("lost result")
		}
	}
}

func BenchmarkGoFuncVoid(b *testing.B) {
	i := ixgotest.New(b, ixgotest.Compile(b, `var Count int; func Step(){ Count++ }`, nil))
	step := ixgotest.GoFunc(b, ixgotest.Bind(b, i, "Step")).(func())
	b.ReportAllocs()
	for b.Loop() {
		step()
	}
	if v, _ := i.Global("Count"); v.Int() != b.N {
		b.Fatal(v, b.N)
	}
}

func BenchmarkCompileImportChain(b *testing.B) {
	for _, n := range []int{128, 1024} {
		packages := x.Bindings{}
		for i := range n {
			src := "package p"
			if i+1 < n {
				src += fmt.Sprintf(`; import _ "p%04d"`, i+1)
			}
			packages[fmt.Sprintf("p%04d", i)] = x.SourcePackage{"p.go": src}
		}
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := compiler.Compile("m.go", `package main; import _ "p0000"`, packages); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

const callsModel = `
func deep(n int)int {if n==0{return 0};return n+deep(n-1)}
func fib(n int)int {if n<2{return n};return fib(n-1)+fib(n-2)}
func sum(n,a int)int {if n==0{return a};return sum(n-1,a+n)}
func pair(n int)(int,int) {if n==0{return 0,1}; a,b:=pair(n-1);return b,a+b}
func step(n int)int{return n+1}
func one(n int)int{return step(n)}
`

func BenchmarkBoundRecursion(b *testing.B) {
	i := ixgotest.New(b, ixgotest.Compile(b, callsModel, nil))
	for _, tc := range []struct {
		name string
		args []x.Value
		want int
	}{
		{"deep", []x.Value{x.Int(1024)}, 1024 * 1025 / 2},
		{"fib", []x.Value{x.Int(19)}, 4181},
		{"sum", []x.Value{x.Int(1024), x.Int(0)}, 1024 * 1025 / 2},
		{"one", []x.Value{x.Int(99)}, 100},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f := ixgotest.Bind(b, i, tc.name)
			if v := ixgotest.Call(b, f, tc.args...).Int(); v != tc.want {
				b.Fatal(v, tc.want)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				v, err := f.Call(tc.args...)
				if err != nil || v.Int() != tc.want {
					b.Fatal(v, err)
				}
			}
		})
	}
}

func TestReusedCallWindows(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, callsModel, nil))
	f := ixgotest.Bind(t, i, "fib")
	f.Budget = 1
	var enters, leaves int
	i.SetFuncHook(func(x.DebugInfo) { enters++ }, func(x.DebugInfo) { leaves++ })
	steps := func() int {
		enters, leaves = 0, 0
		v, err := f.Call(x.Int(8))
		n := 1
		for err == x.ErrBudget && n < 10000 {
			v, err = f.Resume()
			n++
		}
		if err != nil || v.Int() != 21 || enters != 67 || leaves != 67 {
			t.Fatal(v, err, enters, leaves)
		}
		return n
	}
	cold := steps()
	if _, err := f.Call(x.Int(8)); err != x.ErrBudget {
		t.Fatal(err)
	}
	for range 20 {
		if _, err := f.Resume(); err != x.ErrBudget {
			t.Fatal(err)
		}
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if warm := steps(); warm != cold {
		t.Fatal(cold, warm)
	}
	i.SetFuncHook(nil, nil)
	pair := ixgotest.Bind(t, i, "pair")
	for _, n := range []int{9, 6, 9} {
		got := ixgotest.Call(t, pair, x.Int(n)).Results()
		a, b := 0, 1
		for range n {
			a, b = b, a+b
		}
		if len(got) != 2 || got[0].Int() != a || got[1].Int() != b {
			t.Fatal(got, n)
		}
	}
}

const writeArray = `
func fill(n int)int{
 var a [32]int
 for i:=0;i<n;i++{a[i%32]=i}
 return a[0]
}`

func TestArrayWriteOwnership(t *testing.T) {
	p := ixgotest.Compile(t, writeArray+`
 func run()bool{
 var a [2]int
 a[0]=1
 b:=a
 a[0]=2
 s:=a[:]
 c:=a
 a[0]=3
 if b[0]!=1||c[0]!=2||s[0]!=3{return false}
 a=b
 a[0]=4
 return b[0]==1&&c[0]==2&&s[0]==4
 }`, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, p)
		if !ixgotest.Invoke(t, i, "run").Bool() {
			t.Fatal("array snapshot or view lost")
		}
		fill := ixgotest.Bind(t, i, "fill")
		allocs := func(n int) float64 {
			return testing.AllocsPerRun(10, func() {
				v, e := fill.Call(x.Int(n))
				if e != nil || v.Int() != n-32 {
					t.Fatal(v, e)
				}
			})
		}
		if small, large := allocs(32), allocs(256); large > small+1 {
			t.Fatalf("repeated writes allocate: %g to %g", small, large)
		}
	}
}

func BenchmarkArrayWrite(b *testing.B) {
	f := ixgotest.Func(b, ixgotest.Compile(b, writeArray, nil), "fill")
	b.ReportAllocs()
	for b.Loop() {
		if v, e := f.Call(x.Int(256)); e != nil || v.Int() != 224 {
			b.Fatal(v, e)
		}
	}
}

func TestRecordElementSnapshots(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Pair struct {X,Y int}
 func update(n int) int {
  var a,b [7]Pair
  total:=0
  for i:=0;i<n;i++ {
   j:=i%len(a)
   a[j].Y=i+1
   b[j].Y=i+1+i%2
   if a==b {total++}
   b[j].Y=a[j].Y
  }
  return total
 }`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, prog, "update")
		allocs := func(n int) float64 {
			return testing.AllocsPerRun(5, func() {
				v, e := f.Call(x.Int(n))
				if e != nil || v.Int() != (n+1)/2 {
					t.Fatal(n, v, e)
				}
			})
		}
		if short, long := allocs(2), allocs(257); long > short {
			t.Fatalf("record reads allocated per iteration: %g to %g", short, long)
		}
	}
}

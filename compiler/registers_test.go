package compiler

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func compileSum(t testing.TB, expr string, rows int) *engine.Instance {
	t.Helper()
	src := "package main\nfunc sum() int { x := 0\n" + strings.Repeat("x = "+expr+"\n", rows) + "return x }"
	p, err := Compile("sum.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestScalarTemporaryPeak(t *testing.T) {
	for _, expr := range []string{
		"x" + strings.Repeat("+1", 32),
		"int(uint32(x)+32)",
		"int(float32(x)+32)",
		strings.Repeat("1+(", 32) + "x" + strings.Repeat(")", 32),
	} {
		for _, rows := range []int{2, 32, 128} {
			f, err := compileSum(t, expr, rows).Bind("sum")
			if err != nil {
				t.Fatal(err)
			}
			if n := engine.State(f).Entry.Size; n > 8 {
				t.Errorf("%d rows: got %d slots, want at most 8", rows, n)
			}
			for range 2 {
				if v, err := f.Call(); err != nil || v.Int() != 32*rows {
					t.Fatalf("%d rows: sum = %v, %v", rows, v, err)
				}
			}
		}
	}
}

func TestIntegerOffsets(t *testing.T) {
	const src = `package main
	func high(x int) int { return x+32767 }
	func low(x int) int { return x-32768 }
	func run(x int) int { return high(2*low(x+32768)) - 32769 }`
	for _, p := range programVariants(t, src) {
		bind := bindProgram(t, p)
		for _, name := range []string{"high", "low"} {
			fn := engine.State(bind(name)).Entry
			if fn.FastKind != engine.FastLeaf || fn.Size != 2 || len(fn.Literals) != 0 {
				t.Fatalf("%s: fast path %d, slots %d, literals %v", name, fn.FastKind, fn.Size, fn.Literals)
			}
		}
		run := bind("run")
		for _, f := range []*engine.Func{run, frames.Mixed(t, run)} {
			for _, x := range []int{3, math.MaxInt, math.MinInt} {
				if v, err := f.Call(engine.Int(x)); err != nil || v.Int() != 2*x-2 {
					t.Fatalf("run(%d) = %v, %v, want %d", x, v, err, 2*x-2)
				}
			}
			seen := 0
			engine.State(f).Instance.SetDebug(func(engine.DebugInfo) { seen++ })
			v, steps, err := frames.Invoke(f, 1, engine.Int(3))
			engine.State(f).Instance.SetDebug(nil)
			if err != nil || v.Int() != 4 || seen != steps {
				t.Fatalf("stepping: got %v, %v, %d events for %d steps", v, err, seen, steps)
			}
		}
	}
}

func BenchmarkIntegerOffsets(b *testing.B) {
	const src = `package main
	func Frame(a int) int {
		for i := 0; i < 128; i++ {
			a=a+1; a=a-2; a=a+3; a=a-4; a=a+5; a=a-6; a=a+7; a=a-8
		}
		return a
	}`
	_, fn := blockInstance(b, src)
	arg := engine.Int(3)
	b.ReportAllocs()
	for b.Loop() {
		if v, err := fn.Call(arg); err != nil || v.Int() != -509 {
			b.Fatal(v, err)
		}
	}
	b.ReportMetric(float64(engine.State(fn).Entry.Size), "slots")
	b.ReportMetric(float64(len(engine.State(fn).Entry.Code)), "instructions")
}

func TestUnsignedPowerOfTwoRemainder(t *testing.T) {
	const src = `package main
	type Count uint
	const high Count = ^Count(0)>>1 + 1
	func mask(x Count) (Count, Count) {
		y := x % 32
		x %= high
		return y, x
	}
	func signed(x int) int { y := x%32; x %= 32; return x+y }
	func rem(x, d uint) uint { return x%d }
	func run() bool {
		calls := 0
		next := func() Count { calls++; return ^Count(0) }
		x, y := mask(next())
		a := [1]Count{63}
		a[next()%1] %= 32
		return x == 31 && y == high-1 && calls == 2 && a[0] == 31 &&
			signed(-33) == -2 && next()%3 == ^Count(0)%3 && calls == 3
	}`
	for _, p := range programVariants(t, src) {
		ops := map[engine.Opcode]int{}
		for _, in := range compiledFunc(p, "mask").Code {
			ops[in.Op]++
		}
		if ops[vm.And] != 2 {
			t.Fatalf("expected two remainder masks, got %v", ops)
		}
		bind := bindProgram(t, p)
		for _, budget := range []int{1, engine.DefaultBudget} {
			if v, _, err := frames.Invoke(bind("run"), budget); err != nil || !v.Bool() {
				t.Fatalf("budget %d: got %v, %v", budget, v, err)
			}
		}
		if _, err := bind("rem").Call(engine.Uint(7), engine.Uint(0)); err == nil {
			t.Fatal("dynamic remainder by zero succeeded")
		}
	}
}

func TestNumericBranches(t *testing.T) {
	const src = `func run() int {
		word := ^uint(0)
		if word < 1 || word != ^uint(0) {return 1}
		x := uint16(65535)
		if x < 256 {return 2}
		switch x {
		case 0, 1: return 3
		case 65535:
		default: return 4
		}
		zero := float32(0)
		nan := zero / zero
		if nan >= zero {return 5}
		switch nan {case nan: return 6}
		for i:=int8(0); i<1; i++ {
			if i<0 {return -int(i)}
			i=127
		}
		return 7
	}`
	for _, p := range statePrograms(t, src) {
		ops := map[engine.Opcode]int{}
		for _, in := range compiledFunc(p, "run").Code {
			ops[in.Op]++
		}
		if ops[vm.JumpIEq] != 3 || ops[vm.JumpIEqImm] != 1 || ops[vm.JumpFEq] != 1 || ops[vm.JumpFNotLe] != 1 ||
			ops[vm.JumpIGeImm] != 3 || ops[vm.Next]+ops[vm.NextImm] != 0 {
			t.Fatalf("unexpected numeric branches: %v", ops)
		}
		checkReferenceResult(t, p, 128)
	}
}

func TestIntegerBranches(t *testing.T) {
	const src = `package main
	func score(x int) int {
		var s int
		if x >= -32768 { s = s+1 }
		if x < 32767 { s = s+2 }
		if x != -7 { s = s+4 }
		if x == 42 { s = s+8 }
		if x < -32769 || x >= 32768 { s = s+16 }
		return s
	}
	func sum(x int) int {
		for i := 0; i < 3; i++ { x += i }
		for i := range 4 { x += i }
		return x
	}`
	for _, p := range programVariants(t, src) {
		bind := bindProgram(t, p)
		score, sum := bind("score"), bind("sum")
		ops := map[engine.Opcode]int{}
		for _, fn := range []*engine.Func{score, sum} {
			for _, in := range engine.State(fn).Entry.Code {
				ops[in.Op]++
			}
		}
		for _, op := range []engine.Opcode{vm.JumpIEqImm, vm.JumpINeImm, vm.JumpILtImm, vm.JumpIGeImm} {
			if ops[op] == 0 {
				t.Errorf("missing branch %d", op)
			}
		}
		if ops[vm.NextImm] != 2 || len(engine.State(score).Entry.Literals) != 2 {
			t.Fatalf("branches %v, score constants %v", ops, engine.State(score).Entry.Literals)
		}
		for _, f := range []*engine.Func{score, frames.Mixed(t, score)} {
			for _, x := range []int{math.MinInt, -32769, -32768, -7, 42, 32766, 32767, 32768, math.MaxInt} {
				want := 0
				for n, ok := range []bool{x >= -32768, x < 32767, x != -7, x == 42, x < -32769 || x >= 32768} {
					if ok {
						want |= 1 << n
					}
				}
				if v, _, err := frames.Invoke(f, 1, engine.Int(x)); err != nil || v.Int() != want {
					t.Fatalf("score(%d) = %v, %v, want %d", x, v, err, want)
				}
			}
		}
		for _, f := range []*engine.Func{sum, frames.Mixed(t, sum)} {
			if v, _, err := frames.Invoke(f, 1, engine.Int(3)); err != nil || v.Int() != 12 {
				t.Fatalf("sum = %v, %v", v, err)
			}
		}
	}
}

func BenchmarkIntegerBranches(b *testing.B) {
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"loop", "x += i", 523776},
		{"guards", "if i < 512 && i != 20 || i >= 1000 || i == 600 { x = x+1 }", 536},
	} {
		_, fn := blockInstance(b, "package main\nfunc Frame(x int) int { for i:=0; i < 1024; i++ {"+tc.body+"}; return x }")
		for _, f := range []*engine.Func{fn, frames.Mixed(b, fn)} {
			mode := "word"
			if f != fn {
				mode = "slot"
			}
			b.Run(tc.name+"/"+mode, func(b *testing.B) {
				arg := engine.Int(0)
				b.ReportAllocs()
				for b.Loop() {
					if v, err := f.Call(arg); err != nil || v.Int() != tc.want {
						b.Fatal(v, err)
					}
				}
				b.ReportMetric(float64(engine.State(fn).Entry.Size), "slots")
			})
		}
	}
}

func BenchmarkBindSum(b *testing.B) {
	i := compileSum(b, "x"+strings.Repeat("+1", 32), 32)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := i.Bind("sum"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(compiledFunc(engine.ProgramOf(i), "sum").Size), "slots")
}

func TestReferenceTemporaryPeak(t *testing.T) {
	const rows = 128
	src := `type T struct{ n int }
	type box struct{ a, b T }
	func (p *T) update(q *T, d int) bool { p.n += d; return p.n <= q.n }
	func run() int {
		x := &box{}
		x.b.n = 512
		tick := func() {
	` + strings.Repeat("if x.a.update(&x.b, 1) { x.b.n++ }\n", rows) + `
		}
		tick()
		return x.a.n*1000 + x.b.n
	}`
	for _, p := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(p).Funcs {
			if fn.Size > 32 {
				t.Errorf("%s uses %d registers for %d statements", fn.Name, fn.Size, rows)
			}
		}
		checkReferenceResult(t, p, rows*1001+512)
	}
}

func TestReferenceTemporaryLifetime(t *testing.T) {
	const src = `type T struct{ n int }
	func (p *T) add(q *T, v int) int { p.n += q.n + v; return p.n }
	func run() int {
		x, y := &T{1}, &T{2}
		p := x
		flip := func() *T { p = y; return p }
		p.add(flip(), y.add(x, 3))
		p, p.n = x, 4
		func(){
			defer p.add(y, 1)
			p = y
			p.add(x, 0)
		}()
		return x.n*100 + y.n
	}`
	// x = 1 + 6 + 6, y = 4, then y += x, x += y + 1.
	for _, p := range statePrograms(t, src) {
		checkReferenceResult(t, p, 3117)
	}
}

func checkReferenceResult(t *testing.T, p *engine.Program, want int) {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("run")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{engine.DefaultBudget, 1} {
		f.Budget = budget
		v, err := f.Call()
		for steps := 0; err == engine.ErrBudget && steps < 10000; steps++ {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != want {
			t.Fatalf("budget %d: got %v, %v, want %d", budget, v, err, want)
		}
	}
}

func TestMixedArgumentWindows(t *testing.T) {
	const rows = 96
	src := `type entry struct{ a, b any }
	func total(a,b any,n int) int { return a.(int) + b.(int) + n }
	func run() int {
		t := entry{1,2}
		n := 0
	` + strings.Repeat("n = total(t.a, t.b, total(t.b, t.a, n))\n", rows) + `
		return n
	}`
	for _, p := range statePrograms(t, src) {
		if size := compiledFunc(p, "run").Size; size > 32 {
			t.Errorf("nested calls need %d registers", size)
		}
		checkReferenceResult(t, p, rows*6)
	}
}

func TestFieldArgumentCopiesRecord(t *testing.T) {
	const src = `type T struct{ v int }
	type box struct{ x T }
	func value(a T, b int) int { return a.v*10+b }
	func run() int {
		x := &box{T{3}}
		mutate := func() int { x.x.v = 8; return x.x.v }
		return value(x.x, mutate())
	}`
	for _, p := range statePrograms(t, src) {
		checkReferenceResult(t, p, 38)
	}
}

func TestMixedScalarBlockPeak(t *testing.T) {
	const rows = 96
	const step = `
		n, x = n+1, x+0.5
		n, x = n.bump(x)
		n, x = pair(pair(n, x))
	`
	src := `type count uint16
	func (n count) bump(x float32) (count, float32) { return n+1, x+0.5 }
	func pair(n count, x float32) (count, float32) { return n+1, x+0.5 }
	func run() int {
		var n count
		var x float32
	` + strings.Repeat(step, rows) + `
		return int(n)*1000 + int(x)
	}`
	for _, p := range statePrograms(t, src) {
		if n := compiledFunc(p, "run").Size; n > 16 {
			t.Errorf("%d rows use %d slots", rows, n)
		}
		checkReferenceResult(t, p, rows*4002)
	}
}

func TestIntegerBlockPeak(t *testing.T) {
	for _, tc := range blockCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, rows := range []int{1, 64, 1024} {
				_, f := blockInstance(t, blockSource(tc.stmt, rows))
				state := engine.State(f)
				if got := state.Entry.Size; got > tc.slots || len(state.Words)+len(state.Regs) != got {
					t.Fatalf("%d rows: %d slots, bound %d words and %d values", rows, got, len(state.Words), len(state.Regs))
				}
				want := 7
				if tc.name == "Add" || tc.name == "Call" {
					want += 3 * rows
				} else if rows%2 != 0 {
					want = 3
				}
				for _, budget := range []int{1, 17, engine.DefaultBudget} {
					f.Budget = budget
					v, err := f.Call(engine.Int(7), engine.Int(3))
					for n := 0; err == engine.ErrBudget && n < 20*rows+10; n++ {
						v, err = f.Resume()
					}
					if err != nil || v.Int() != want {
						t.Fatalf("%d rows, budget %d: got %v, %v, want %d", rows, budget, v, err, want)
					}
				}
			}
		})
	}
}

func TestIntegerBlockOverlap(t *testing.T) {
	// The outer call owns its parameter block while the next call runs.
	// Sibling operands may reuse storage once copied into that block.
	for _, depth := range []int{1, 4, 16} {
		expr := strings.Repeat("add(b,", depth) + "a" + strings.Repeat(")", depth)
		for _, rows := range []int{1, 64} {
			_, f := blockInstance(t, blockSource("a="+expr, rows))
			v, err := f.Call(engine.Int(7), engine.Int(3))
			if err != nil || v.Int() != 7+3*rows*depth || engine.State(f).Entry.Size > 2+3*depth {
				t.Fatalf("depth %d rows %d: %d slots, %v, %v", depth, rows, engine.State(f).Entry.Size, v, err)
			}
		}
	}
	for _, tc := range []struct {
		stmt        string
		slots, want int
	}{
		{"a=add(add(a,b),add(b,b))", 8, 7 + 64*9},
		{"a,b=flip(flip(a,b))", 8, 7},
		{"a+=add(b,b)", 5, 7 + 64*6},
		{"a,b,_=rotate(a,b,a)", 8, 7},
		{"flip(a,b)", 6, 7},
		{"a = counter(a).add(b)", 5, 7 + 64*3},
		{"a = counter(add(a,b)).step(add(b,b),add(b,b))", 9, 7 + 64*15},
	} {
		_, f := blockInstance(t, blockSource(tc.stmt, 64)+`
			func rotate(a,b,c int)(int,int,int){return b,a,c}
			type counter int
			func(c counter) add(b int) int {return int(c)+b}
			func(c counter) step(x,y int) int {return int(c)+x+y}`)
		v, err := f.Call(engine.Int(7), engine.Int(3))
		if err != nil || v.Int() != tc.want || engine.State(f).Entry.Size > tc.slots {
			t.Errorf("%s: %d slots, %v, %v", tc.stmt, engine.State(f).Entry.Size, v, err)
		}
	}
}

func TestIntegerBlockIndexLifetime(t *testing.T) {
	_, f := blockInstance(t, `package main
		func idx(a,b int) int { return (a+b)%2 }
		func add(a,b int) int { return a+b }
		func flip(a,b int) (int,int) { return b,a }
		func Frame(a,b int) int {
			xs:=[]int{10,20}
			xs[idx(a,b)] = add(add(a,b),add(b,a))
			xs[idx(a,b)] += add(a,b)
			xs[idx(a,a)],xs[idx(a,b)] = flip(xs[0],xs[1])
			return xs[0]*100+xs[1]
		}`)
	if v, err := f.Call(engine.Int(2), engine.Int(3)); err != nil || v.Int() != 1510 {
		t.Fatal(v, err)
	}
}

func TestIntegerBlockSuspension(t *testing.T) {
	var events []int
	p, err := Compile("blocks.go", `package main
		func pair(a,b int)(int,int){ observe(a); pause(); return b,a }
		func fold(a,b int) int { return 10*a+b }
		func later(a,b int)(int,int){ observe(fold(a,b)); pause(); return -1,-2 }
		func Frame(a,b int)(int,int){
			defer later(a,b)
			sum:=func(x,y int)int{return x+y+b}
			a,b=pair(a,b)
			a,b=fold(a,sum(b,a)),fold(pair(a,b))
			return pair(a,b)
		}`, engine.Bindings{"pause": engine.Yield{}, "observe": func(i int) { events = append(events, i) }})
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
	for _, budget := range []int{1, 2, 17, engine.DefaultBudget} {
		f.Budget = budget
		for _, cancelAt := range []int{2, 4, 0} {
			events = nil
			yields := 0
			v, err := f.Call(engine.Int(2), engine.Int(3))
			for steps := 0; steps < 200 && (err == engine.ErrBudget || err == engine.ErrYield); steps++ {
				if err == engine.ErrYield {
					yields++
					if yields == cancelAt {
						break
					}
				}
				v, err = f.Resume()
			}
			want := []int{2, 3, 37, 23}
			if cancelAt > 0 {
				if err != engine.ErrYield || f.Cancel() != nil || !slices.Equal(events, want[:cancelAt]) {
					t.Fatalf("budget %d: cancel at %d, events %v, err %v", budget, cancelAt, events, err)
				}
				continue
			}
			if err != nil || yields != 4 || !slices.Equal(events, want) || !slices.Equal(v.Results(), []engine.Value{engine.Int(23), engine.Int(37)}) {
				t.Fatalf("budget %d: yields=%d, events %v, result %v, err %v", budget, yields, events, v, err)
			}
		}
	}
}

// Keep these benchmarks self-contained so they can also run against earlier
// compilers. Repeat the source statement, not a loop over a single call site.
var blockCases = []struct {
	name, stmt string
	slots      int
}{
	{"Add", "a = a+b", 3},
	{"Swap", "a,b = b,a", 4},
	{"Call", "a = add(a,b)", 5},
	{"Flip", "a,b = flip(a,b)", 6},
}

func blockSource(stmt string, rows int) string {
	return `package main
	func add(a,b int) int { return a+b }
	func flip(a,b int) (int,int) { return b,a }
	func Frame(a,b int) int {
	` + strings.Repeat(stmt+"\n", rows) + "return a }"
}

func blockInstance(t testing.TB, src string) (*engine.Instance, *engine.Func) {
	t.Helper()
	p, err := Compile("blocks.go", src, nil)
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
	return i, f
}

func BenchmarkBlocks(b *testing.B) {
	const rows = 1024
	for _, tc := range blockCases {
		b.Run(tc.name, func(b *testing.B) {
			src := blockSource(tc.stmt, rows)
			i, fn := blockInstance(b, src)
			want := 7
			if tc.name == "Add" || tc.name == "Call" {
				want += rows * 3
			}
			a, z := engine.Int(7), engine.Int(3)
			if got, err := fn.Call(a, z); err != nil || got.Int() != want {
				b.Fatal(got, err)
			}
			report := func(b *testing.B) {
				b.ReportMetric(float64(engine.State(fn).Entry.Size), "slots")
				b.ReportMetric(float64(len(engine.State(fn).Entry.Code)), "instructions")
			}
			b.Run("Bind", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := i.Bind("Frame"); err != nil {
						b.Fatal(err)
					}
				}
				report(b)
			})
			b.Run("Call", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if got, err := fn.Call(a, z); err != nil || got.Int() != want {
						b.Fatal(got, err)
					}
				}
				report(b)
			})
			b.Run("Compile", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := Compile("blocks.go", src, nil); err != nil {
						b.Fatal(err)
					}
				}
				report(b)
			})
		})
	}
}

// Store.D indexes the program's globals, not the current register window.
func TestGlobalStoreWindow(t *testing.T) {
	var src strings.Builder
	for i := range vm.RegisterSetSize {
		fmt.Fprintf(&src, "var g%d int\n", i)
	}
	src.WriteString("var last int; func put(n int) { last = n }; func run() int { put(1); put(42); return last }")
	for _, p := range statePrograms(t, src.String()) {
		checkReferenceResult(t, p, 42)
	}
}

func TestReusedLoopParameter(t *testing.T) {
	const src = `
	func count(n int, s string) int {
		v := len(s)
		for ; n < 5; n++ { v++ }
		return v
	}
	func run() int { return 10*count(1,"x") + count(4,"x") }`
	for _, p := range statePrograms(t, src) {
		if !compiledFunc(p, "count").Reusable {
			t.Fatal("loop parameter disabled frame reuse")
		}
		checkReferenceResult(t, p, 52)
	}
}

func TestHostRegisterReads(t *testing.T) {
	boxed := &engine.BoxedCallPlan{Args: []engine.Variable{{Index: 2}}, Spread: true, Tail: 4}
	for _, tc := range []struct {
		call engine.HostCall
		in   int
		want []engine.Reg
	}{
		{engine.HostCall{Table: true, X: 4}, 0, []engine.Reg{0, 1, 4}},
		{engine.HostCall{X: 1, Y: 4}, 2, []engine.Reg{1, 4}},
		{engine.HostCall{Boxed: boxed}, 0, []engine.Reg{2, 4}},
	} {
		var fn engine.Function
		fn.Params = make([]engine.Kind, 2)
		fn.CallPlans = []engine.HostCallPlan{{HostCall: tc.call, In: tc.in}}
		fn.Code = []engine.Instruction{{Op: vm.Host}}
		for r := range engine.Reg(5) {
			if live := !fn.DeadAfter(r, 0); live != slices.Contains(tc.want, r) {
				t.Errorf("plan %+v: register %d live = %t", tc.call, r, live)
			}
		}
	}
}

func TestCopyPairCalls(t *testing.T) {
	const src = `
 func lower(i int)int{return i-1}
 func chain(a,b int,x,y float64,m,n string)(int,float64,string) {
  i:=a; i=b
  f:=x; x=f
  s:=m; s=n
  if i>0{i=lower(i)}
  return i,x,s
 }
 `
	for _, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("chain")
		seen := map[engine.Opcode]bool{}
		for _, in := range engine.State(f).Entry.Code {
			if in.B != 0 {
				seen[in.Op] = true
			}
		}
		if !seen[vm.CopyInt] || !seen[vm.CopyFloat] || !seen[vm.Move] {
			t.Fatal(engine.State(f).Entry.Code)
		}
		for _, budget := range []int{1, 2, 3, 5, engine.DefaultBudget} {
			f.Budget = budget
			v, e := f.Call(engine.Int(8), engine.Int(4), engine.Float(2), engine.Float(7), engine.String("a"), engine.String("b"))
			for e == engine.ErrBudget {
				v, e = f.Resume()
			}
			if e != nil {
				t.Fatal(e)
			}
			r := v.Results()
			if r[0].Int() != 3 || r[1].Float() != 2 || r[2].Text() != "b" {
				t.Fatal(v)
			}
		}
	}
}

func TestTupleDestinations(t *testing.T) {
	const src = `package main
func fold(x,y int)(int,int) {
 if x==0 { return -y,y+1 }
 a,b:=fold(x-1,y+1)
 return a+b,b-a
}`
	for _, p := range programVariants(t, src) {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("fold")
		if err != nil {
			t.Fatal(err)
		}
		// Each recursive level spends 9 instructions. The leaf needs 4.
		// No extra moves between arithmetic and the call or return window.
		f.Budget = 3*9 + 4 - 1
		if _, err := f.Call(engine.Int(3), engine.Int(4)); err != engine.ErrBudget || len(f.Stack()) != 1 {
			t.Fatal("expected to stop before the root return", err)
		}
		want := []any{30, -2}
		if v, err := f.Resume(); err != nil || !reflect.DeepEqual(v.Interface(), want) {
			t.Fatal(v, err)
		}
		var writes []int
		i.SetDebug(func(d engine.DebugInfo) {
			if v, val, ok := AsVar(&d); ok && (v.Name() == "a" || v.Name() == "b") {
				writes = append(writes, val.(int))
			}
		})
		got, err := invokeGoParity(f, 1, engine.Int(3), engine.Int(4))
		if err != nil || !reflect.DeepEqual(got.Interface(), want) {
			t.Fatal(got, err)
		}
		// Both the assignment and later use of each local remain observable.
		if !reflect.DeepEqual(writes, []int{-7, 8, -7, 8, 1, 15, 1, 15, 16, 14, 16, 14}) {
			t.Fatal(writes)
		}
	}
}

func TestTupleEvaluationOrder(t *testing.T) {
	const src = `package main
func side(x int)(int,int,bool,bool,int) {
 n:=0
 next:=func()int{n++;return n}
 return x+next(),x-next(),x>0||next()>1,x<0&&next()>1,n
}`
	for _, p := range programVariants(t, src) {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("side")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			x    int
			want []any
		}{
			{3, []any{4, 1, true, false, 2}},
			{-2, []any{-1, -4, true, true, 4}},
		} {
			got, err := invokeGoParity(f, 1, engine.Int(tc.x))
			if err != nil || !reflect.DeepEqual(got.Interface(), tc.want) {
				t.Fatal(got, err)
			}
		}
	}
}

func TestRecursiveRecordIsolation(t *testing.T) {
	const src = `package main
 type Pair struct{A,B int}
 func(p Pair) Fib(n int)int{
 if n==0{return p.A};if n==1{return p.B}
 return p.Fib(n-1)+p.Fib(n-2)
 }
 func(p Pair) Mutate(n int)int{
 p.A++
 if n==0{return p.A}
 v:=p.Mutate(n-1)
 return 10*v+p.A
 }
 func(p Pair) Touch()int{p.A++;return p.A}
 func(p Pair) Helper(n int)int{
 if n==0{return p.Touch()}
 return p.Helper(n-1)+p.A
 }
 func Run()int{
 p:=Pair{1,2}
 a:=p.Fib(8)
 b:=p.Mutate(2)
 c:=p.Helper(3)
 return a+b+c+p.A
 }`
	for _, memo := range []bool{false, true} {
		p, err := (Options{Memoize: memo}).CompileFiles(map[string]string{"f.go": src}, nil)
		if memo && !engine.MemoEnabled {
			if p != nil || err == nil || !strings.Contains(err.Error(), "ixgo2_nomemo") {
				t.Fatalf("requested memoization in a trimmed build: program=%v err=%v", p, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var calls int
		for _, f := range engine.CodeOf(p).Funcs {
			if f.Name != "Fib" {
				continue
			}
			for _, in := range f.Code {
				if in.Op == engine.OpCopyRecord {
					t.Error("read-only receiver cloned")
				}
				if in.Op == engine.OpCall {
					calls++
				}
			}
		}
		if calls != 2 {
			t.Fatal(calls)
		}
		q, err := reloadProgram(t, p)
		if err != nil {
			t.Fatal(err)
		}
		for _, prog := range []*engine.Program{p, q} {
			i, err := prog.New()
			if err != nil {
				t.Fatal(err)
			}
			fn, err := i.Bind("Run")
			if err != nil {
				t.Fatal(err)
			}
			for _, budget := range []int{1, engine.DefaultBudget} {
				fn.Budget = budget
				v, err := fn.Call()
				for steps := 0; errors.Is(err, engine.ErrBudget) && steps < 5000; steps++ {
					v, err = fn.Resume()
				}
				if err != nil || v.Int() != 55+432+5+1 {
					t.Fatal(v, err)
				}
			}
		}
	}
}

func TestRecordTransfer(t *testing.T) {
	const src = `
type Row struct { N int; A [2]int }
type Other Row
var alias *Row
var original Other

func makeRow(n int) Row { return Row{N:n} }
func through(n int) Row { return makeRow(n) }
func mutate(r Row) int { r.N++; return r.N }
func single(x any) int { return x.(Row).N }
func pair(x, y any) int { return x.(Row).N*10+y.(Row).N }
func fresh() int { return pair(through(1), Row{N:2}) + single((makeRow(3))) }
func named() (r Row) { alias = &r; r.N = 4; r.A[0] = 5; return }
func overwrite() int { alias.N = 7; alias.A[0] = 8; return 9 }
func snapshot(r Row, n int) int { return r.N*100 + r.A[0]*10 + n }
func deferred() Row {
	r := Row{N:6}
	defer func(){ r.N = 99 }()
	return r
}
func run() bool {
	if fresh()!=15 || mutate(through(6))!=7 { return false }
	if snapshot(named(), overwrite()) != 459 || alias.N != 7 { return false }
	original.N = 3
	if mutate(Row(original))!=4 || original.N!=3 { return false }
	return single(deferred())==6
}`
	for _, p := range statePrograms(t, src) {
		boxes := 0
		for _, name := range []string{"makeRow", "through", "fresh"} {
			for _, in := range compiledFunc(p, name).Code {
				switch in.Op {
				case engine.OpCopyRecord:
					t.Errorf("%s copied a fresh record", name)
				case engine.OpInterfaceBox:
					if in.D == in.A {
						boxes++
					}
				}
			}
		}
		if boxes != 3 {
			t.Errorf("got %d in-place boxes, want 3", boxes)
		}
		f := bindProgram(t, p)("run")
		f.Budget = 1
		v, err := f.Call()
		for err == engine.ErrBudget {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}

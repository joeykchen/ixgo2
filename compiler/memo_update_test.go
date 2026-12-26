//go:build !ixgo2_nomemo

package compiler

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/memo"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Memo planning must leave ordinary offsets inline. Replaying a field
// update uses the signed immediate even when its bits name a register.
func TestMemoImmediateOffsets(t *testing.T) {
	const src = `
func Add(x int) int { return x + 1 }
type Counter struct{ x int }
func (c *Counter) walk(n int) int {
	if n == 0 {
		c.x = c.x + 2
		c.x = c.x - 32768
		return 1
	}
	return c.walk(n-1) + c.walk(n-1)
}
func Run() int {
	c := Counter{x: 7}
	c.walk(12)
	return c.x
}`
	for _, p := range statePrograms(t, src) {
		if engine.CodeOf(p).MemoFields != nil {
			t.Fatal("unexpected value receiver metadata")
		}
		add := compiledFunc(p, "Add")
		if add.Memo || add.Size != 2 || len(add.Literals) != 0 || add.Code[0].Op != vm.IAddImm {
			t.Fatalf("Add: memo=%v size=%d literals=%v code=%v", add.Memo, add.Size, add.Literals, add.Code)
		}
		run := bindProgram(t, p)("Run")
		run.Budget = 2000
		if v, err := run.Call(); err != nil || v.Int() != 7+(2-32768)*(1<<12) {
			t.Fatal(v, err)
		}
	}
}

// The two methods share an update to x, but the helper also observes y.
// Only the x transform can be replayed with a different starting value.
// The exact-only call before the tree must leave no stale output indices.
func TestMemoAffineFields(t *testing.T) {
	const src = `
 type S struct{x int8; y,seed int}
 func(s *S) reset(n int)int{
  s.seed=1
  if n==0{return s.seed}
  return s.reset(n-1)+s.reset(n-1)
 }
 func(s *S) step(n int)int{
  s.x*=3
  s.y++
  if n==0{return 2*s.y+s.seed}
  return s.walk(n-1)
 }
 func(s *S) walk(n int)int{
  s.x-=int8(n)
  s.seed=7
  return s.step(n)+s.step(n)
 }
 func Run(n int)(int,int8,int){
  s:=&S{x:37}
  a:=s.reset(2)
  return a+s.walk(n),s.x,s.y
 }
 `
	plain := memoScript(t, false, src)("Run")
	for _, prog := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(prog).Funcs {
			if fn.Name == "step" {
				if !fn.Update.Exact() || !fn.Update.Mixed() {
					t.Fatal("missing mixed plan")
				}
				for _, field := range fn.Update.Fields[:fn.Update.Count] {
					if (field.Effect.Mode != memo.None) != (field.Path[0] == 1) {
						t.Fatal("invalid transform", field)
					}
				}
			}
		}
		fast := bindProgram(t, prog)("Run")
		for _, n := range []int{4, 12, 4} {
			expected, e := plain.Call(engine.Int(n))
			if e != nil {
				t.Fatal(e)
			}
			got, e := fast.Call(engine.Int(n))
			if e != nil {
				t.Fatal(e)
			}
			for j, v := range expected.Results() {
				if got.Results()[j].Interface() != v.Interface() {
					t.Fatal(n, got.Interface(), expected.Interface())
				}
			}
		}
	}
}

// The increment is read before the nested destination address is formed.
// Replaying a subtree must apply its delta to the current total.
func TestMemoNestedFieldOperand(t *testing.T) {
	const src = `
type Totals struct{ value int }
type Counter struct{ totals Totals; step int }
func (c *Counter) add(n int) {
	if n == 0 { c.totals.value += c.step; return }
	c.add(n-1)
	c.add(n-1)
}
func Run(step int) int {
	c := &Counter{step:step}
	c.add(12)
	return c.totals.value
}`
	for _, p := range statePrograms(t, src) {
		run := bindProgram(t, p)("Run")
		run.Budget = 1000
		for _, step := range []int{3, -2} {
			if got, err := run.Call(engine.Int(step)); err != nil || got.Int() != step<<12 {
				t.Fatal(step, got, err)
			}
		}
	}
}

// A paused load may outlive the value it read. Snapshot the actual field
// while suspended even though an ordinary memo key omits that field.
func TestMemoAffineEdit(t *testing.T) {
	const src = `
 type S struct{x int}
 var s S
 func(p *S) f(n int)int{
  if n==0{p.x*=3;p.x++;return 1}
  return p.f(n-1)+p.f(n-1)
 }
 func Run()int{s.x=2;s.f(1);return s.x}
 func Edit(){s.x=5}
 `
	for _, prog := range statePrograms(t, src) {
		bind := bindProgram(t, prog)
		f := bind("Run")
		pauseWrite(t, f, func() bool {
			top := currentFrame(f)
			return engine.PendingState(f) && top.Fn.Update.Mixed() && top.PC > 0 && top.Fn.Code[top.PC-1].Op == engine.OpReadRef
		})
		if _, e := bind("Edit").Call(); e != nil {
			t.Fatal(e)
		}
		f.Budget = 1
		if _, e := f.Resume(); e != engine.ErrBudget || engine.PendingState(f) {
			t.Fatal("stale ancestor", e)
		}
		f.Budget = engine.DefaultBudget
		if v, e := f.Resume(); e != nil || v.Int() != 22 {
			t.Fatal(v, e)
		}
	}
}

// Inputs and independent updates each fill a separate four-column table.
// A load of a field used as the other operand must remain in the key.
func TestMemoMixedColumns(t *testing.T) {
	const src = `
 type Pair struct{a int8;b uint8}
 type Box struct{p Pair;c,d int;delta,seed int;gain float64;open bool}
 func(s *Box) tree(n int)int{
  if n==0{
   s.p.a=s.p.a+int8(s.delta)
   s.p.b-=uint8(s.delta)
   s.c=s.c*s.seed
   s.d+=s.seed
   if s.open{return s.delta+s.seed+int(s.gain)}
   return 0
  }
  s.delta=3;s.seed=2;s.gain=2.5;s.open=true
  a:=s.tree(n-1)
  s.delta=7;s.seed=3;s.gain=2.5;s.open=false
  return a+s.tree(n-1)
 }
 func Run(n int)(int,int8,uint8,int,int){
  s:=&Box{p:Pair{126,1},c:2}
  a:=s.tree(n)
  return a,s.p.a,s.p.b,s.c,s.d
 }`
	plain := memoScript(t, false, src)("Run")
	for _, prog := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(prog).Funcs {
			if fn.Name == "tree" && (!fn.Memo || fn.Update.Count != 8 || fn.Update.Keys != 4) {
				t.Fatal("missing mixed columns", fn.Update)
			}
		}
		fast := bindProgram(t, prog)("Run")
		for _, n := range []int{3, 10, 2} {
			want, e := plain.Call(engine.Int(n))
			if e != nil {
				t.Fatal(e)
			}
			fast.Budget = 1
			got, e := fast.Call(engine.Int(n))
			for e == engine.ErrBudget {
				got, e = fast.Resume()
			}
			if e != nil || !reflect.DeepEqual(got.Interface(), want.Interface()) {
				t.Fatal(n, e, got.Interface(), want.Interface())
			}
		}
	}
}

func TestMemoExpandedAssignmentGuards(t *testing.T) {
	const src = `
 type S struct{x,y int}
 func(s *S) tree(n int){
  if n==0{s.x=s.x+s.x;s.y=s.x+1;return}
  s.tree(n-1)
  s.x=s.x+s.y
  s.tree(n-1)
 }
 func Run(n int)(int,int){s:=&S{1,2};s.tree(n);return s.x,s.y}
 `
	plain := memoScript(t, false, src)("Run")
	for _, prog := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(prog).Funcs {
			if fn.Name == "tree" && fn.Update != nil && fn.Update.Mixed() {
				t.Fatal("dependent input omitted", fn.Update)
			}
		}
		fast := bindProgram(t, prog)("Run")
		for n := range 8 {
			want, e := plain.Call(engine.Int(n))
			if e != nil {
				t.Fatal(e)
			}
			got, e := fast.Call(engine.Int(n))
			if e != nil || !reflect.DeepEqual(got.Interface(), want.Interface()) {
				t.Fatal(n, e, got.Interface(), want.Interface())
			}
		}
	}
}

const sumTree = `
func add(n int,p *float64,x float64) {
 if n==0{*p+=x;return}
 add(n-1,p,x);add(n-1,p,x)
}
func sub(n int,p *float32,x float32) {
 if n==0{*p-=x;return}
 sub(n-1,p,x);sub(n-1,p,x)
}
func round(n int,p *float64,x float64) {
 if n==0{*p+=x;*p-=x;return}
 round(n-1,p,x);round(n-1,p,x)
}
`

func TestMemoFloatBudget(t *testing.T) {
	for _, p := range statePrograms(t, sumTree) {
		bind := bindProgram(t, p)
		for _, name := range []string{"add", "sub"} {
			f := bind(name)
			f.Budget = 1000
			a, b := 3., float32(3)
			var err error
			if name == "add" {
				_, err = f.Call(engine.Int(20), engine.Pointer(&a), engine.Float(3))
			} else {
				_, err = f.Call(engine.Int(20), engine.Pointer(&b), engine.Float32(-3))
				a = float64(b)
			}
			if err != nil || a != 3+3*(1<<20) {
				t.Fatalf("%s got %v, %v", name, a, err)
			}
		}
	}
}

func TestMemoFloatOrder(t *testing.T) {
	slow, fast := memoScript(t, false, sumTree), memoScript(t, true, sumTree)
	cases := [][2]float64{
		{0, 1}, {-3, 2}, {1, -1}, {1, 1 << 54}, {1 << 53, 1}, {1 << 24, 1}, {(1 << 53) - 3, 1},
		{math.Copysign(0, -1), 0}, {math.Copysign(0, -1), math.Copysign(0, -1)},
		{0.1, 0.2}, {0, math.SmallestNonzeroFloat64}, {math.SmallestNonzeroFloat32, 1},
		{math.Inf(1), math.Inf(-1)}, {1, math.NaN()}, {math.Float64frombits(0x7ff0000000000123), 0},
	}
	for _, name := range []string{"add", "sub", "round"} {
		plain, cached := slow(name), fast(name)
		for _, pair := range cases {
			run := func(f *engine.Func) uint64 {
				x, y := pair[0], pair[1]
				a := float32(x)
				p, k := engine.Pointer(&x), engine.Float(y)
				if name == "sub" {
					p, k = engine.Pointer(&a), engine.Float32(float32(y))
				}
				if _, e := f.Call(engine.Int(6), p, k); e != nil {
					t.Fatal(e)
				}
				if name == "sub" {
					return uint64(math.Float32bits(a))
				}
				return math.Float64bits(x)
			}
			if want, got := run(plain), run(cached); got != want {
				t.Fatalf("%s%v got %x want %x", name, pair, got, want)
			}
		}
	}
}

func TestMemoFloatResume(t *testing.T) {
	f := memoScript(t, true, sumTree)("add")
	for _, val := range []float64{17, 0.1, 1 << 53, math.Copysign(0, -1)} {
		p := 0.
		pauseWrite(t, f, func() bool { return p == 16 }, engine.Int(8), engine.Pointer(&p), engine.Float(1))
		p = val
		want := p
		for range 256 - 16 {
			want++
		}
		if _, err := f.Resume(); err != nil || math.Float64bits(p) != math.Float64bits(want) {
			t.Fatal(p, want, err)
		}
	}
}

func TestMemoFloatFallback(t *testing.T) {
	for _, prog := range statePrograms(t, sumTree+`
func both() float64 {
 x:=0.0
 add(8,&x,0.1)
 x=0
 add(30,&x,1)
 return x
}
`) {
		bind := bindProgram(t, prog)
		f := bind("add")
		for _, cancel := range []bool{true, false} {
			x := 0.
			pauseWrite(t, f, func() bool { return engine.State(f).Cache.SumMisses == memo.SumMissLimit }, engine.Int(8), engine.Pointer(&x), engine.Float(0.1))
			if cancel {
				if err := f.Cancel(); err != nil {
					t.Fatal(err)
				}
			} else {
				want := 0.
				for range 256 {
					want += 0.1
				}
				if _, err := f.Resume(); err != nil || x != want {
					t.Fatal(x, want, err)
				}
			}
			if cache := &engine.State(f).Cache; cache.SumMisses != 0 || cache.Depth() != 0 || cache.Len() != 0 {
				t.Fatal("retained failed sum")
			}
			f.Budget = 1000
			x = 0
			if _, err := f.Call(engine.Int(30), engine.Pointer(&x), engine.Float(1)); err != nil || x != 1<<30 {
				t.Fatal(x, err)
			}
		}
		// A sibling tree in the same script invocation must still be eligible.
		both := bind("both")
		both.Budget = 10000
		if v, err := both.Call(); err != nil || v.Interface() != float64(1<<30) {
			t.Fatal(v, err)
		}
	}
}

const operandTree = `
 type Cell struct{x int}
 func(s *Cell) tree(n int,k *int){
  if n<0{if n == -2{s.tree(-1,k)};return}
  if n==0{s.x=*k*s.x;s.x=3+s.x;return}
  s.tree(n-1,k);s.tree(n-1,k)
 }
 func Run(k *int)int{s:=&Cell{1};s.tree(2,k);return s.x}
 func Alias()int{s:=&Cell{1};s.tree(2,&s.x);return s.x}
 func Skip()int{s:=&Cell{1};s.tree(-2,nil);return s.x}
`

func TestMemoOperandGuards(t *testing.T) {
	for _, p := range statePrograms(t, operandTree) {
		bind := bindProgram(t, p)
		for name, want := range map[string]int{"Alias": 132499, "Skip": 1} {
			if v, err := bind(name).Call(); err != nil || v.Int() != want {
				t.Fatal(name, v, err)
			}
		}
	}
}

// After the first load the pending leaf uses 2 even if the host writes 5.
// After the first completed leaf its cached effect must not be reused for 5.
func TestMemoOperandEdit(t *testing.T) {
	for _, p := range statePrograms(t, operandTree) {
		for _, completed := range []bool{false, true} {
			f := bindProgram(t, p)("Run")
			k := 2
			pauseWrite(t, f, func() bool {
				top := currentFrame(f)
				if !engine.PendingState(f) {
					return false
				}
				if completed {
					return engine.State(f).Cache.Len() != 0
				}
				return top.PC > 0 && top.Fn.Code[top.PC-1].Op == engine.OpReadRef
			}, engine.Pointer(&k))
			k = 5
			if v, e := f.Resume(); e != nil || v.Int() != 718 {
				t.Fatal(completed, v, e)
			}
		}
	}
}

// Both pointers move between parameter positions. The independent writes
// to x and exact assignments to seed must still refer to the same object.
func TestMemoOperandForwarding(t *testing.T) {
	const src = `
 type Cell struct{x,seed int}
 func child(n int,k *int,s *Cell){
  if n==0{s.x=*k*s.x;s.seed=3;return}
  s.tree(n-1,k)
 }
 func(s *Cell) tree(n int,k *int){
  s.x=s.x+*k
  child(n,k,s)
  s.seed=7
  child(n,k,s)
 }
 func Run(n int)(int,int){
  k:=5
  s:=&Cell{1,7}
  s.tree(n,&k)
  return s.x,s.seed
 }
 `
	plain := memoScript(t, false, src)("Run")
	want, err := plain.Call(engine.Int(10))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("Run")
		f.Budget = 2000
		got, err := f.Call(engine.Int(10))
		if err != nil || !reflect.DeepEqual(got.Interface(), want.Interface()) {
			t.Fatal(got, err, want)
		}
	}
}

func TestMemoOperandWrites(t *testing.T) {
	const src = `
 type Cell struct{x int}
 func(s *Cell) tree(n int,k *int){
  if n==0{s.x=*k*s.x;*k+=2;return}
  s.tree(n-1,k);s.tree(n-1,k)
 }
 func Run()int{k:=1;s:=&Cell{1};s.tree(2,&k);return s.x}
 `
	for _, p := range statePrograms(t, src) {
		if v, err := bindProgram(t, p)("Run").Call(); err != nil || v.Int() != 105 {
			t.Fatal(v, err)
		}
	}
}

func TestMemoUnusedPointerRelay(t *testing.T) {
	for _, p := range statePrograms(t, `
 func tree(n int,x,y,z *int){if n==0{*x+=1;return};tree(n-1,x,y,z);tree(n-1,x,y,z)}
 func Run() int {x:=0;tree(12,&x,nil,nil);return x}`) {
		f := bindProgram(t, p)("Run")
		f.Budget = 1000
		if v, e := f.Call(); e != nil || v.Int() != 4096 {
			t.Fatal(v, e)
		}
	}
}

func TestMemoOperandDuringHelper(t *testing.T) {
	for _, p := range statePrograms(t, `
 type S struct{x,y int}
 func(s *S) apply(k int){s.x+=k;s.y^=k}
 func(s *S) leaf(k *int){s.x+=1;s.apply(*k)}
 func(s *S) tree(n int,k *int)int{s.y^=1;if n==0{s.leaf(k);return 0};s.tree(n-1,k);return s.tree(n-1,k)}
 func Run(k *int)int{s:=&S{};s.tree(2,k);return s.x}`) {
		f := bindProgram(t, p)("Run")
		k := 2
		pauseWrite(t, f, func() bool {
			return engine.PendingState(f) && currentFrame(f).Fn.Name == "apply"
		}, engine.Pointer(&k))
		k = 5
		if v, e := f.Resume(); e != nil || v.Int() != 21 {
			t.Fatal(v, e)
		}
	}
}

func TestMemoShift(t *testing.T) {
	const src = `
 func shift(p *uint16,n int,k int64){
  if n<0{return}
  if n==0{*p<<=k; *p+=31; return}
  shift(p,n-1,k);shift(p,n-1,k)
 }`
	for _, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("shift")
		f.Budget = 1000
		for _, k := range []int64{-1, -256, math.MinInt64, 0, 1, 7, 8, 63, 64, math.MaxInt64} {
			const seed uint16 = 123
			x := seed
			if _, err := f.Call(engine.Pointer(&x), engine.Int(-1), engine.Int64(k)); err != nil || x != seed {
				t.Fatal(k, x, err)
			}
			_, err := f.Call(engine.Pointer(&x), engine.Int(12), engine.Int64(k))
			if k < 0 {
				if err == nil || !strings.Contains(err.Error(), "negative shift") || x != seed {
					t.Fatal(k, x, err)
				}
				continue
			}
			want := seed
			for range 1 << 12 {
				want = want<<k + 31
			}
			if err != nil || x != want {
				t.Fatal(k, x, want, err)
			}
		}
	}
}

func TestMemoShiftReceiver(t *testing.T) {
	const src = `
 type S struct{x int8;y uint16;count int16}
 func(s *S) step(k uint64){s.x<<=k; s.x=-s.x; s.x+=7}
 func(s *S) walk(n int,k uint64){
  if n==0{return}
  s.step(k);s.y<<=s.count+int16(n)
  s.walk(n-1,k);s.x=-s.x;s.walk(n-1,k)
 }
 func run(n int,k uint64,count int16)(int8,uint16,int16){
  s:=&S{-7,129,count};s.walk(n,k);return s.x,s.y,s.count
 }`
	plain := memoScript(t, false, src)("run")
	for _, prog := range statePrograms(t, src) {
		fast := bindProgram(t, prog)("run")
		fast.Budget = 10000
		for _, k := range []uint64{0, 1, 7, 8, 63, 64, 256, 1 << 63, math.MaxUint64} {
			args := []engine.Value{engine.Int(12), engine.Uint64(k), engine.Int16(3)}
			want, e1 := plain.Call(args...)
			got, e2 := fast.Call(args...)
			if e1 != nil || e2 != nil || !reflect.DeepEqual(want.Interface(), got.Interface()) {
				t.Fatal(k, want, got, e1, e2)
			}
		}
	}
}

// The helper never touches b, but a host edit to b inside the helper
// invalidates the pending leaf. The next leaf must see the original b.
func TestMemoHelperSnapshot(t *testing.T) {
	const src = `
 type S struct{a,b,c,d,e int}
 func(s *S) helper(){s.a=-s.a}
 func(s *S) walk(n int){
  if n==0{s.helper();s.b=-s.b;return}
  s.walk(n-1);s.a=1;s.b=2;s.walk(n-1)
 }
 func(s *S) many(){s.c=-s.c;s.d=-s.d;s.e=-s.e}
 func(s *S) wide(n int){
  if n==0{s.many();s.a=-s.a;s.b=-s.b;return}
  s.wide(n-1);s.wide(n-1)
 }
 var s S
 func Run()int{s.a=1;s.b=2;s.walk(1);return s.b}
 func Edit(){s.b=9}`
	for _, p := range statePrograms(t, src) {
		for _, f := range engine.CodeOf(p).Funcs {
			if (f.Name == "wide" || f.Name == "many") && f.Memo {
				t.Fatal("too many fields", f.Name)
			}
		}
		bind := bindProgram(t, p)
		run := bind("Run")
		pauseWrite(t, run, func() bool {
			return engine.PendingState(run) && currentFrame(run).Fn.Name == "helper"
		})
		if _, err := bind("Edit").Call(); err != nil {
			t.Fatal(err)
		}
		if v, err := run.Resume(); err != nil || v.Int() != -2 {
			t.Fatal(v, err)
		}
	}
}

func steppedUpdate(f *engine.Func, args ...engine.Value) error {
	f.Budget = 1
	_, err := f.Call(args...)
	for n := 1; err == engine.ErrBudget && n < 2000; n++ {
		_, err = f.Resume()
	}
	return err
}

func TestMemoAffine(t *testing.T) {
	const src = `
 func update(p *int,k int){*p*=k;*p+=3}
 func f(n int,p *int,k int){
   update(p,k)
   if n>0{f(n-1,p,k);*p*=2;f(n-1,p,k)}
   *p-=n
 }
 `
	slow, fast := memoScript(t, false, src)("f"), memoScript(t, true, src)("f")
	if !engine.State(fast).Entry.Memo {
		t.Fatal("missing helper plan")
	}
	for _, k := range []int{0, 1, -3, math.MaxInt, math.MinInt} {
		for _, n := range []int{0, 1, 7, 9} {
			a, b := 37, 37
			if _, e := slow.Call(engine.Int(n), engine.Pointer(&a), engine.Int(k)); e != nil {
				t.Fatal(e)
			}
			e := steppedUpdate(fast, engine.Int(n), engine.Pointer(&b), engine.Int(k))
			if a != b || e != nil || engine.State(fast).Cache.Depth() != 0 {
				t.Fatal(n, k, a, b, e)
			}
		}
	}
}

func TestMemoAffineWidth(t *testing.T) {
	const src = `
 func mul(n int,p *int8){
  if n==0{*p*=3;*p+=7;return}
  mul(n-1,p);*p-=int8(n);mul(n-1,p)
 }`
	a, b := int8(126), int8(126)
	slow, fast := memoScript(t, false, src)("mul"), memoScript(t, true, src)("mul")
	if !engine.State(fast).Entry.Memo {
		t.Fatal("missing narrow plan")
	}
	if _, e := slow.Call(engine.Int(11), engine.Pointer(&a)); e != nil {
		t.Fatal(e)
	}
	if e := steppedUpdate(fast, engine.Int(11), engine.Pointer(&b)); e != nil || a != b {
		t.Fatal(a, b, e)
	}
}

func TestMemoBitwise(t *testing.T) {
	const src = `
 func bit(p *int8,k int8){*p &= k; *p ^= 0x3d}
 func bits(p *int8,n int,k int8) {
  *p &^= int8(n)
  if n>0{bits(p,n-1,k);*p|=k;bits(p,n-1,k)} else {bit(p,k)}
  *p^=k
 }
 `
	slow, fast := memoScript(t, false, src)("bits"), memoScript(t, true, src)("bits")
	if !engine.State(fast).Entry.Memo {
		t.Fatal("bitwise recursion missing")
	}
	for _, k := range []int8{0, -1, 3, 5, -128} {
		for _, n := range []int{0, 3, 9} {
			a, b := int8(-17), int8(-17)
			if _, err := slow.Call(engine.Pointer(&a), engine.Int(n), engine.Int8(k)); err != nil {
				t.Fatal(err)
			}
			if err := steppedUpdate(fast, engine.Pointer(&b), engine.Int(n), engine.Int8(k)); err != nil || a != b || engine.State(fast).Cache.Depth() != 0 {
				t.Fatal(n, k, a, b, err)
			}
		}
	}
}

func TestMemoMixedPlans(t *testing.T) {
	src := `
 func mixed(p *int,n int) {
  if n<2{*p^=3;*p+=n;return}
  mixed(p,n-1);mixed(p,n-2)
 }
 func first(p *int,n int){*p ^= n; if n>0{second(p,n-1);second(p,n-1)}}
 func second(p *int,n int){*p += n; if n>0{first(p,n-1);first(p,n-1)}}
 `
	plain, cached := memoScript(t, false, src), memoScript(t, true, src)
	for _, name := range []string{"mixed", "first", "second"} {
		fast := cached(name)
		if engine.State(fast).Entry.Memo {
			t.Fatal("mixed operations eligible", name)
		}
		a, b := 127, 127
		if _, e := plain(name).Call(engine.Pointer(&a), engine.Int(6)); e != nil {
			t.Fatal(e)
		}
		if _, e := fast.Call(engine.Pointer(&b), engine.Int(6)); e != nil || a != b {
			t.Fatal(name, a, b, e)
		}
	}
}

func TestMemoUpdateImage(t *testing.T) {
	const src = `package main
 func add(p *int,n int){if n<2{*p+=n;return};add(p,n-1);add(p,n-2)}
 func mul(p *int,n int){if n<2{*p*=3;return};mul(p,n-1);mul(p,n-2)}
 func helper(p *int,n int){if n==0{return};*p ^= 5;helper(p,n-1)}
 func bits(p *int,n int){if n<2{*p ^= n;return};bits(p,n-1);helper(p,1);bits(p,n-2)}
 func unsafeUpdate(p *int,n int){if n==0{*p+=*p;return};unsafeUpdate(p,n-1);unsafeUpdate(p,n-1)}
 `
	p, err := (Options{Memoize: true}).CompileFiles(map[string]string{"x.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(s string) *engine.Function { return compiledFunc(p, s) }
	for _, name := range []string{"add", "mul", "bits", "helper"} {
		if !get(name).Memo {
			t.Fatal(name)
		}
	}
	// Trimming away the branching caller leaves only linear recursion.
	only := reloadEntry(t, p, "helper")
	helper := compiledFunc(only, "helper")
	if helper.Memo || !get("helper").Memo {
		t.Fatal("entry-point selection changed the wrong memo plan")
	}
	helper.Memo = true
	if _, err := reloadProgram(t, only); err == nil || !strings.Contains(err.Error(), "invalid memo plan") {
		t.Fatalf("standalone linear update: %v", err)
	}
	// A loader must not opt in a function omitted from the requested plans.
	get("mul").Memo = false
	q, err := reloadProgram(t, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range engine.CodeOf(q).Funcs {
		if fn.Memo != engine.CodeOf(p).Funcs[fn.ID].Memo || fn.Memo != (fn.Update != nil) {
			t.Fatal("unexpected update plan", fn.Name)
		}
	}
	get("helper").Memo = false
	if _, e := reloadProgram(t, p); e == nil {
		t.Fatal("missing callee accepted")
	}
	get("helper").Memo = true
	get("unsafeUpdate").Memo = true
	if _, e := reloadProgram(t, p); e == nil {
		t.Fatal("unsafe update accepted")
	}
}

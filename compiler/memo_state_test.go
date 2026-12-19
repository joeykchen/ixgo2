//go:build !ixgo2_nomemo

package compiler

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/memo"
)

const resetTree = `func tree(n int,p *int)int{
 if n==0{*p*=3;return *p}
 *p=7; a:=tree(n-1,p)
 *p=7; b:=tree(n-1,p)
 return a*100+b
}`

func TestMemoStateSuspension(t *testing.T) {
	for _, prog := range statePrograms(t, resetTree) {
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("tree")
		if err != nil {
			t.Fatal(err)
		}
		for _, cancel := range []bool{true, false} {
			p := 5
			f.Budget = 1
			_, err = f.Call(engine.Int(2), engine.Pointer(&p))
			for n := 0; n < 50 && err == engine.ErrBudget && (!engine.PendingState(f) || engine.State(f).Cache.State.Depth() != 2); n++ {
				_, err = f.Resume()
			}
			if err != engine.ErrBudget || !engine.PendingState(f) || engine.State(f).Cache.State.Depth() != 2 || p != 7 {
				t.Fatal("missing nested state", p, err)
			}
			p = 11
			if cancel {
				if err = f.Cancel(); err != nil || p != 11 {
					t.Fatal(p, err)
				}
			} else {
				f.Budget = 1000
				v, err := f.Resume()
				// Only the first leaf saw the external write. Caching either it
				// or its parent under the old key would also change a later leaf.
				if err != nil || v.Int() != (33*100+21)*100+(21*100+21) || p != 21 {
					t.Fatal(v, p, err)
				}
			}
			if engine.PendingState(f) || engine.State(f).Cache.Len() != 0 || engine.State(f).Cache.State.Outputs() != 0 {
				t.Fatal("retained state")
			}
			f.Budget = 1000
			if _, err := f.Call(engine.Int(24), engine.Pointer(&p)); err != nil || p != 21 {
				t.Fatal(err, p)
			}
		}
	}
}

func TestMemoStateGuards(t *testing.T) {
	bind := memoScript(t, true, `
 func optional(n int,p *int)int{
  if n<=0{if n<0{*p=4};return 1}
  return optional(n-1,p)+optional(n-1,p)
 }
 var calls int
 func noisy(n int,p *int){calls++;if n>0{*p=1;noisy(n-1,p);noisy(n-1,p)}}
 func swapped(n int,a,b *int){if n>0{*a=2;swapped(n-1,a,b);swapped(n-1,b,a)}}
 func bad(n int,p *int){if n==0{*p/=n;return};*p=7;bad(n-1,p);bad(n-1,p)}
 func other(n int,p *int) { if n<=0{return}; t:=1;*p=2;other(n-1,&t);other(n-1,p) }
 `)
	for _, name := range []string{"noisy", "swapped", "other"} {
		if engine.State(bind(name)).Entry.Memo {
			t.Fatal("unsafe plan", name)
		}
	}
	f := bind("optional")
	if !engine.State(f).Entry.Memo {
		t.Fatal("expected conditional write")
	}
	if v, err := f.Call(engine.Int(4), engine.Pointer[int](nil)); err != nil || v.Int() != 16 {
		t.Fatal(v, err)
	}
	f = bind("bad")
	for range 2 {
		p := 3
		_, err := f.Call(engine.Int(5), engine.Pointer(&p))
		var fault *engine.PanicError
		if !errors.As(err, &fault) || p != 7 || engine.PendingState(f) || engine.State(f).Cache.Len() != 0 {
			t.Fatal(p, err)
		}
	}
}

func TestMemoStateBound(t *testing.T) {
	f := memoScript(t, true, `
 func f(n int,p *int){if n<=0{return};*p=7;f(n-1,p);if n==1{f(n-1,p)}}
 `)("f")
	if !engine.State(f).Entry.Memo {
		t.Fatal("missing plan")
	}
	p := 0
	f.Budget = 37
	_, err := f.Call(engine.Int(memo.Limit+50), engine.Pointer(&p))
	peak := 0
	for err == engine.ErrBudget {
		peak = max(peak, engine.State(f).Cache.State.Outputs())
		_, err = f.Resume()
	}
	if err != nil || p != 7 || peak != memo.Limit {
		t.Fatal(err, p, peak)
	}
}

// A host can replace a quiet NaN by a signaling NaN between sibling
// calls, or request a native address after the first leaf has run.
func TestMemoStateFloat32Bits(t *testing.T) {
	const src = `var X float32
 func f(n int,p *float32,x float32){
 if n==0{*p=x;return}
 f(n-1,p,x);f(n-1,p,x)
 }
 func run(){f(1,&X,3.25)}
 `
	for _, prog := range compileAndReload(t, Options{Memoize: engine.MemoEnabled, ExposeMethods: true}, "package main\n"+src) {
		for _, mode := range []string{"external", "global", "first-address"} {
			t.Run(mode, func(t *testing.T) {
				i, err := prog.New()
				if err != nil {
					t.Fatal(err)
				}
				global := func() *float32 {
					a, ok := i.GlobalAddr("X")
					if !ok {
						t.Fatal("no X")
					}
					return a.(*float32)
				}
				p := new(float32)
				if mode == "global" {
					p = global()
				}
				*p = math.Float32frombits(0x7fc00123)
				entry, args := "f", []engine.Value{engine.Int(1), engine.Pointer(p), engine.Float32(*p)}
				if mode == "first-address" {
					entry, args = "run", nil
				}
				fn, err := i.Bind(entry)
				if err != nil {
					t.Fatal(err)
				}
				fn.Budget = 1
				_, err = fn.Call(args...)
				for n := 0; n < 50 && err == engine.ErrBudget && engine.State(fn).Cache.Len() == 0; n++ {
					_, err = fn.Resume()
				}
				if err != engine.ErrBudget || engine.State(fn).Cache.Len() != 1 {
					t.Fatal(err, engine.State(fn).Cache.Len())
				}
				want := uint32(0x7fc00123)
				if mode == "first-address" {
					p = global()
					*p = 0
					want = math.Float32bits(3.25)
				} else {
					*p = math.Float32frombits(0x7f800123)
				}
				fn.Budget = 1000
				if _, err = fn.Resume(); err != nil || math.Float32bits(*p) != want {
					t.Fatalf("after resume %#x, want %#x, err %v", math.Float32bits(*p), want, err)
				}
			})
		}
	}
}

const memoWriteScript = `
func add(n int,p *int){
 if n<0{return}
 if n<2{*p+=n;return}
 add(n-1,p);add(n-2,p)
}
`

// Stop just after an observable write, never between loading and storing p.
func pauseWrite(t *testing.T, f *engine.Func, ready func() bool, args ...engine.Value) {
	t.Helper()
	f.Budget = 1
	_, err := f.Call(args...)
	for n := 1; n < 10000 && err == engine.ErrBudget; n++ {
		if ready() {
			f.Budget = engine.DefaultBudget
			return
		}
		_, err = f.Resume()
	}
	t.Fatalf("no suspension after write: %v", err)
}

func TestMemoWriteSuspend(t *testing.T) {
	f := memoScript(t, true, memoWriteScript)("add")
	p := 0
	pauseWrite(t, f, func() bool { return p == 1 }, engine.Int(12), engine.Pointer(&p))
	// External changes belong to the current invocation only. A cached
	// subtree must not apply this adjustment again.
	p += 103
	if _, err := f.Resume(); err != nil || p != 247 {
		t.Fatal(p, err)
	}
	p = math.MaxInt - 100
	if _, err := f.Call(engine.Int(12), engine.Pointer(&p)); err != nil || p != math.MinInt+43 {
		t.Fatal(p, err)
	}
}

func TestMemoWriteCancelAndRecover(t *testing.T) {
	f := memoScript(t, true, memoWriteScript+`
 func run(n int,p *int)(result int) {
  defer func(){if recover()!=nil{result=-1}}()
  add(n,p)
  return *p
 }`)("run")
	p := 0
	pauseWrite(t, f, func() bool { return p >= 8 }, engine.Int(12), engine.Pointer(&p))
	old := p
	if err := f.Cancel(); err != nil || p != old {
		t.Fatal(p, err)
	}
	if v, e := f.Call(engine.Int(12), engine.Pointer[int](nil)); e != nil || v.Int() != -1 || p != old {
		t.Fatal(p, v, e)
	}
	if v, e := f.Call(engine.Int(12), engine.Pointer(&p)); e != nil || v.Int() != old+144 || p != old+144 {
		t.Fatal(p, v, e)
	}
}

func TestMemoWriteReceiverSuspend(t *testing.T) {
	bind := memoScript(t, true, `
 type T struct{X int}
 func(s *T) F(n int){if n<2{s.X+=n;return};s.F(n-1);s.F(n-2)}
 var obj T
 func Add(n int){obj.F(n)}
 func Read()int{return obj.X}
 func Replace(){obj=T{X:104}}`)
	f, get := bind("Add"), bind("Read")
	read := func() int {
		v, e := get.Call()
		if e != nil {
			t.Fatal(e)
		}
		return v.Int()
	}
	pauseWrite(t, f, func() bool { return read() == 1 }, engine.Int(12))
	if _, e := bind("Replace").Call(); e != nil {
		t.Fatal(e)
	}
	if _, e := f.Resume(); e != nil {
		t.Fatal(e)
	}
	if v := read(); v != 247 {
		t.Fatal(v)
	}
}

func TestMemoWriteNil(t *testing.T) {
	f := memoScript(t, true, memoWriteScript)("add")
	if _, err := f.Call(engine.Int(-1), engine.Pointer[int](nil)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err := f.Call(engine.Int(4), engine.Pointer[int](nil))
		var pe *engine.PanicError
		if !errors.As(err, &pe) || pe.Function != "add" || !strings.Contains(err.Error(), "nil pointer") {
			t.Fatal(err)
		}
	}
}

func TestMemoWriteSkipped(t *testing.T) {
	// A cached path with no store must not dereference a nil argument.
	f := memoScript(t, true, `
 func skip(n int,p *int){if n<2{if n<0{*p+=n};return};skip(n-1,p);skip(n-2,p)}
 `)("skip")
	if _, err := f.Call(engine.Int(10), engine.Pointer[int](nil)); err != nil {
		t.Fatal(err)
	}
}

func TestMemoWritePartialPanic(t *testing.T) {
	f := memoScript(t, true, `
 func f(n int,p *int){if n==0{*p+=7;return};f(n-1,p);f(n-1,nil)}
 `)("f")
	for range 2 {
		p := 1
		if _, e := f.Call(engine.Int(6), engine.Pointer(&p)); e == nil || !strings.Contains(e.Error(), "nil pointer") || p != 8 {
			t.Fatal(p, e)
		}
	}
}

func TestMemoWriteConditionalTarget(t *testing.T) {
	f := memoScript(t, true, `
 type T struct{X int}
 func(s *T) Rec(n int){
  if n<2{s.X+=n;return}
  s.Rec(n-1)
  q:=s
  if n==5{q=nil}
  q.Rec(n-2)
 }
 func Run(n int)(result int){
  t:=&T{X:17}
  defer func(){if recover()!=nil{result=-t.X}}()
  t.Rec(n)
  return t.X
 }`)("Run")
	// n=5 faults on the right branch after Rec(4) completes.
	for _, tc := range []struct{ n, want int }{{4, 20}, {8, -20}, {5, -20}, {4, 20}} {
		if v, e := f.Call(engine.Int(tc.n)); e != nil || v.Int() != tc.want {
			t.Fatal(tc.n, v, e)
		}
	}
}

func TestMemoWriteHooks(t *testing.T) {
	f := memoScript(t, true, memoWriteScript)("add")
	var p, enter, leave int
	engine.State(f).Instance.SetFuncHook(func(engine.DebugInfo) { enter++; p += 2 }, func(engine.DebugInfo) { leave++; p-- })
	if _, err := f.Call(engine.Int(8), engine.Pointer(&p)); err != nil || enter != 67 || leave != 67 || p != 88 {
		t.Fatal(p, enter, leave, err)
	}
}

func TestMemoWriteWidth(t *testing.T) {
	f := memoScript(t, true, `
 func add(n int,p *int8){if n<2{*p+=int8(n);return};add(n-1,p);add(n-2,p)}
 `)("add")
	p := int8(123)
	if _, err := f.Call(engine.Int(12), engine.Pointer(&p)); err != nil || p != 11 {
		t.Fatal(p, err)
	}
}

func TestMemoWriteAlias(t *testing.T) {
	f := memoScript(t, true, `
 func alias(n int,p,q *int){if n==0{*p+=*q;return};alias(n-1,p,q);alias(n-1,p,q)}
 `)("alias")
	p := 3
	if _, e := f.Call(engine.Int(4), engine.Pointer(&p), engine.Pointer(&p)); e != nil || p != 3<<16 {
		t.Fatal(p, e)
	}
	p, q := 3, 2
	if _, e := f.Call(engine.Int(4), engine.Pointer(&p), engine.Pointer(&q)); e != nil || p != 35 || q != 2 {
		t.Fatal(p, q, e)
	}
}

func TestMemoWriteFallback(t *testing.T) {
	const source = `
 type State struct{ X,Y int }
 func(s *State) Left(n int){if n==0{s.X+=2;return};s.Right(n-1);s.Left(n-1)}
 func(s *State) Right(n int){if n==0{s.Y+=7;return};s.Right(n-1);s.Left(n-1)}
 func(s *State) Nonlinear(n int){if n==0{s.X*=s.X;return};s.Nonlinear(n-1);s.Nonlinear(n-1)}
 func(s *State) Mixed(n int){if n==0{s.X^=3;s.X+=2;return};s.Mixed(n-1);s.Mixed(n-1)}
 func(s *State) Between(n int){if n==0{s.X*=3;s.X+=7;return};s.Between(n-1);s.X+=n;s.Between(n-1)}
 func(s *State) Conditional(n int){if n==0{if s.X%3!=0{s.X++};return};s.Conditional(n-1);s.Conditional(n-1)}
 func(s *State) Cross(n int){if n==0{s.X+=s.Y;s.Y+=s.X;return};s.Cross(n-1);s.Cross(n-1)}
 func(s *State) Rebound(n int){if n==0{s.X++;return};s.Rebound(n-1);s=&State{};s.Rebound(n-1)}
 func(s *State) Nil(n int){if n<0{return};if n==0{s.X++;return};s.Nil(n-1);s.Nil(n-1)}
 func(s *State) Escaped(n int){if n==0{s.X++;return};old:=s.X;s.Escaped(n-1);s.X=old*3;s.Escaped(n-1)}
 func addFloat(n int, p *float64){if n==0{*p+=1;return};addFloat(n-1,p);addFloat(n-1,p)}
 func Run(n int) (int,int,int,int,int,int,int,int,int,int,float64){
 var s *State;s.Nil(-1)
 s=&State{X:3,Y:1};s.Left(n);a,b:=s.X,s.Y
 s.X=3;s.Nonlinear(n);c:=s.X
 s.X=3;s.Mixed(n);d:=s.X
 s.X=7;s.Between(n);e:=s.X
 s.X=1;s.Conditional(n);f:=s.X
 s.X=3;s.Y=1;s.Cross(n);g,h:=s.X,s.Y
 s.X=0;s.Rebound(n);i:=s.X
 s.X=9;s.Escaped(n);j:=s.X
 v:=float64(1<<53);addFloat(n,&v)
 return a,b,c,d,e,f,g,h,i,j,v
 }
 `
	plain, fast := memoScript(t, false, source)("Run"), memoScript(t, true, source)("Run")
	for n := 1; n <= 7; n++ {
		want, e1 := plain.Call(engine.Int(n))
		got, e2 := fast.Call(engine.Int(n))
		if e1 != nil || e2 != nil || !reflect.DeepEqual(want.Interface(), got.Interface()) {
			t.Fatalf("n=%d plain=%v,%v cached=%v,%v", n, want.Interface(), e1, got.Interface(), e2)
		}
	}
}

func TestMemoWriteForwarding(t *testing.T) {
	const src = `
 func f(x uint8,a,b,p *uint8){ if x<2{*p+=x;return};g(p,x-1,a,b);g(p,x-2,b,a)}
 func g(p *uint8,x uint8,b,a *uint8){if x<2{*p+=x;return};f(x-1,b,a,p);f(x-2,a,b,p)}
 func swap(x uint8,p,q *uint8){if x<2{*p+=x;return};swap(x-1,p,q);swap(x-2,q,p)}
 func read(x uint8,p,q *uint8){if x<2{*p+=*q;return};read(x-1,p,q);read(x-2,p,q)}
 `
	bind := memoScript(t, true, src)
	for _, name := range []string{"swap", "read"} {
		if engine.State(bind(name)).Entry.Memo {
			t.Fatal("accepted", name)
		}
	}
	f := bind("f")
	if !engine.State(f).Entry.Memo {
		t.Fatal("no forwarded plan")
	}
	f.Budget = 10000
	p := byte(250)
	if _, e := f.Call(engine.Byte(40), engine.Pointer(&p), engine.Pointer[byte](nil), engine.Pointer(&p)); e != nil || p != (250+102334155)%256 {
		t.Fatal(p, e)
	}
}

// The children pass identical arguments. Only fields beyond A distinguish
// the first two inputs. The last child must also restore the cached writes.
func TestMemoFieldInputs(t *testing.T) {
	const src = `
type State struct{ A, B int; C bool; D float64; Extra int }
func(s *State) Walk(n int) int{
 if n==0{
  v:=s.B
  if s.C{v+=int(s.D)}
  s.A=10;s.B=11;s.C=false;s.D=12.5
  return v
 }
 s.A=3;s.B=7;s.C=false;s.D=1.5
 a:=s.Walk(n-1)
 s.A=3;s.B=9;s.C=true;s.D=2.5
 b:=s.Walk(n-1)
 s.A=3;s.B=7;s.C=false;s.D=1.5
 c:=s.Walk(n-1)
 return 10000*a+100*b+c
}
func(s *State) Wide(n int){
 if n<1{return}
 s.A=1;s.B=2;s.C=true;s.D=4.0;s.Extra=5
 s.Wide(n-1);s.Wide(n-1)
}
func(s *State) Unknown(n int)int{
 if n==0{return s.Extra}
 s.A=1;s.B=2
 return s.Unknown(n-1)+s.Unknown(n-1)
}
func Run()int{
 s:=&State{Extra:8}
 x:=s.Walk(1)
 if s.A!=10||s.B!=11||s.C||s.D!=12.5||s.Extra!=8{panic("field write")}
 return x
}`
	for _, prog := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(prog).Funcs {
			switch fn.Name {
			case "Walk":
				if !fn.Memo || fn.Update.Count != 4 {
					t.Fatal("missing field plan", fn.Update)
				}
			case "Wide", "Unknown":
				if fn.Memo {
					t.Fatal("unsafe plan", fn.Name)
				}
			}
		}
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("Run")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if got, e := f.Call(); e != nil || got.Int() != 71107 {
				t.Fatal(got, e)
			}
		}
	}
}

// A receiver can expose more distinct states than the memo table can
// hold before reaching the VM stack limit. Each leaf creates two.
func TestMemoFieldLimit(t *testing.T) {
	f := memoScript(t, true, `
 type Pair struct{A,B int}
 func(s *Pair) F(n int)int{
  if n==0{s.A=-s.A;return 0}
  s.A=n;s.B=1
  s.F(0)
  return 1+s.F(n-1)
 }
 func Run(n int)int{p:=&Pair{};return p.F(n)}`)("Run")
	f.Budget = 101
	v, e := f.Call(engine.Int(memo.Limit + 32))
	peak := 0
	for e == engine.ErrBudget {
		if s := engine.State(f).Cache.State; s != nil {
			peak = max(peak, s.Tuples())
		}
		v, e = f.Resume()
	}
	if e != nil || v.Int() != memo.Limit+32 || peak != memo.TupleLimit || engine.PendingState(f) {
		t.Fatal(v, e, peak)
	}
}

// A single leaf visits more distinct receiver states than fit in the
// memo table. A host edit at the last suspension belongs only to this leaf.
func TestMemoStateTransientFields(t *testing.T) {
	const src = `type S struct{a,b int}
 var s S
 func (p *S) F(n,last int)(int,int){
  if n==0{
   for i:=1;i<=last;i++{p.a=i}
   out:=p.a
   p.a=0;p.b=0
   return out,0
  }
  a,_:=p.F(n-1,last)
  b,_:=p.F(n-1,last)
  return a,b
 }
 func Run(last int)(int,int){return s.F(1,last)}
 func Edit(last int)bool{if s.a!=last{return false};s.a++;return true}`
	const last = memo.TupleLimit + 1
	for _, p := range statePrograms(t, src) {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("Run")
		if err != nil {
			t.Fatal(err)
		}
		edit, err := i.Bind("Edit")
		if err != nil {
			t.Fatal(err)
		}
		f.Budget = 1
		arg := engine.Int(last)
		_, err = f.Call(arg)
		for cut := 0; err == engine.ErrBudget && cut < 10*last; cut++ {
			changed, e := edit.Call(arg)
			if e != nil {
				t.Fatal(e)
			}
			if changed.Bool() {
				break
			}
			_, err = f.Resume()
		}
		if err != engine.ErrBudget || !engine.PendingState(f) {
			t.Fatal("missing pending leaf", err)
		}
		f.Budget = engine.DefaultBudget
		v, err := f.Resume()
		if got := v.Results(); err != nil || len(got) != 2 || got[0].Int() != last+1 || got[1].Int() != last {
			t.Fatal(v.Interface(), err)
		}
	}
}

// Two siblings use the same child field number. Only a full path
// distinguishes them. A replacement during suspension invalidates
// the pending leaf and its caller, not later calls on the new parent.
func TestMemoNestedFields(t *testing.T) {
	const src = `
 type Leaf struct{x int}
 type Pair struct{left,right Leaf}
 type Root struct{pair Pair; unused string}
 var g Root
 func(s *Root) tree(n int)int{
  if n==0{
   result:=10*s.pair.left.x+s.pair.right.x
   s.pair.left.x=4;s.pair.right.x=5
   return result
  }
  s.pair.left.x=1;s.pair.right.x=2
  a:=s.tree(n-1)
  s.pair.left.x=1;s.pair.right.x=2
  return 100*a+s.tree(n-1)
 }
 func Run()int{g.unused="kept";v:=g.tree(1);if g.unused!="kept"||g.pair.left.x!=4||g.pair.right.x!=5{panic("state")};return v}
 func Edit(){g.pair=Pair{Leaf{8},Leaf{9}}}
 `
	for _, prog := range statePrograms(t, src) {
		bind := bindProgram(t, prog)
		f := bind("Run")
		for _, cancel := range []bool{false, true} {
			pauseWrite(t, f, func() bool {
				return engine.PendingState(f) && currentFrame(f).PC == 0
			})
			if _, e := bind("Edit").Call(); e != nil {
				t.Fatal(e)
			}
			if cancel {
				if e := f.Cancel(); e != nil {
					t.Fatal(e)
				}
			} else if v, e := f.Resume(); e != nil || v.Int() != 8912 {
				t.Fatal(v, e)
			}
			if v, e := f.Call(); e != nil || v.Int() != 1212 {
				t.Fatal(v, e)
			}
		}
	}
}

func TestMemoNestedGuards(t *testing.T) {
	const src = `
 type A struct{x int}
 type B struct{a A}
 type C struct{b B}
 type D struct{c C}
 type E struct{d D;p *A}
 func (s *E) Deep(n int){s.d.c.b.a.x=9;if n>0{s.Deep(n-1);s.Deep(n-1)}}
 func (s *E) Indirect(n int){s.p.x=9;if n>0{s.Indirect(n-1);s.Indirect(n-1)}}
 func (s *A) child(n int){s.x=0;if n>0{s.child(n-1);s.child(n-1)}}
 func (s *B) Projected(n int){s.a.x=4;if n>0{s.Projected(n-1);s.a.child(n-1)}}
 func (s *D) Four(n int){if n<0{return};s.c.b.a.x=1;if n>0{s.Four(n-1);s.Four(n-1)}}
 func Run(){var s *D;s.Four(-1)}
 `
	for _, p := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(p).Funcs {
			switch fn.Name {
			case "Deep", "Indirect", "Projected":
				if fn.Memo {
					t.Fatal(fn.Name, "unsafe plan")
				}
			case "Four":
				if !fn.Memo {
					t.Fatal("missing plan")
				}
			}
		}
		if _, e := bindProgram(t, p)("Run").Call(); e != nil {
			t.Fatal(e)
		}
	}
}

// The helper only sees the counter. The caller also reads an offset and
// resets a sibling. An external edit while inside the helper invalidates
// both activations, including state absent from the helper's own body.
func TestMemoNestedMutual(t *testing.T) {
	const src = `
 type Leaf struct{counter int8}
 type S struct{v Leaf;offset int8;state int}
 var s S
 func(p *S) walk(n int)int{
  if n==0 {p.v.counter+=p.offset;return int(p.v.counter)+p.state}
  p.state=7
  a:=p.step(n-1);p.offset=1;return a+p.step(n-1)
 }
 func(p *S) step(n int)int{p.v.counter*=0;return p.walk(n)}
 func Run()int{s=S{offset:1};return s.walk(2)}
 func Edit(){s.offset=3}
 `
	for _, prog := range statePrograms(t, src) {
		bind := bindProgram(t, prog)
		f := bind("Run")
		for _, cancel := range []bool{false, true} {
			pauseWrite(t, f, func() bool {
				return engine.PendingState(f) && currentFrame(f).Fn.Name == "step"
			})
			if _, err := bind("Edit").Call(); err != nil {
				t.Fatal(err)
			}
			if cancel {
				if e := f.Cancel(); e != nil {
					t.Fatal(e)
				}
			} else if v, e := f.Resume(); e != nil || v.Int() != 34 {
				t.Fatal(v, e)
			}
			if v, e := f.Call(); e != nil || v.Int() != 32 {
				t.Fatal(v, e)
			}
		}
	}
}

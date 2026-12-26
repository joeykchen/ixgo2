package runtime_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestChannels(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      any
	}{
		{"functionChannel", `type Formatter func(int) int
            func id[T any](x T)T{return x}
            func f()bool{
                ch:=make(chan Formatter,2)
                n:=2
                ch<-func(i int)int{return i+n}
                ch<-id[int]
                n++
                close(ch)
                if (<-ch)(4)!=7{return false}
                select{case fn:=<-ch:if fn(9)!=9{return false};default:return false}
                fn,ok:=<-ch
                return fn==nil&&!ok
            }`, true},
		{"recordSnapshot", `type Child struct{ Data [128]int }
			type S struct{ Child; P *int; Shared []int }
			func f()bool{
				q:=make(chan S,1)
				n:=1
				s:=S{Child{[128]int{7}},&n,[]int{2}}
				a:=s.Data[:]
				q<-s
				a[0]=9
				s.Shared[0]=3
				close(q)
				got,ok:=<-q
				if !ok || got.Data[0]!=7 || got.Shared[0]!=3{return false}
				*got.P=42
				got.Data[0]=11
				z:=<-q
				z.Data[0]=8
				zero,ok:=<-q
				return !ok&&zero.Data[0]==0&&zero.P==nil&&zero.Shared==nil&&s.Data[0]==9&&n==42
			}`, true},
		{"recordSelect", `type S struct{ Data [128]int }
			func change(s *S)S{s.Data[0]=9;return *s}
			func f()bool{
				q:=make(chan S,1)
				var off chan S
				s:=S{[128]int{7}}
				select{case q<-s:case off<-change(&s):return false}
				close(q)
				var v S
				select{case v=<-q:if v.Data[0]!=7||s.Data[0]!=9{return false};case <-off:return false}
				select{case x,ok:=<-q:if ok||x.Data[0]!=0{return false};default:return false}
				select{case x,ok:=<-q:return !ok&&x.Data[0]==0;case <-off:return false}
			}`, true},
		{"recordIdentity", `import "reflect"
			type S struct{N int; Next chan S}
			type Alias = S
			type Other S
			type Queue chan S
			func f()bool{
				q:=make(Queue,1)
				var send chan<- Alias=q
				var recv <-chan S=q
				if _,ok:=any(q).(chan Other);ok{return false}
				if _,ok:=any(q).(chan S);ok{return false}
				if _,ok:=any(send).(<-chan S);ok{return false}
				var off chan S
				s:=any(send).(chan<- S)
				s<-S{5,q}
				close(q)
				if len(s)!=1 || cap(recv)!=1 || len(off)!=0 || cap(off)!=0{return false}
				if reflect.ValueOf(recv).Len()!=1 || reflect.ValueOf(s).Cap()!=1{return false}
				if reflect.ValueOf(off).Len()!=0 || reflect.ValueOf(off).Cap()!=0{return false}
				total:=0
				for x:=range recv{if x.Next!=q{return false};total+=x.N}
				return total==5&&recv==q&&s==q&&off==nil&&any(off)!=nil&&reflect.TypeOf(s).Elem()==reflect.TypeOf(S{})
			}`, true},
		{"recordExchange", `func f()bool{
				q:=make(chan struct{N int})
				done:=make(chan struct{})
				go func(){select{case q<-struct{N int}{42}:};close(done)}()
				got:=<-q
				_,ok:=<-done
				return got.N==42&&!ok
			}`, true},
		{"numericIdentity", `import "reflect"
			type N int16
			type M int16
			type Alias = N
			type Stream chan N
			func f()bool{
				q:=make(chan N,1)
				s:=any((chan<- Alias)(q)).(chan<- N)
				var r <-chan N=q
				var zero chan N
				if reflect.TypeOf(q).Elem()!=reflect.TypeOf(N(0)) || reflect.TypeOf(q)==reflect.TypeOf(r){return false}
				if _,ok:=any(q).(chan M);ok{return false}
				if _,ok:=any(q).(chan int16);ok{return false}
				if _,ok:=any(s).(chan N);ok{return false}
				if _,ok:=any(q).(Stream);ok{return false}
				s<- -1234
				m:=map[any]int{q:1,r:2,Stream(q):3}
				return q==s && q==r && cap(s)==1 && len(r)==1 && <-r==-1234 &&
					m[q]==1 && m[r]==2 && m[Stream(q)]==3 && any(zero)!=nil && any(zero).(chan N)==nil
			}`, true},
		{"numericSelect", `func f() bool {
			q:=make(chan int32,2)
			var disabled chan int32
			select{case q<- -1<<31:case disabled<-0:return false}
			q<-7
			close(q)
			select{case n,ok:=<-q:if !ok||n!= -1<<31{return false};case <-disabled:return false}
			for n:=range q{if n!=7{return false}}
			select{case n,ok:=<-q:return !ok && n==0;case <-disabled:return false}
		}`, true},
		{"numericWidths", `type Count int
			func send[T any](v T)T{
				c:=make(chan T,1)
				c<-v
				return <-c
			}
			func f() bool {
				c:=make(chan Count)
				if _,ok:=any(c).(chan int);ok{return false}
				go func(){c<-42}()
				return <-c==42 && send(uint64(1<<64-1))==1<<64-1 && send(float32(1.125))==1.125 &&
					send(complex128(2-3i))==2-3i && send(uintptr(7))==7
			}`, true},
		{"pointer", `type Node struct { ID, V int; Q chan *Node }
			func put(c chan<- *int, p *int){ c <- p }
			func f() bool {
				q := make(chan *int, 2)
				n := Node{ID:1, V:2}
				put(q, &n.V)
				q <- nil
				close(q)
				p, ok := <-q
				*p = 42
				z, sent := <-q
				last, open := <-q
				return ok && n.ID == 1 && n.V == 42 && z == nil && sent && last == nil && !open
			}`, true},
		{"pointerIdentity", `type N int
			type Alias = *int
			func f() bool {
				c := make(chan *int,1)
				var r <-chan *int = c
				s := any((chan<- Alias)(c)).(chan<- *int)
				if _,ok := any(c).(chan *N); ok {return false}
				if _,ok := any(c).(<-chan *int); ok {return false}
				s <- nil
				return c == r && c == s && any(c) != any(r) && any(c) == any(c) &&
					len(s)==1 && cap(r)==1 && <-r==nil
			}`, true},
		{"any", `type Count int
			type Data struct{ X int }
			func f() bool {
				q := make(chan interface{},4)
				x := Data{42}
				q <- x; q <- (*int)(nil); q <- Count(7); q <- nil
				x.X = 0
				close(q)
				a,b,c := <-q, <-q, <-q
				d,ok := <-q
				e,open := <-q
				return a.(Data).X==42 && b!=nil && b.(*int)==nil && c==Count(7) && c!=7 &&
					d==nil && ok && e==nil && !open
			}`, true},
		{"channelRange", `func f() bool {
			c := make(chan *int, 2)
			x := 10
			c <- &x; c <- nil; close(c)
			var v any
			for v=range c { if p:=v.(*int); p!=nil { *p++ } }
			return x==11 && v!=nil && v.(*int)==nil
		}`, true},
		{"pointerSelect", `func f() bool {
			var never chan any
			q := make(chan *int,2)
			x:=1
			select {case q <- &x: case <-never: return false}
			select {case q <- nil: case <-never: return false}
			close(q)
			select {case p,ok := <-q: if !ok || p!=&x {return false}; *p=2; case <-never:return false}
			select {case p,ok := <-q: if !ok || p!=nil {return false}; case <-never:return false}
			select {case p,ok := <-q:return x==2 && !ok && p==nil; case <-never:return false}
		}`, true},
		{"anySelect", `func f() bool {
			var never chan *int
			q := make(chan any,2)
			select {case q <- nil:case <-never:return false}
			select {case q <- 42:case <-never:return false}
			close(q)
			select {case v,ok := <-q: if v!=nil || !ok {return false}; case <-never:return false}
			select {case v := <-q: if v!=42 {return false}; case <-never:return false}
			select {case v,ok := <-q:return !ok && v==nil; case <-never:return false}
		}`, true},
		{"rendezvous", `func f() bool {
			p := make(chan *int)
			q := make(chan any)
			go func(){ v:= <-p; *v++; q <- v }()
			x:=41
			select {case p<-&x:case <-q:return false}
			return (<-q).(*int)==&x && x==42
		}`, true},
		{"commaOK", `func f()(v any,ok bool){ c:=make(chan string,1);c<-"hello";v,ok=<-c;return }`, []any{"hello", true}},
		{"drain", `func f()bool{c:=make(chan int,2); c<-3;c<-5;close(c); n:=<-c; v,ok:=<-c;z,last:=<-c;return n==3 && v==5 && ok && z==0 && !last}`, true},
		{"nil", `func f()bool{var c chan int;return c==nil && nil==c && len(c)==0 && cap(c)==0 && any(c)!=nil}`, true},
		{"direction", `func f()bool{c:=make(chan bool,1);var r <-chan bool=c; s:=any((chan<- bool)(c)).(chan<- bool); s<-true; return c==s && c==r && any(r)!=any(c) && len(s)==1 && cap(r)==1 && <-r}`, true},
		{"identity", `func f()bool{c:=make(chan int,1);d:=make(chan int,1);return c!=d && c!=nil && c==c}`, true},
		{"defer", `func makeC()chan float64{c:=make(chan float64,1);defer close(c); c<-1.5;return c};func f()bool{c:=makeC();v:=<-c;_,ok:=<-c;return v==1.5 && !ok}`, true},
		{"recover", `func f()(caught bool){defer func(){caught=recover()!=nil}();c:=make(chan int);close(c);c<-1;return}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{x.DefaultBudget, 1} {
				f := ixgotest.Func(t, p, "f")
				f.Budget = budget
				v, err := f.Call()
				for n := 0; n < 500 && err == x.ErrBudget; n++ {
					v, err = f.Resume()
				}
				if err != nil || !reflect.DeepEqual(v.Interface(), tc.want) {
					t.Fatalf("budget=%d: got %v, %v, want %v", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}

func TestNamedChannelIdentity(t *testing.T) {
	ixgotest.CheckRoundTrip(t, ixgotest.Compile(t, `import "reflect"
		type Queue chan int
		type Input <-chan int
		func run() bool {
			q := make(Queue, 1)
			var raw chan int = q
			var in Input = raw
			if _, ok := any(q).(chan int); ok { return false }
			if _, ok := any(in).(<-chan int); ok { return false }
			var off Queue
			if any(off) == nil || any(off).(Queue) != nil { return false }
			keys := map[any]int{q: 1, raw: 2, in: 3}
			v := reflect.ValueOf(q)
			recv := reflect.TypeOf((<-chan int)(nil))
			if !v.CanConvert(recv) || v.Convert(recv).Interface().(<-chan int) != raw { return false }
			v.Send(reflect.ValueOf(42))
			return v.Type().Name() == "Queue" && reflect.TypeOf(in).Name() == "Input" &&
				raw == q && raw == in && keys[q] == 1 && keys[raw] == 2 && keys[in] == 3 &&
				<-any(in).(Input) == 42
		}`, nil), true)
}

func TestChannelRetry(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
var ch=make(chan int,1)
var evals,done int
func channel()chan int{evals++;return ch}
func payload()int{evals++;return 7}
func send(){defer func(){done++}();channel()<-payload()}
func recv()int{return <-channel()}
func counts()int{return evals*10+done}
`, nil))
	c, _ := i.Global("ch")
	ch := c.Interface().(chan int)
	ch <- 1
	send, recv := ixgotest.Bind(t, i, "send"), ixgotest.Bind(t, i, "recv")
	counts := ixgotest.Bind(t, i, "counts")
	block := func(f *x.Func, want int) {
		t.Helper()
		if _, err := f.Call(); err != x.ErrWouldBlock {
			t.Fatalf("first call: %v", err)
		}
		for range 3 {
			if _, err := f.Resume(); err != x.ErrWouldBlock {
				t.Fatalf("retry: %v", err)
			}
		}
		if n := ixgotest.Call(t, counts).Int(); n != want {
			t.Fatalf("evaluated twice or drained early: %d, want %d", n, want)
		}
	}
	block(send, 20)
	if v := ixgotest.Call(t, recv).Int(); v != 1 {
		t.Fatal(v)
	}
	if _, err := send.Resume(); err != nil {
		t.Fatal(err)
	}
	if v := ixgotest.Call(t, recv).Int(); v != 7 {
		t.Fatal(v)
	}
	block(recv, 51)
	ch <- 9
	if v, err := recv.Resume(); err != nil || v.Int() != 9 {
		t.Fatal(v, err)
	}
	block(recv, 61)
	if err := recv.Cancel(); err != nil {
		t.Fatal(err)
	}
	ch <- 3
	if v := ixgotest.Call(t, recv).Int(); v != 3 {
		t.Fatal(v)
	}
}

func TestChannelLimits(t *testing.T) {
	for _, body := range []string{"c<-1", "<-c"} {
		f := ixgotest.Func(t, ixgotest.Compile(t, "func f(){var c chan int;"+body+"}", nil), "f")
		if _, err := f.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
	for _, body := range []string{"var c chan int;close(c)", "c:=make(chan int);close(c);close(c)", "n:=-1;_=make(chan int,n)", "_=make(chan int,1<<30)"} {
		f := ixgotest.Func(t, ixgotest.Compile(t, "func f(){"+body+"}", nil), "f")
		var fault *x.PanicError
		if _, err := f.Call(); !errors.As(err, &fault) {
			t.Fatalf("%s: %v", body, err)
		}
	}
	for _, src := range []string{"func f(c chan<- int){<-c}", "func f(c <-chan string){c<-\"x\"}"} {
		if _, err := compiler.Compile("channels.go", "package main;"+src, nil); err == nil {
			t.Fatal(src)
		}
	}
	_, err := ixgotest.Compile(t, `func init(){var c chan int; <-c}`, nil).New()
	if !errors.Is(err, x.ErrWouldBlock) || !strings.Contains(err.Error(), "initialization") {
		t.Fatal(err)
	}
}

func TestDeferredSendSuspends(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
var q=make(chan int,1)
func put(c chan<- int,v int){c<-v}
func take(c <-chan int)int{return <-c}
func f()int{put(q,1);defer put(q,2);return 7}
`, nil))
	q, _ := i.Global("q")
	f := ixgotest.Bind(t, i, "f")
	take := ixgotest.Bind(t, i, "take")
	f.Budget = 1
	finish := func(v x.Value, err error) (x.Value, error) {
		for n := 0; n < 100 && err == x.ErrBudget; n++ {
			v, err = f.Resume()
		}
		return v, err
	}
	if _, err := finish(f.Call()); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	if v := ixgotest.Call(t, take, q).Int(); v != 1 {
		t.Fatal(v)
	}
	if v, err := finish(f.Resume()); err != nil || v.Int() != 7 {
		t.Fatal(v, err)
	}
	if v := ixgotest.Call(t, take, q).Int(); v != 2 {
		t.Fatal(v)
	}
}

// A host can carry script boxes in a native chan any. Only the creating
// instance may unwrap a pointer, or a channel containing internal pointers.
func TestChannelIsolation(t *testing.T) {
	p := ixgotest.Compile(t, `
	var ptr=make(chan *int,1)
	func hidden()chan *int{return ptr}
	func transfer()chan any {
		c:=make(chan any,2)
		n:=42
		c <- &n
		c <- ptr
		return c
	}
	func unwrap(c <-chan any)bool {
		v,owned:=(<-c).(*int)
		q,ok:=(<-c).(chan *int)
		if owned!=ok {panic("inconsistent ownership")}
		return owned && *v==42 && q==ptr
	}
	func take(c <-chan any)any{return <-c}
	func output(c chan any)chan<- any{return c}
	`, nil)
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	if _, ok := a.Global("ptr"); ok {
		t.Fatal("exposed pointer channel")
	}
	if _, err := a.Bind("hidden"); err == nil {
		t.Fatal("bound pointer channel")
	}
	transfer := ixgotest.Bind(t, a, "transfer")
	if !ixgotest.Invoke(t, a, "unwrap", ixgotest.Call(t, transfer)).Bool() || ixgotest.Invoke(t, b, "unwrap", ixgotest.Call(t, transfer)).Bool() {
		t.Fatal("instance boundary")
	}
	c := ixgotest.Call(t, transfer)
	if !ixgotest.Invoke(t, a, "unwrap", c).Bool() {
		t.Fatal("channel transfer")
	}
	out := ixgotest.Invoke(t, a, "output", c)
	select {
	case out.Interface().(chan<- any) <- 42:
	default:
		t.Fatal("full channel")
	}
	take := ixgotest.Bind(t, a, "take")
	if _, err := take.Call(out); err == nil {
		t.Fatal("received on send-only argument")
	}
	if v := ixgotest.Call(t, take, c).Interface(); v != 42 {
		t.Fatal(v)
	}
}

func TestNumberChannelIsolation(t *testing.T)   { testPrivateChannel(t, "int32") }
func TestFunctionChannelIsolation(t *testing.T) { testPrivateChannel(t, "func(int) int") }
func TestRecordChannelIsolation(t *testing.T)   { testPrivateChannel(t, "struct{N int}") }

func testPrivateChannel(t *testing.T, elem string) {
	t.Helper()
	p := ixgotest.Compile(t, `
		type Element = `+elem+`
		type Named Element
		var c=make(chan Element,1)
		func hidden()chan Element{return c}
		func hiddenArg(ch <-chan Named){}
		func boxed()any{return c}
		func carrier()chan any{q:=make(chan any,1);q<-c;return q}
		func accept(q chan any)bool{_,ok:=(<-q).(chan Element);return ok}
	`, nil)
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	if _, ok := a.Global("c"); ok {
		t.Fatal("exposed private channel")
	}
	if err := a.SetGlobal("c", x.Any(nil)); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatal("writable private channel", err)
	}
	for _, name := range []string{"hidden", "hiddenArg"} {
		if _, err := a.Bind(name); err == nil {
			t.Fatal("allowed private channel signature", name)
		}
	}
	if _, err := ixgotest.Bind(t, a, "boxed").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatal("exposed boxed channel", err)
	}
	carry := ixgotest.Bind(t, a, "carrier")
	if !ixgotest.Invoke(t, a, "accept", ixgotest.Call(t, carry)).Bool() || ixgotest.Invoke(t, b, "accept", ixgotest.Call(t, carry)).Bool() {
		t.Fatal("lost channel owner")
	}
}

func TestBlockedRecordSend(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		type Message struct{N int}
		var src=Message{7}
		var q=make(chan Message,1)
		func send(){q<-Message{1};q<-src}
		func recv()int{src.N=9;return (<-q).N}
	`, nil))
	send, recv := ixgotest.Bind(t, i, "send"), ixgotest.Bind(t, i, "recv")
	if _, err := send.Call(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	if got := ixgotest.Call(t, recv).Int(); got != 1 {
		t.Fatal(got)
	}
	if _, err := send.Resume(); err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Call(t, recv).Int(); got != 7 {
		t.Fatalf("pending send changed to %d", got)
	}
}

func TestChannelsOfReferences(t *testing.T) {
	p := ixgotest.Compile(t, `
	type M map[string]M
	type Queue chan Queue
	type Score interface { Points() int }
	type Result struct{ N int }
	func (r Result) Points() int {return r.N}
	func run()bool{
		root:=M{}
		box:=make(chan M,1)
		box<-root
		close(box)
		for item:=range box {item["back"]=item}
		if item,ok:=<-box;ok || item!=nil || len(root["back"])!=1 {return false}
		q:=make(Queue,1)
		select{case q<-q: default:return false}
		if <-q!=q{return false}
		in:=make(chan Score,2)
		r:=Result{42}
		select{case in<-r: default:return false}
		r.N=0
		in<-nil
		select{case x:=<-in:if x.Points()!=42{return false};default:return false}
		return <-in==nil
	}
	func escaped() chan map[int]int {return nil}
	`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, program, true)
		if _, err := ixgotest.New(t, program).Bind("escaped"); err == nil {
			t.Fatal("exposed private channel")
		}
	}
}

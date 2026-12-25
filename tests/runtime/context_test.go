package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScriptContext(t *testing.T) {
	p := ixgotest.Compile(t, `import ("time";"context")
	func timed() bool {
		base:=context.Background()
		if base.Done()!=nil||base.Err()!=nil||base!=context.Background()||base==context.TODO(){return false}
		t:=time.Now()
		c,stop:=context.WithTimeout(base,2*time.Millisecond)
		defer stop()
		dead,ok:=c.Deadline()
		if !ok||!dead.After(t){return false}
		select{
		case <-c.Done(): return c.Err()==context.DeadlineExceeded&&time.Since(t)>=time.Millisecond
		case <-time.After(time.Hour):return false
		}
	}
	func cancelTree() bool {
		key:=new(int)
		base:=context.WithValue(context.TODO(),key,"kept")
		parent,cancel:=context.WithCancel(base)
		child,stop:=context.WithTimeout(parent,time.Hour)
		defer stop()
		cancel(); cancel()
		_,ok:=<-child.Done()
		return !ok&&child.Err()==context.Canceled&&child.Value(key)=="kept"&&child.Value("x")==nil&&base.Err()==nil
	}
	func invalidKey()(ok bool){
		defer func(){ok=recover()!=nil}()
		_=context.WithValue(context.Background(),[]int{1},nil)
		return
	}
	func past()bool{
		p,stop:=context.WithTimeout(context.Background(),-1)
		defer stop()
		c,cancel:=context.WithTimeout(p,time.Hour)
		defer cancel()
		select{case <-c.Done():return c.Err()==context.DeadlineExceeded;default:return false}
	}
	`, nil)
	for _, name := range []string{"timed", "cancelTree", "invalidKey", "past"} {
		for _, budget := range []int{1, x.DefaultBudget} {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			f := ixgotest.Func(t, p, name)
			f.Budget = budget
			v, err := f.CallContext(ctx)
			for n := 0; n < 3000 && err == x.ErrBudget; n++ {
				v, err = f.ResumeContext(ctx)
			}
			cancel()
			if err != nil || !v.Bool() {
				t.Fatalf("%s budget=%d: %v %v", name, budget, v, err)
			}
		}
	}
}

func TestDeadlineAcrossCalls(t *testing.T) {
	p := ixgotest.Compile(t, `
		import ("time";"context")
		var c context.Context
		var stop context.CancelFunc
		func start(){
			p,cancel:=context.WithDeadline(context.Background(),time.Now().Add(5*time.Millisecond))
			next,end:=context.WithTimeout(p,time.Hour)
			c,stop=next,func(){end();cancel()}
		}
		func finish()bool{
			defer stop()
			<-c.Done()
			return c.Err()==context.DeadlineExceeded
		}
	`, nil)
	i := ixgotest.New(t, p)
	if _, err := ixgotest.Bind(t, i, "start").Call(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	v, err := ixgotest.Bind(t, i, "finish").CallContext(ctx)
	if err != nil || !v.Bool() {
		t.Fatal(v, err)
	}
}

func TestContextValueParent(t *testing.T) {
	p := ixgotest.Compile(t, `import ("context"; "time")
	type parent struct{ calls int }
	func (p *parent) Value(k any) any { p.calls++; return k }
	func (p *parent) Deadline() (time.Time,bool) { p.calls++; return time.Time{},false }
	func (p *parent) Done() <-chan struct{} { p.calls++; return nil }
	func (p *parent) Err() error { p.calls++; return nil }
	func run() bool {
		p:=new(parent)
		v:=context.WithValue(p,"k","shadowed")
		v=context.WithValue(v,"k",nil)
		if v.Value("k")!=nil || p.calls!=0 {return false}
		if v.Value("other")!="other" || p.calls!=1 {return false}
		_,ok:=v.Deadline()
		return !ok && v.Done()==nil && v.Err()==nil && p.calls==4
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestContextWithoutCancel(t *testing.T) {
	p := ixgotest.Compile(t, `import ("context"; "time")
	var child context.Context
	var stop context.CancelFunc
	func start() bool {
		parent,cancel:=context.WithTimeout(context.Background(),time.Hour)
		v:=context.WithValue(parent,0,42)
		for k:=1;k<64;k++ { v=context.WithValue(v,k,k) }
		detached:=context.WithoutCancel(v)
		child,stop=context.WithCancel(detached)
		cancel()
		_,ok:=detached.Deadline()
		return !ok && detached.Done()==nil && detached.Err()==nil && parent.Err()==context.Canceled
	}
	func finish() bool {
		if child.Err()!=nil || child.Value(0)!=42 || child.Value(63)!=63 {return false}
		stop()
		return child.Err()==context.Canceled && child.Value(0)==42
	}`, nil)
	ixgotest.CheckPredicates(t, p, "start", "finish")
	ixgotest.CheckPredicates(t, ixgotest.RoundTrip(t, p), "start", "finish")
}

func TestContextWrappedParent(t *testing.T) {
	p := ixgotest.Compile(t, `import ("context";"time")
	type wrapper struct {context.Context}
	func run() bool {
		base,cancel:=context.WithTimeout(context.Background(),time.Hour)
		defer cancel()
		v:=context.WithValue(wrapper{base},"answer",42)
		next,stop:=context.WithCancel(v)
		defer stop()
		child,release:=context.WithTimeout(wrapper{next},time.Hour*2)
		defer release()
		deadline,_:=base.Deadline()
		got,ok:=child.Deadline()
		if !ok || !got.Equal(deadline) || child.Err()!=nil {return false}
		cancel()
		select {
		case <-child.Done(): return child.Err()==context.Canceled && child.Value("answer")==42
		default: return false
		}
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestContextParentChecks(t *testing.T) {
	p := ixgotest.Compile(t, `import ("context";"time")
	type custom struct { context.Context; done chan struct{} }
	func (c custom) Done() <-chan struct{} { return c.done }
	func fails(f func()) (ok bool) {
		defer func(){ok=recover()!=nil}()
		f()
		return false
	}
	func run() bool {
		p,stop:=context.WithCancel(context.Background())
		defer stop()
		own:=custom{p,make(chan struct{})}
		v:=context.WithValue(own,"k",1)
		child,cancel:=context.WithTimeout(custom{Context:p},time.Hour)
		defer cancel()
		stop()
		return v.Done()==own.done && child.Err()==nil &&
			fails(func(){context.WithCancel(v)}) &&
			fails(func(){context.WithCancel(nil)}) &&
			fails(func(){context.WithDeadline(nil,time.Time{})}) &&
			fails(func(){context.WithoutCancel(nil)}) &&
			fails(func(){context.WithValue(nil,1,2)}) &&
			fails(func(){context.WithValue(p,nil,2)})
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

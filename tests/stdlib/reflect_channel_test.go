package stdlib_test

import (
	"context"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectChannels(t *testing.T) {
	for name, src := range map[string]string{
		"buffer": `func run()string{
	ch:=make(chan int,1)
	v:=reflect.ValueOf(ch)
	v.Send(reflect.ValueOf(42))
	if v.TrySend(reflect.ValueOf(1)) || <-ch!=42{return "blocked"}
	if r,ok:=v.TryRecv(); ok||r.IsValid(){return "empty"}
	if !v.TrySend(reflect.ValueOf(42)){return "send"}
	v.Close()
	a,ok:=v.Recv()
	b,closed:=v.Recv()
	if ok && a.Int()==42 && !closed && b.Int()==0{return "ok"}
	return "bad"
}`,
		"select": `func run()string{
	ch:=make(chan int,1)
	v:=reflect.ValueOf(ch)
	selected,_,_:=reflect.Select([]reflect.SelectCase{{Dir:reflect.SelectSend,Chan:v,Send:reflect.ValueOf(42)}})
	if selected!=0{return "send"}
	n,x,ok:=reflect.Select([]reflect.SelectCase{{Dir:reflect.SelectDefault},{Dir:reflect.SelectRecv,Chan:v}})
	if n!=1 || !ok || x.Int()!=42{return "receive"}
	n,x,ok=reflect.Select([]reflect.SelectCase{{Dir:reflect.SelectDefault},{Dir:reflect.SelectRecv,Chan:v}})
	if n==0 && !ok && !x.IsValid(){return "ok"}
	return "bad"
}`,
		"record": `type S struct{N int}
func run()string{
	v:=reflect.MakeChan(reflect.TypeOf(make(chan S)),1)
	x:=S{42}
	v.Send(reflect.ValueOf(&x).Elem())
	x.N++
	if v.Cap()!=1 || v.Len()!=1{return "size"}
	v.Close()
	a,ok:=v.Recv()
	b,closed:=v.Recv()
	if ok && a.Interface().(S).N==42 && !closed && b.Interface().(S).N==0{return "ok"}
	return "bad"
}`,
		"direction": `type S struct{N int}
func rejected(f func())(ok bool){
	defer func(){ok=recover()=="reflect: invalid channel direction"}()
	f()
	return
}
func run()string{
	var send chan<- int = make(chan int,1)
	var recv <-chan S = make(chan S,1)
	if !rejected(func(){reflect.ValueOf(send).TryRecv()}){return "receive"}
	if !rejected(func(){reflect.ValueOf(recv).TrySend(reflect.ValueOf(S{}))}){return "send"}
	return "ok"
}`,
		"goroutine": `func run()string{
	ch:=make(chan int)
	go func(){reflect.ValueOf(ch).Send(reflect.ValueOf(42))}()
	_,v,ok:=reflect.Select([]reflect.SelectCase{{Dir:reflect.SelectRecv,Chan:reflect.ValueOf(ch)}})
	if ok && v.Int()==42{return "ok"}
	return "bad"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectSelectResume(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
var ch=make(chan int)
func read()int{
	_,v,ok:=reflect.Select([]reflect.SelectCase{{Dir:reflect.SelectRecv,Chan:reflect.ValueOf(ch)}})
	if !ok{return -1}
	return int(v.Int())
}
func send()bool{return reflect.ValueOf(ch).TrySend(reflect.ValueOf(42))}
func write(){reflect.ValueOf(ch).Send(reflect.ValueOf(42))}
func receive()int{return <-ch}
`, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, p)
		read, send := ixgotest.Bind(t, i, "read"), ixgotest.Bind(t, i, "send")
		if _, err := read.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if _, err := read.Resume(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if err := read.Cancel(); err != nil {
			t.Fatal(err)
		}
		if ixgotest.Call(t, send).Bool() {
			t.Fatal("canceled receiver is still waiting")
		}
		if _, err := read.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if !ixgotest.Call(t, send).Bool() || ixgotest.Call(t, send).Bool() {
			t.Fatal("missing or duplicate transfer")
		}
		if got, err := read.Resume(); err != nil || got.Int() != 42 {
			t.Fatal(got, err)
		}
		write := ixgotest.Bind(t, i, "write")
		if _, err := write.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := write.ResumeContext(ctx); err != context.Canceled {
			t.Fatal(err)
		}
		if _, err := write.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "receive"); got.Int() != 42 {
			t.Fatal(got)
		}
		if _, err := write.Resume(); err != nil {
			t.Fatal(err)
		}
	}
}

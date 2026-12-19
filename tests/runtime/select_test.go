package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestSelectAndRange(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"onlyDefault", `func f()int{select{default:return 7}}`, 7},
		{"default", `func f()int{var c chan int; select{case c<-3:return 1;default:return 2;case <-c:return 3}}`, 2},
		{"send", `func f()int{c:=make(chan int,1);var r <-chan string;select{case <-r:return 0;case c<-4:return <-c;default:return -1}}`, 4},
		{"closed", `func f()int{c:=make(chan string); close(c);var v,ok any;var n chan int
			select{case v,ok=<-c:if v=="" && ok==false{return 1};case n<-2:};return 0}`, 1},
		{"closedSend", `func f()(r int){c:=make(chan int);close(c);var n chan bool
			defer func(){if recover()!=nil{r=7}}();select{case c<-3:case <-n:default:};return 0}`, 7},
		{"oneReady", `func f()int{c:=make(chan string,1); c<-"abc"
			select{case v,ok:=<-c:if ok{return len(v)};default:};return 0}`, 3},
		{"twoReady", `func f()int{c:=make(chan int,2); c<-2;c<-3
			select{case <-c:case <-c:default:};return len(c)*10+ <-c}`, 13},
		{"order", `var calls int
			func mark(n int)int{calls=calls*10+n;return 0}
			func ch(n int,c chan int)chan int{mark(n);return c}
			func f()int{c:=make(chan int,1);c<-7;dst:=[]int{0}
				select{case dst[mark(4)]= <-ch(1,c):case ch(2,nil)<-mark(3):}
				return calls*10+dst[0]}`, 12347},
		{"unselected", `func f()int{var c chan int;a:=[]int{};select{case a[2]=<-c:default:};return 1}`, 1},
		{"branch", `func f()int{r:=0;for i:=0;i<4;i++{select{default:if i==1{continue};break};r++};return r}`, 3},
		{"rangeShared", `func f()int{c:=make(chan int,2);c<-3;c<-4;close(c)
			var v any;sum:=0;for v=range c{c=nil;sum+=v.(int)};return sum}`, 7},
		{"rangeCapture", `func f()(r int){c:=make(chan int,3);c<-1;c<-2;c<-3;close(c)
			for v:=range c{if v==2{continue};defer func(){r=10*r+v}()};return}`, 31},
		{"rangeBreak", `func f()int{c:=make(chan int,1);c<-1;for range c{break};return len(c)}`, 0},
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
				if err != nil || v.Int() != tc.want {
					t.Fatalf("budget=%d: got %v, %v; want %d", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}

func TestSelectUnready(t *testing.T) {
	for _, body := range []string{"select{}", "var c chan int;select{case <-c:}", "var c chan int;select{case <-c:case c<-7:}", "var c chan int;for range c{}"} {
		f := ixgotest.Func(t, ixgotest.Compile(t, "func f(){"+body+"}", nil), "f")
		if _, err := f.Call(); err != x.ErrWouldBlock {
			t.Fatalf("%s: %v", body, err)
		}
		if _, err := f.Resume(); err != x.ErrWouldBlock {
			t.Fatalf("%s: %v", body, err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Resume(); err != x.ErrIdle {
			t.Fatal(err)
		}
	}
}

func TestSelectRetry(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
var q=make(chan int,1)
var calls int
func ch()chan int{calls++;return q}
func value()int{calls++;return calls}
func f()int{var never chan int;select{case never<-value():case ch()<-value():};return calls}
func take()int{return <-q}
func init(){q<-1}
`, nil))
	f, take := ixgotest.Bind(t, i, "f"), ixgotest.Bind(t, i, "take")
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
	if _, err := f.Resume(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	if v := ixgotest.Call(t, take).Int(); v != 1 {
		t.Fatal(v)
	}
	if v, err := finish(f.Resume()); err != nil || v.Int() != 3 {
		t.Fatal(v, err)
	}
	if v := ixgotest.Call(t, take).Int(); v != 3 {
		t.Fatal(v)
	}
}

func TestRangeChannelResume(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
var q=make(chan int,1)
var calls int
func stream()<-chan int{calls++;return q}
func push(n int){q<-n}
func stop(){close(q)}
func f()int{sum:=0;for v:=range stream(){sum+=v};return sum*10+calls}
`, nil))
	f, push := ixgotest.Bind(t, i, "f"), ixgotest.Bind(t, i, "push")
	if _, err := f.Call(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	for _, n := range []int{5, 3} {
		ixgotest.Call(t, push, x.Int(n))
		if _, err := f.Resume(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	ixgotest.Invoke(t, i, "stop")
	if v, err := f.Resume(); err != nil || v.Int() != 81 {
		t.Fatal(v, err)
	}
}

package host_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostChannels(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
    func Send(c chan<- int, v int) { c <- v }
    func Receive(c <-chan int) int { return <-c }
    func IsNil(c chan int) bool { return c == nil && any(c) != nil }
    func Mixed(c chan float64, d chan string, e chan bool, a chan any) {
        c <- 3.5
        d <- "sent"
        e <- true
        a <- "any"
    }
    `, nil))
	ch := make(chan int, 1)
	sender, receiver := ixgotest.Bind(t, i, "Send"), ixgotest.Bind(t, i, "Receive")
	if _, err := sender.Call(x.Chan(ch), x.Int(11)); err != nil {
		t.Fatal(err)
	}
	if len(ch) != 1 || <-ch != 11 {
		t.Fatal("send failed")
	}
	if _, err := receiver.Call(x.Chan(ch)); !errors.Is(err, x.ErrWouldBlock) {
		t.Fatal(err)
	}
	ch <- 12
	if got, err := receiver.Resume(); err != nil || got.Int() != 12 {
		t.Fatal(got, err)
	}
	if _, err := sender.Call(x.Chan(make(chan string)), x.Int(5)); err == nil {
		t.Fatal("accepted string channel")
	}
	v := x.Chan((chan int)(nil))
	if got, err := ixgotest.Bind(t, i, "IsNil").Call(v); err != nil || !got.Bool() || v.Interface() != (chan int)(nil) {
		t.Fatal(got, err)
	}
	c, d, e, a := make(chan float64, 1), make(chan string, 1), make(chan bool, 1), make(chan any, 1)
	if _, err := ixgotest.Bind(t, i, "Mixed").Call(x.Chan(c), x.Chan(d), x.Chan(e), x.Chan(a)); err != nil {
		t.Fatal(err)
	}
	if len(c) != 1 || <-c != 3.5 || len(d) != 1 || <-d != "sent" || len(e) != 1 || !<-e || len(a) != 1 || <-a != "any" {
		t.Fatal("unexpected channel results")
	}
}

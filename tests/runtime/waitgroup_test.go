package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestWaitGroup(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"generations", `
		func run() int{
			var wg sync.WaitGroup
			wg.Wait()
			c:=make(chan int,100)
			for range 3 {
				for i:=range 100 {
					wg.Add(1)
					go func(){defer wg.Done();for j:=0;j<i%13;j++{};c<-i}()
				}
				wg.Wait()
				if len(c)!=100{return -1}
				for range 100{<-c}
			}
			wg.Go(func(){c<-12})
			wg.Wait()
			return <-c
		}`, 12},
		{"waiters", `
			func run()int{
				var wg sync.WaitGroup;wg.Add(2);out:=make(chan int,2)
				for i:=range 2{go func(){wg.Wait();out<-i+1}()}
				wg.Add(-2);return <-out+<-out
			}`, 3},
		{"yieldOwner", `
			func seq(y func(int)bool){
				var wg sync.WaitGroup
				wg.Go(func(){y(1);y(2)})
				wg.Wait()
			}
			func run()(v int){
				for i:=range seq{
					for j:=range seq{defer func(){v=v*10+i+j}()}
				}
				return
			}`, 4332},
		{"negativeCounter", `
			func run()(v int){
				defer func(){if recover()=="sync: negative WaitGroup counter"{v=1}}()
				var wg sync.WaitGroup;wg.Done();return
			}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "sync";`+tc.src, nil)
			ixgotest.CheckScheduled(t, p, tc.want)
		})
	}
}

func TestWaitGroupBlocked(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync"; var wg sync.WaitGroup
		func run(){wg.Add(1);wg.Wait()}
		func release(){wg.Done()}`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	if _, err := f.Call(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	ixgotest.Invoke(t, i, "release")
	if _, err := f.Resume(); err != nil {
		t.Fatal(err)
	}
}

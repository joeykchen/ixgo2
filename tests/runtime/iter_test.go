package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestIteratorLibrary(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"pairs", `import "iter"
			func pair[V any](s iter.Seq[V])iter.Seq2[V,V]{
				return func(y func(V,V)bool) {
					next,stop:=iter.Pull(s);defer stop()
					for{x,ok:=next();if !ok{return};z,more:=next();if !y(x,z)||!more{return}}
				}
			}
			func run()int{
				s:=func(y func(int)bool){for i:=1;i<=5;i++{if !y(i){return}}}
				sum:=0;for i,j:=range pair(s){sum=sum*100+i*10+j};return sum
			}`, 123450},
		{"stop", `import . "iter"
			func run()int{
				n:=0
				seq:=func(y func(int,string)bool){
					defer func(){n+=10}()
					for i:=range 5{n++;if !y(i,"ok"){return}}
				}
				next,stop:=Pull2[int,string](seq)
				if n!=0{panic("eager")}
				i,s,ok:=next();if !ok || i!=0 || s!="ok"{panic("first")}
				stop();stop()
				i,s,ok=next();if ok || i!=0 || s!=""{panic("after stop")}
				return n
			}`, 11},
		{"unused", `import it "iter"
			func run()int{
				pull:=it.Pull[int];next,stop:=pull(func(func(int)bool){panic("started")})
				stop();stop();v,ok:=next();if ok{return -1};return v
			}`, 0},
		{"recover", `import "iter"
			func check(stopEarly bool)(out int){
				next,stop:=iter.Pull(func(y func(int)bool){
					if stopEarly{y(1)}
					panic(42)
				})
				defer func(){
					out=recover().(int)
					if _,ok:=next();ok{panic("next after panic")}
					stop()
				}()
				next();stop();return -1
			}
			func run()int{return check(false)+check(true)}`, 84},
		{"nested", `import "iter"
			func leaf(y func(int)bool){for i:=range 3{if !y(i){return}}}
			func run()int{
				next,stop:=iter.Pull(func(y func(int)bool){
					for v:=range leaf{if !y(v+2){return}}
				})
				defer stop();v,_:=next();w,_:=next();return v+w
			}`, 5},
		{"reentrant", `import "iter"
			func run()int{
				var next func()(int,bool);var stop func()
				n:=0
				next,stop=iter.Pull(func(y func(int)bool){defer func(){if recover()!=nil{n++}}();next()})
				next();stop();return n
			}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{1, 7, x.DefaultBudget} {
				f := ixgotest.Func(t, p, "run")
				f.Budget = budget
				v, err := f.Call()
				for n := 0; n < 4000 && err == x.ErrBudget; n++ {
					v, err = f.Resume()
				}
				if err != nil || v.Int() != tc.want {
					t.Fatalf("budget %d got %v %v", budget, v.Interface(), err)
				}
			}
		})
	}
}

func TestPullCancel(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
		var count int
		func run()int{
			next,stop:=iter.Pull(func(y func(int)bool){
				defer func(){count++}()
				pause()
				y(9)
			})
			v,_:=next()
			stop()
			return v+count
		}`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Func(t, p, "run")
	for round := range 2 {
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if round == 0 {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		} else if v, err := f.Resume(); err != nil || v.Int() != 10 {
			t.Fatal(v, err)
		}
	}
}

func TestPullGoexit(t *testing.T) {
	p := ixgotest.Compile(t, `import("iter";"runtime")
		var count int
		func run(){
			defer func(){count++}()
			next,stop:=iter.Pull(func(y func(int)bool){defer func(){count+=2}();y(1);runtime.Goexit()})
			next();stop();count+=4
		}`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	if _, err := f.Call(); !errors.Is(err, x.ErrGoexitDeadlock) {
		t.Fatal(err)
	}
	if v, _ := i.Global("count"); v.Int() != 3 {
		t.Fatal(v)
	}
}

func TestIterBindings(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
		func run()int{
			var s iter.Seq[int]=func(y func(int)bool){y(iter.Inc(5))}
			for v:=range s{return v}
			return -1
		}`, x.Bindings{"iter.Inc": func(n int) int { return n + 1 }})
	i := ixgotest.New(t, p)
	if _, ok := i.Global("switchStack"); ok {
		t.Fatal("private coroutine handle leaked into script globals")
	}
	if v := ixgotest.Invoke(t, i, "run").Int(); v != 6 {
		t.Fatal(v)
	}
}

// Both returned closures and script globals may be called from different
// host invocations. The producer's stack survives only at a yield point.
func TestPullAcrossCalls(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
        var count int
        func pair()(func()(int,string,bool),func()){
            return iter.Pull2(func(y func(int,string)bool){
                defer func(){count++}()
                for i:=1;i<=3;i++ {if !y(i,"item"){return}}
            })
        }
        var next,stop=iter.Pull(func(y func(int)bool){
            defer func(){count++}()
            for i:=range 2{if !y(i+4){return}}
        })
        func take()int{n,_:=next();return n}
        func halt(){stop()}
    `, nil)
	for _, budget := range []int{1, 7, x.DefaultBudget} {
		i := ixgotest.New(t, p)
		invoke := func(f *x.Func) x.Value {
			t.Helper()
			f.Budget = budget
			v, err := f.Call()
			for n := 0; n < 2000 && err == x.ErrBudget; n++ {
				v, err = f.Resume()
			}
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		pair := invoke(ixgotest.Bind(t, i, "pair")).Results()
		next, stop := pair[0].Func(), pair[1].Func()
		for index, want := range []int{4, 5, 0} {
			if got := invoke(ixgotest.Bind(t, i, "take")).Int(); got != want {
				t.Fatalf("budget %d next=%d want %d", budget, got, want)
			}
			if index == 2 {
				invoke(stop)
				invoke(stop)
			}
			item := invoke(next).Results()
			if index < 2 {
				if item[0].Int() != index+1 || item[1].Text() != "item" || !item[2].Bool() {
					t.Fatal(item)
				}
			} else if item[0].Int() != 0 || item[1].Text() != "" || item[2].Bool() {
				t.Fatal(item)
			}
		}
		invoke(ixgotest.Bind(t, i, "halt"))
		if count, _ := i.Global("count"); count.Int() != 2 {
			t.Fatal(count)
		}
	}
}

func TestPullCancelActiveStacks(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
        var next,stop=iter.Pull(func(y func(int)bool){
            defer func(){panic("ran after cancel")}()
            inner,closeInner:=iter.Pull(func(y func(int)bool){pause();y(2)})
            defer closeInner()
            v,_:=inner();y(v)
        })
        func take()int{v,_:=next();return v}
        func worker(){go take();select{}}
        func halt(){stop();stop()}
    `, x.Bindings{"pause": x.Yield{}})
	for _, name := range []string{"take", "worker"} {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, name)
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Resume(); err != x.ErrIdle {
			t.Fatal(err)
		}
		if n := ixgotest.Invoke(t, i, "take").Int(); n != 0 {
			t.Fatal(n)
		}
		ixgotest.Invoke(t, i, "halt")
	}
}

func TestParkedProducerTask(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
        var next,stop=iter.Pull(func(y func(int)bool){
            v:=make(chan int)
            go func(){v<-3}()
            if !y(<-v){return}
            go func(){v<-4}()
            y(<-v)
        })
        func take()int{v,_:=next();return v}
        func worker()int{r:=make(chan int);go func(){r<-take()}();return <-r}
        func halt(){stop()}
    `, nil)
	i := ixgotest.New(t, p)
	if v := ixgotest.Invoke(t, i, "worker").Int(); v != 3 {
		t.Fatal(v)
	}
	if v := ixgotest.Invoke(t, i, "take").Int(); v != 4 {
		t.Fatal(v)
	}
	ixgotest.Invoke(t, i, "halt")
}

func TestPullRetainedYield(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
        var saved func(int)bool
        var next,stop=iter.Pull(func(y func(int)bool){
            saved=y
            y(3)
        })
        func take()int{v,_:=next();return v}
        func stale()bool{return saved(4)}
    `, nil)
	i := ixgotest.New(t, p)
	take := ixgotest.Bind(t, i, "take")
	if ixgotest.Call(t, take).Int() != 3 || ixgotest.Call(t, take).Int() != 0 {
		t.Fatal("drain")
	}
	if ixgotest.Invoke(t, i, "stale").Bool() {
		t.Fatal("stale yield succeeded")
	}
}

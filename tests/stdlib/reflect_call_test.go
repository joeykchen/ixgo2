package stdlib_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectCall(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    func run()int{
        sum:=2
        f:=reflect.ValueOf(func(n int, more ...int)(int,string){
            for range n{sum++}
            for _,v:=range more{sum+=v}
            return sum,"ok"
        })
        a:=f.Call([]reflect.Value{reflect.ValueOf(500),reflect.ValueOf(4)})
        b:=f.CallSlice([]reflect.Value{reflect.ValueOf(2),reflect.ValueOf([]int{7,9})})
        if a[0].Int()!=506 || b[1].String()!="ok" || len(b)!=2 {panic("results")}
        return int(b[0].Int())
    }`, nil)
	f := ixgotest.Func(t, p, "run")
	for _, budget := range []int{x.DefaultBudget, 1} {
		f.Budget = budget
		v, err := f.Call()
		steps := 0
		for errors.Is(err, x.ErrBudget) && steps < 10000 {
			v, err = f.Resume()
			steps++
		}
		if err != nil || v.Int() != 524 || budget == 1 && steps < 500 {
			t.Fatalf("budget=%d got=%v err=%v steps=%d", budget, v, err, steps)
		}
	}
}

func TestReflectCallTypes(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type V int
    func invoke(x reflect.Value)(recovered bool){
        defer func(){recovered=recover()!=nil}()
        reflect.ValueOf(func(n V){}).Call([]reflect.Value{x})
        return false
    }
    func run()bool{
        f:=reflect.ValueOf(func(){})
        if f.Call(nil)!=nil {return false}
        return invoke(reflect.ValueOf(3)) && !invoke(reflect.ValueOf(V(3))) && invoke(reflect.Value{})
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("reflection call checks")
	}
}

package host_test

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The active host can be waiting on another task or the consumer of a pull iterator.
func TestCallbackAcrossStacks(t *testing.T) {
	var fire func()
	var order []int
	b := x.Bindings{
		"pause": x.Yield{},
		"bus": func(start, event func()) {
			defer func() { order = append(order, 2) }()
			fire = event
			start()
		},
		"fire": func() {
			defer func() { order = append(order, 1) }()
			fire()
		},
	}
	p := ixgotest.Compile(t, `import "iter"
		var N int
		func bus(start, event func())
		func fire()
		func worker() {
			done := make(chan bool)
			go func() { fire(); done <- true }()
			<-done
		}
		func producer() {
			next, stop := iter.Pull(func(yield func(int)bool){ fire(); yield(7) })
			next()
			stop()
		}
		func run(workerTask bool) int {
			bus(func(){
				N=1
				if workerTask { worker() } else { producer() }
				N=N*10+3
			},func(){N=N*10+2; pause()})
			return N
		}
	`, b)
	for _, worker := range []bool{true, false} {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "run")
		for _, budget := range []int{1, x.DefaultBudget} {
			f.Budget = budget
			for _, cancel := range []bool{false, true} {
				order = nil
				v, err := f.Call(x.Bool(worker))
				for k := 0; k < 500 && err == x.ErrBudget; k++ {
					v, err = f.Resume()
				}
				n, _ := i.Global("N")
				if err != x.ErrYield || n.Int() != 12 || len(order) != 0 {
					t.Fatalf("worker=%v pause: %v, N=%v, order=%v", worker, err, n, order)
				}
				if cancel {
					err = f.Cancel()
				} else {
					v, err = f.Resume()
					for k := 0; k < 500 && err == x.ErrBudget; k++ {
						v, err = f.Resume()
					}
				}
				if err != nil || !cancel && v.Int() != 123 || !slices.Equal(order, []int{1, 2}) {
					t.Fatalf("worker=%v cancel=%v: %v, %v, order=%v", worker, cancel, err, v, order)
				}
			}
		}
	}
}

func TestNestedCallbackHandle(t *testing.T) {
	tr := x.NewExecutionTracker(func(x.ExecutionPosition) {}, x.ExecutionOptions{TrackStack: true})
	defer tr.Close()
	var fire func()
	var child *x.Func
	var ids []uint64
	var childErr error
	b := x.Bindings{
		"pause": x.Yield{},
		"bus": func(event func()) {
			fire = event
			ids = append(ids, tr.CurrentID())
			_, childErr = child.Call()
			ids = append(ids, tr.CurrentID())
		},
		"fire": func() { fire() },
	}
	p, err := (compiler.Options{ExecutionTracker: tr}).CompileFiles(map[string]string{"event.go": `package main
		var N int
		func bus(event func())
		func fire()
		func nested() { defer func(){N=N+100}(); fire(); N=N+10 }
		func run() int {bus(func(){N=1;pause();N=N+1});return N}
	`}, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, cancel := range []bool{false, true} {
		i := ixgotest.New(t, p)
		child = ixgotest.Bind(t, i, "nested")
		ids = nil
		v, err := ixgotest.Bind(t, i, "run").Call()
		if err != nil || v.Int() != 1 || childErr != x.ErrYield || len(ids) != 2 || ids[0] == 0 || ids[0] != ids[1] || tr.CurrentID() != 0 {
			t.Fatalf("outer %v %v, child %v, IDs %v", v, err, childErr, ids)
		}
		want := 112
		if cancel {
			err = child.Cancel()
			want = 1
		} else {
			_, err = child.Resume()
		}
		if n, _ := i.Global("N"); err != nil || n.Int() != want || tr.CurrentID() != 0 {
			t.Fatal(err, n)
		}
	}
}

package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestAtomicTasks(t *testing.T) {
	p := ixgotest.Compile(t, `import("sync";"sync/atomic")
	func run()bool{
		var p atomic.Pointer[string]
		x,y:="x","y"
		if !p.CompareAndSwap(nil,&x)||p.CompareAndSwap(nil,&y)||p.Swap(&y)!=&x||*p.Load()!="y"{return false}
		var sum atomic.Int64
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func(){
				for range 100 {sum.Add(1)}
			})
		}
		wg.Wait()
		return sum.Load()==1000 && sum.CompareAndSwap(1000,3)&&sum.And(1)==3&&sum.Or(4)==1&&sum.Swap(2)==5&&sum.Load()==2
	}`, nil)
	ixgotest.CheckScheduled(t, p, true)
}

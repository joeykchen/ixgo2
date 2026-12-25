package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestScriptLocks(t *testing.T) {
	ixgotest.CheckBoundString(t, `import ("sync";"sync/atomic")
 func run()string{
  var x int64; var m sync.Mutex
  if !m.TryLock()||m.TryLock(){return "try"}
  done:=make(chan bool)
  go func(){m.Lock(); atomic.AddInt64(&x,41);m.Unlock();close(done)}()
  x=1;m.Unlock();<-done
  if atomic.LoadInt64(&x)!=42 || !atomic.CompareAndSwapInt64(&x,42,0){return "lock"}
  return "ok"
 }`, nil, "ok")
}

func TestScriptSyncMap(t *testing.T) {
	ixgotest.CheckBoundString(t, `import "sync"
 func run()string{
  var m sync.Map
  m.Store("a",41)
  v,ok:=m.LoadOrStore("a",0)
  if !ok||v.(int)!=41||!m.CompareAndSwap("a",v,42){return "store"}
  var n int
  m.Range(func(k,v any)bool{ n+=v.(int); m.Delete(k); return true })
  if _,ok=m.Load("a");ok||n!=42{return "range"}
  m.Store("a",nil)
  if !m.CompareAndDelete("a",nil){return "nil"}
  return "ok"
 }`, nil, "ok")
}

func TestRWMutex(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync"
	func run() bool {
		var m sync.RWMutex
		reader := m.RLocker()
		reader.Lock()
		if !m.TryRLock() || m.TryLock() { return false }
		reader.Unlock()
		done := make(chan bool)
		go func() {
			m.Lock()
			ok := !m.TryRLock() && !m.TryLock()
			m.Unlock()
			done <- ok
		}()
		// A waiting writer bars new readers.
		for m.TryRLock() { m.RUnlock() }
		m.RUnlock()
		if !<-done || !m.TryLock() { return false }
		m.Unlock()
		m.RLock()
		m.RUnlock()
		return true
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestSyncMapRangeNaN(t *testing.T) {
	p := ixgotest.Compile(t, `import ("sync"; "math")
	type Key struct{ X float64 }
	func run() bool {
		var m sync.Map
		n := math.NaN()
		m.Store(n, 1)
		m.Store(n, 2)
		m.Store(Key{n}, 4)
		stop, sum := 0, 0
		m.Range(func(k,v any)bool{stop++; return false})
		m.Range(func(k,v any)bool{sum += v.(int); m.Delete(k); return true})
		return stop == 1 && sum == 7
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

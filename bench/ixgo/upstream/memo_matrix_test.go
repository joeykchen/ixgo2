//go:build recursion

package upstream

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Preserve each script's original call order across the memo and load
// modes. Assertions cover public results and writes, not table layout.
func TestReplayMemoStateMatrix(t *testing.T) {
	for _, memo := range []bool{false, true} {
		for _, loaded := range []bool{false, true} {
			t.Run(fmt.Sprintf("memo=%t/loaded=%t", memo, loaded), func(t *testing.T) {
				checkMemoSequences(t, memo, loaded)
			})
		}
	}
}

func checkMemoSequences(t *testing.T, memo, loaded bool) {
	t.Helper()
	cases := 0
	for _, s := range scanCorpus(t).Scripts {
		switch s.Test {
		case "TestInterpreterReceiverFloatingArithmeticOrder", "TestInterpreterReceiverFloatingAliasAndNil":
			for _, r := range s.Receivers {
				cases++
				t.Run(s.Test+"/"+r.Base, func(t *testing.T) {
					ref := loadStateReference(t, r.Source, memo)
					check := receiverComparison(t, r.Source, r.Base, "Number", ref, memo, loaded)
					checkFloatingReceiver(s.Test, r.Base, check)
				})
			}
		}
	}
	if cases != 4 {
		t.Fatal("missing receiver templates", cases)
	}
	check := func(name string, run func(instructionPair)) {
		t.Run(name, func(t *testing.T) {
			src := symbolSource(t, "interp_memo_test.go", "TestInterpreter"+name)
			ref := loadStateReference(t, src, memo)
			vm := receiverInstance(t, src, compiler.Options{Memoize: memo}, loaded)
			for _, budget := range []int{limit, 1} {
				run(instructionPair{t, ref, vm, budget})
			}
		})
	}
	check("StateFloatSpecials", checkStateFloatSpecials)
	check("StateAliasing", checkStateAliasing)
	check("AccumulatorCacheBound", checkAccumulatorCacheBound)
	check("MemoCacheBound", func(p instructionPair) {
		if p.run("f", 4097) != 4097 || p.call("f", x.Int(4097)).Int() != 4097 {
			p.t.Fatal("cache boundary")
		}
	})
	check("ReceiverCacheBound", func(p instructionPair) {
		for range 2 {
			if p.run("run", 13) != 8192.0 || p.call("run", x.Int(13)).Float() != 8192 {
				p.t.Fatal("receiver cache")
			}
		}
	})
	check("ReceiverSaturatedTransforms", func(p instructionPair) {
		want := []any(p.run("run", 13).(ixgo.Tuple))
		got := p.call("run", x.Int(13)).Interface()
		if !reflect.DeepEqual(got, want) {
			p.t.Fatal(got, want)
		}
	})
}

type concurrentMemoCase struct {
	name, entry string
	n, want     int
}

func (c concurrentMemoCase) args(state *[3]int) []x.Value {
	if c.name != "Accumulator" {
		return []x.Value{x.Int(c.n)}
	}
	*state = [3]int{19, 18, 5}
	return []x.Value{x.Int(c.n), x.Pointer(&state[0]), x.Pointer(&state[1]), x.Pointer(&state[2])}
}

// Construct every interpreter before starting concurrent calls. The
// compiled programs alone are shared across the four workers.
func (c concurrentMemoCase) run(t *testing.T, src string, memo bool) {
	t.Helper()
	p, err := (compiler.Options{Memoize: memo}).CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var workers []func()
	for _, program := range []*x.Program{p, cachedProgram(t, p)} {
		for _, budget := range []int{limit, 257} {
			ref := loadStateReference(t, src, memo)
			f := bindRecursion(t, program, c.entry, budget)
			workers = append(workers, func() {
				for j := range 10 {
					var left, right [3]int
					want, err := ref.RunFunc(c.entry, nativeArgs(c.args(&left))...)
					result, e := invoke(f, budget, c.args(&right)...)
					got := result.Interface()
					if c.name == "Accumulator" {
						want, got = left[2], right[2]
					}
					if err != nil || e != nil || want != c.want || got != want || left != right {
						t.Errorf("memo=%t budget=%d repeat=%d ixgo=%v %v err=%v ixgo2=%v %v err=%v", memo, budget, j, want, left, err, got, right, e)
						return
					}
				}
			})
		}
	}
	var wg sync.WaitGroup
	for _, worker := range workers {
		wg.Go(worker)
	}
	wg.Wait()
}

func TestReplayMemoConcurrent(t *testing.T) {
	scanCorpus(t)
	for _, c := range []concurrentMemoCase{
		{"Memo", "f", 20, 6765}, {"Receiver", "run", 16, 987}, {"Accumulator", "f", 20, 6770},
	} {
		t.Run(c.name, func(t *testing.T) {
			var src string
			if c.name == "Accumulator" {
				raw, err := os.ReadFile(filepath.Join(os.Getenv("IXGO_TEST_ROOT"), "testdata/fibish/uglyfib.go"))
				if err != nil {
					t.Fatal(err)
				}
				src = string(raw)
			} else {
				src = symbolSource(t, "interp_memo_test.go", "TestInterpreter"+c.name+"Concurrent")
			}
			c.run(t, src, false)
			c.run(t, src, true)
		})
	}
}

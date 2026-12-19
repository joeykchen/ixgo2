package upstream

import (
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func instructionSource(t *testing.T, report *corpus.Report, test string) string {
	t.Helper()
	src := scriptsFor(report, "instruction_test.go", test, "main")
	if len(src) != 1 {
		t.Fatalf("%s: got %d scripts", test, len(src))
	}
	return src[0]
}

func instructionCall(t *testing.T, i *ixgo2.Instance, budget int, name string, args ...ixgo2.Value) (ixgo2.Value, error) {
	t.Helper()
	f, err := i.Bind(name)
	if err != nil {
		t.Fatal(err)
	}
	return invoke(f, budget, args...)
}

type instructionPair struct {
	t      *testing.T
	ref    *ixgo.Interp
	vm     *ixgo2.Instance
	budget int
}

func (p instructionPair) call(name string, args ...ixgo2.Value) ixgo2.Value {
	p.t.Helper()
	v, err := instructionCall(p.t, p.vm, p.budget, name, args...)
	if err != nil {
		p.t.Fatalf("%s budget %d: %v", name, p.budget, err)
	}
	return v
}

func (p instructionPair) run(name string, args ...any) any {
	p.t.Helper()
	v, err := p.ref.RunFunc(name, args...)
	if err != nil {
		p.t.Fatalf("ixgo %s: %v", name, err)
	}
	return v
}

func (p instructionPair) panic(name, entry, msg string, args []any, values ...ixgo2.Value) {
	p.t.Helper()
	_, want := p.ref.RunFunc(name, args...)
	_, got := instructionCall(p.t, p.vm, p.budget, entry, values...)
	if want == nil || got == nil || !strings.Contains(want.Error(), msg) || !strings.Contains(got.Error(), msg) {
		p.t.Fatalf("%s budget %d: ixgo=%v ixgo2=%v", name, p.budget, want, got)
	}
}

// Use independent instances and caller storage in each budget mode.
func compareCalls(t *testing.T, src, bridge string, run func(instructionPair)) {
	t.Helper()
	compareWithReference(t, src, bridge, loadReference, run)
}

func compareWithReference(t *testing.T, src, bridge string, load func(*testing.T, string) *ixgo.Interp, run func(instructionPair)) {
	t.Helper()
	files := map[string]string{"main.go": src}
	if bridge != "" {
		files["arguments.go"] = "package main\n" + bridge
	}
	prog, err := compiler.CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		run(instructionPair{t, load(t, src), i, budget})
	}
}

// Observe the original functions at the host boundary. A second file
// supplies only map constructors and typed nil array pointer arguments.
func TestReplayInstructionValues(t *testing.T) {
	report := scanCorpus(t)
	check := func(t *testing.T, test, bridge string, run func(instructionPair)) {
		t.Helper()
		src := instructionSource(t, report, test)
		compareCalls(t, src, bridge, run)
	}
	t.Run("Effects", func(t *testing.T) {
		check(t, "TestDescriptionSideEffectMetadata", `func Dict() map[string]int { return map[string]int{} }`, func(p instructionPair) {
			m := map[string]int{}
			arg := p.call("Dict")
			p.run("update", m, 9)
			p.call("update", arg, ixgo2.Int(9))
			if m["x"] != 9 || !reflect.DeepEqual(arg.Interface(), m) {
				t.Fatal(arg.Interface(), m)
			}
			var x, y int
			p.run("store", &x, 5)
			p.call("store", ixgo2.Pointer(&y), ixgo2.Int(5))
			if x != 5 || y != x {
				t.Fatal(y, x)
			}

			a, b := make(chan int, 1), make(chan int, 1)
			send := func(name string, v, want int) {
				t.Helper()
				p.run(name, a, v)
				p.call(name, ixgo2.Chan(b), ixgo2.Int(v))
				if len(a) != 1 || len(b) != 1 || <-a != want || <-b != want {
					t.Fatalf("%s(%d): expected queued value %d", name, v, want)
				}
			}
			send("send", 7, 7)
			send("selectSend", 11, 11)
			a <- 12
			b <- 12
			send("selectSend", 13, 12)
			if p.run("selectRecv", make(chan int)) != 0 || p.call("selectRecv", ixgo2.Chan(make(chan int))).Int() != 0 {
				t.Fatal("unready receive")
			}
			a <- 14
			b <- 14
			if p.run("selectRecv", a) != 14 || p.call("selectRecv", ixgo2.Chan(b)).Int() != 14 || len(a)+len(b) != 0 {
				t.Fatal("ready receive")
			}
			const msg = "side-effect panic"
			p.panic("panicf", "panicf", msg, []any{msg}, ixgo2.Any(msg))
		})
	})
	t.Run("Length", func(t *testing.T) {
		check(t, "TestBytecodeLengthNamedAndNil", `func Dict(nonEmpty bool) M { if nonEmpty { return M{1:2} }; return nil }`, func(p instructionPair) {
			for _, live := range []bool{false, true} {
				var s []int
				var m map[int]int
				var c chan int
				expected := 3
				if live {
					s = make([]int, 2, 5)
					m = map[int]int{1: 2}
					c = make(chan int, 4)
					c <- 1
					expected = 16
				}
				want := p.run("Run", s, "abc", m, c)
				got := p.call("Run", ixgo2.Ints(s), ixgo2.String("abc"), p.call("Dict", ixgo2.Bool(live)), ixgo2.Chan(c))
				if want != expected || got.Int() != expected {
					t.Fatalf("live=%v: ixgo=%v ixgo2=%d", live, want, got.Int())
				}
			}
		})
	})
	t.Run("ArrayNil", func(t *testing.T) {
		check(t, "TestDescriptionNilArrayPointerIndex", `
		func Read()    { index(nil) }
		func Address() { indexAddr(nil) }
		`, func(p instructionPair) {
			const msg = "invalid memory address or nil pointer dereference"
			args := []any{(*[2]int)(nil)}
			p.panic("index", "Read", msg, args)
			p.panic("indexAddr", "Address", msg, args)
		})
	})
}

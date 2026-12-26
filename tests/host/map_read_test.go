package host_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func readOnlyMap[Sig any](invoke x.HostInvoker) x.HostSpec {
	spec := x.HostFunc[Sig](invoke)
	spec.Effect = x.EffectReadOnly
	return spec
}

func mapSize(f x.CallFrame) { f.SetInt(0, f.MapLen(0)) }

func TestReadOnlyMap(t *testing.T) {
	var saved []int
	h := x.Bindings{
		"size": readOnlyMap[func(map[string][]int) int](mapSize),
		"read": readOnlyMap[func(map[string][]int, string) int](func(f x.CallFrame) {
			row, ok := x.HostMapRow[string, int](f, 0, f.String(1))
			switch {
			case !ok:
				f.SetInt(0, -1)
			case row == nil:
				f.SetInt(0, -2)
			case len(row) == 0:
				f.SetInt(0, -3)
			default:
				saved = row
				f.SetInt(0, row[0])
				row[0]++
			}
		}),
	}
	p := ixgotest.Compile(t, `
var m = map[string][]int{"a":{42}, "nil":nil, "empty":{}}
func count() int { return size(m) }
func run() bool {
	if size(nil) != 0 || size(m) != 3 || read(nil,"k") != -1 || read(m,"missing") != -1 {return false}
	if read(m,"nil") != -2 || read(m,"empty") != -3 || read(m,"a") != 42 {return false}
	if m["a"][0] != 42 {return false}
	m["a"][0] = 1
	return true
}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !ixgotest.Run(t, q, "run").Bool() || saved[0] != 43 {
			t.Fatal(saved)
		}
		f := ixgotest.Func(t, q, "count")
		if got := testing.AllocsPerRun(25, func() {
			if v, err := f.Call(); err != nil || v.Int() != 3 {
				t.Fatal(v, err)
			}
		}); got != 0 {
			t.Errorf("MapLen allocated %g times", got)
		}
	}
}

func TestReadOnlyMapTypes(t *testing.T) {
	h := x.Bindings{
		"check": readOnlyMap[func(int, map[uint16][]string, map[float64][]byte) bool](func(f x.CallFrame) {
			if catchPanic(func() { f.Any(1) }) == nil ||
				catchPanic(func() { x.HostMapRow[int, string](f, 1, 42) }) == nil ||
				catchPanic(func() { f.MapLen(0) }) == nil {
				t.Fatal("exposed raw map or accepted a mismatched accessor")
			}
			label, ok := x.HostMapRow[uint16, string](f, 1, uint16(f.Int(0)))
			b, found := x.HostMapRow[float64, byte](f, 2, 0.5)
			f.SetBool(0, ok && found && label[0] == "key" && b[0] == 42)
		}),
	}
	p := ixgotest.Compile(t, `func run() bool {
		return check(42, map[uint16][]string{42:{"key"}}, map[float64][]byte{0.5:{42}})
	}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !ixgotest.Run(t, q, "run").Bool() {
			t.Fatal("row type changed")
		}
	}
}

func TestReadOnlyMapRejectsInvalid(t *testing.T) {
	async := readOnlyMap[func(map[string][]int) int](mapSize)
	async.Async = true
	pure := x.HostFunc[func(map[string][]int) int](mapSize)
	pure.Effect = x.EffectPure
	for _, spec := range []x.HostSpec{
		x.HostFunc[func(map[string][]int) int](mapSize),
		async, pure,
		readOnlyMap[func(map[string][]int, func()) int](mapSize),
		readOnlyMap[func(map[string][][]int) int](mapSize),
		readOnlyMap[func(map[int][]any) int](mapSize),
		readOnlyMap[func() map[string][]int](mapSize),
		readOnlyMap[func() func(int) int](mapSize),
	} {
		if _, err := compiler.Compile("x.go", "package main", x.Bindings{"read": spec}); err == nil {
			t.Fatalf("accepted %T", spec.GoFunc)
		}
	}
}

func BenchmarkReadOnlyMap(b *testing.B) {
	type measure = func(map[string][]int) int
	row := readOnlyMap[measure](func(f x.CallFrame) {
		data, _ := x.HostMapRow[string, int](f, 0, "d")
		f.SetInt(0, data[0])
	})
	for _, n := range []int{1, 128, 1024} {
		run := func(name, call string, h x.Bindings, want int) {
			b.Run(fmt.Sprintf("%s/%d", name, n), func(b *testing.B) {
				src := fmt.Sprintf(`
var m = make(map[string][]int)
func init(){for i := range %d { m[string(rune(i+100))] = []int{i} }}
func run() int {return %s}`, n, call)
				f := ixgotest.Func(b, ixgotest.Compile(b, src, h), "run")
				defer f.Release()
				b.ReportAllocs()
				for b.Loop() {
					if v, err := f.Call(); err != nil || v.Int() != want {
						b.Fatal(v, err)
					}
				}
			})
		}
		run("Script", "len(m)", nil, n)
		if nativeMethods {
			run("Reflected", "measure(m)", x.Bindings{"measure": func(m map[string][]int) int { return len(m) }}, n)
		}
		run("Size", "measure(m)", x.Bindings{"measure": readOnlyMap[measure](mapSize)}, n)
		run("Row", "measure(m)", x.Bindings{"measure": row}, 0)
	}
}

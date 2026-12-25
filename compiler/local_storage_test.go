package compiler

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestPrivateAggregateStorage(t *testing.T) {
	const src = `
	type row struct{ a [3]int }
	type item struct{ n int }
	func (x item) read() int { return x.n }
	func leaf(n int) int { x:=item{n};return x.read() }
	func pointer(n int) int { var x item; p:=&x; p.n+=n; return p.n }
	func view(n int) int {
		var a, b row
		v:=a.a[:]
		v[n%3]=n
		b.a[n%3]=n
		if a!=b { return -1 }
		return v[0]+v[1]+v[2]
	}
	func nested(n int) int {
		var outer struct{ inner row }
		a:=outer.inner.a[:]
		a[n%3]=n
		return a[0]+a[1]+a[2]
	}
	func records(n int) int {
		var a [2]item
		a[n%2].n=n
		return a[0].n+a[1].n
	}
	func array(n int) int {
		var a [2]int
		a[n%2]=n
		return a[0]+a[1]
	}
	`
	for _, p := range statePrograms(t, src) {
		bind := bindProgram(t, p)
		for _, name := range []string{"leaf", "pointer", "view", "nested", "records", "array"} {
			f := bind(name)
			for _, budget := range []int{1, 2, 4, 7, engine.DefaultBudget} {
				for _, n := range []int{3, 4, 2, 0} {
					val, _, err := frames.Invoke(f, budget, engine.Int(n))
					if err != nil || val.Int() != n {
						t.Fatalf("%s(%d), budget %d: %v, %v", name, n, budget, val, err)
					}
				}
			}
			allocs := testing.AllocsPerRun(20, func() {
				if v, err := f.Call(engine.Int(5)); err != nil || v.Int() != 5 {
					t.Fatal(name, v, err)
				}
			})
			if allocs != 0 {
				t.Errorf("%s: %.1f allocations per warm call", name, allocs)
			}
		}
	}
}

func TestLocalStorageIsolation(t *testing.T) {
	const src = `
	var previous []int
	func save(n int) int {
		var a [2]int
		a[0]=n
		v:=previous
		previous=a[:]
		if v==nil { return 0 }
		return v[0]
	}
	func escape(n int) []int { var a [2]int; a[0]=n; return a[:] }
	func local(n int) int { var a [2]int; view:=a[:]; view[0]=n; return view[0] }
	`
	for _, p := range statePrograms(t, src) {
		bind := bindProgram(t, p)
		save, escape, local := bind("save"), bind("escape"), bind("local")
		var first []int
		for i := 1; i <= 3; i++ {
			if v, err := save.Call(engine.Int(i)); err != nil || v.Int() != i-1 {
				t.Fatal(v, err)
			}
			v, err := escape.Call(engine.Int(i))
			if err != nil {
				t.Fatal(err)
			}
			if first == nil {
				first = v.Ints()
			}
			if first[0] != 1 {
				t.Fatal("a returned view was overwritten")
			}
		}
		local.Budget = 2
		if _, err := local.Call(engine.Int(1)); err != engine.ErrBudget {
			t.Fatal(err)
		}
		inst := engine.State(local).Instance
		var snapshot []int
		inst.SetDebug(func(engine.DebugInfo) {
			// Hold the actual backing slice across the next invocation.
			for _, reg := range engine.State(local).Regs {
				if v, ok := reg.X.([]int); ok {
					snapshot = v
				}
			}
		})
		local.Budget = engine.DefaultBudget
		if v, err := local.Resume(); err != nil || v.Int() != 1 {
			t.Fatal(v, err)
		}
		inst.SetDebug(nil)
		if v, err := local.Call(engine.Int(2)); err != nil || v.Int() != 2 {
			t.Fatal(v, err)
		}
		if len(snapshot) != 2 || snapshot[0] != 1 {
			t.Fatalf("debug view changed: %v", snapshot)
		}
	}
}

func TestElementFieldDropsSnapshot(t *testing.T) {
	const src = `
	type row struct { n int; buf []byte }
	var data = []row{{1,make([]byte,1024)}, {2,nil}}
	func drop() { data[0].buf = nil }
	func sum() int {
		s := 0
		for i:=0; i<2; i++ { s+=data[i].n }
		return s
	}
	`
	for _, p := range statePrograms(t, src) {
		bind := bindProgram(t, p)
		f := bind("sum")
		state := engine.State(f)
		code := state.Entry.Code
		field := slices.IndexFunc(code, func(in engine.Instruction) bool { return in.Op == engine.OpGetField })
		next := slices.IndexFunc(code, func(in engine.Instruction) bool { return in.Op == vm.NextImm })
		if field < 1 || next < field {
			t.Fatal("expected a counted projection loop")
		}
		tmp := &state.Regs[code[field].A]
		// Stop after the first element load, before its field read.
		f.Budget = field
		if _, err := f.Call(); err != engine.ErrBudget || tmp.X == nil {
			t.Fatal("missing first row snapshot", err)
		}
		if _, err := bind("drop").Call(); err != nil {
			t.Fatal(err)
		}
		// Resume through the second field read, now with room to fuse it.
		f.Budget = next - int(code[next].D) + 2
		if _, err := f.Resume(); err != engine.ErrBudget || tmp.X != nil {
			t.Fatal("first row retained", err)
		}
		f.Budget = engine.DefaultBudget
		if v, err := f.Resume(); err != nil || v.Int() != 3 {
			t.Fatal(v, err)
		}
	}
}

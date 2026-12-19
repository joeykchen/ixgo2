//go:build recursion

package upstream

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/memo" // Enable the reference plugin only in this tagged suite.
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

type recursionCase struct {
	name, source, entry string
	input               int
}

// The seven hashes name upstream test scripts without depending on source
// order. Require a reviewed label when a workload changes.
func recursionCases(t testing.TB) []recursionCase {
	t.Helper()
	report := scanCorpus(t)
	names := map[string]string{
		"08c2bef3980a0ed3b7bd": "fib",
		"c6a35e1f3dcaf1833117": "pointer",
		"d29cdf18335c6c01feb7": "floatPointer",
		"a8590160924f5d54aaa9": "mutualMethods",
		"1694a77373c44329fd58": "floatMethod",
		"495baf30f58d699285bd": "affineMethod",
		"a3a595071fdd74257b1f": "bitwiseMethod",
	}
	var out []recursionCase
	for _, src := range scriptsFor(report, "bytecode_test.go", "TestBytecodeMemoRoundTrip", "main") {
		id := scriptID(src)
		if names[id] == "" {
			t.Fatalf("unknown recursive fixture %s", id)
		}
		out = append(out, recursionCase{names[id], src, "Run", 20})
		delete(names, id)
	}
	if len(names) != 0 {
		t.Fatal("missing recursion cases", names)
	}
	depth := scriptsFor(report, "interp_memo_test.go", "TestInterpreterMemoCacheBound", "main")
	if len(depth) != 1 {
		t.Fatalf("found %d depth fixtures", len(depth))
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("IXGO_TEST_ROOT"), "testdata", "fibish", "fibish.go"))
	if err != nil {
		t.Fatal(err)
	}
	return append(out,
		recursionCase{"depth", depth[0], "f", 1024},
		recursionCase{"pair", string(data), "f", 20},
		// Extra controls with a tail call and a read-only value receiver.
		recursionCase{"tail", `package main
 func add(n,acc int)int{if n==0{return acc};return add(n-1,acc+n)}
 func Run(n int)int{return add(n,0)}`, "Run", 1024},
		recursionCase{"valueMethod", `package main
 type Pair struct{A,B int}
 func(p Pair) F(n int)int{if n==0{return p.A};if n==1{return p.B};return p.F(n-1)+p.F(n-2)}
 func Run(n int)int{return (Pair{1,2}).F(n)}`, "Run", 20})
}

func bindRecursion(t testing.TB, p *x.Program, name string, budget int) *x.Func {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind(name)
	if err != nil {
		t.Fatal(err)
	}
	f.Budget = budget
	return f
}

type recursionTrial struct {
	ref            *ixgo.Interp
	source, loaded *x.Func
	want           any
}

func (tc recursionCase) prepare(t testing.TB, memo bool) recursionTrial {
	t.Helper()
	mode := ixgo.DisableMemo
	if memo {
		mode = 0
	}
	ref := loadContext(t, ixgo.NewContext(mode), tc.source)
	p, err := (compiler.Options{Memoize: memo}).CompileFiles(map[string]string{"main.go": tc.source}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := tc.reference(t, ref, tc.input)
	bind := func(p *x.Program) *x.Func {
		t.Helper()
		fn := bindRecursion(t, p, tc.entry, x.DefaultBudget)
		got, err := fn.Call(x.Int(tc.input))
		if err != nil || !reflect.DeepEqual(got.Interface(), want) {
			t.Fatalf("%s(%d) ixgo2=%v, ixgo=%v, err=%v", tc.entry, tc.input, got.Interface(), want, err)
		}
		return fn
	}
	return recursionTrial{ref, bind(p), bind(cachedProgram(t, p)), want}
}

// Budget one makes each successful resume account for exactly one
// instruction. The same bound as the uninterrupted run guards both paths.
func (trial recursionTrial) steps(t *testing.T, fn *x.Func, input int) int {
	t.Helper()
	fn.Budget = 1
	got, err := fn.Call(x.Int(input))
	n := 1
	for err == x.ErrBudget && n < x.DefaultBudget {
		n++
		got, err = fn.Resume()
	}
	if err != nil || !reflect.DeepEqual(trial.want, got.Interface()) {
		t.Fatalf("step %d got %v, want %v, err=%v", n, got.Interface(), trial.want, err)
	}
	return n
}

func (tc recursionCase) reference(t testing.TB, ref *ixgo.Interp, n int) any {
	t.Helper()
	want, err := ref.RunFunc(tc.entry, n)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := want.(ixgo.Tuple); ok {
		return []any(v)
	}
	return want
}

func TestReplayRecursion(t *testing.T) {
	for _, tc := range recursionCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			var base any
			for _, memo := range []bool{false, true} {
				trial := tc.prepare(t, memo)
				n, m := trial.steps(t, trial.source, tc.input), trial.steps(t, trial.loaded, tc.input)
				if n != m {
					t.Fatalf("source %d steps, loaded %d", n, m)
				}
				t.Logf("%s memo=%t steps=%d", tc.name, memo, n)
				if memo && !reflect.DeepEqual(trial.want, base) {
					t.Fatal(base, trial.want)
				}
				base = trial.want
			}
		})
	}
}

func BenchmarkReplayRecursion(b *testing.B) {
	for _, tc := range recursionCases(b) {
		for _, memo := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s_%d/memo_%t", tc.name, tc.input, memo), func(b *testing.B) {
				trial := tc.prepare(b, memo)
				b.Run("ixgo", func(b *testing.B) {
					arg := ixgo.Value(tc.input)
					b.ReportAllocs()
					for b.Loop() {
						if _, err := trial.ref.RunFunc(tc.entry, arg); err != nil {
							b.Fatal(err)
						}
					}
				})
				measure := func(name string, fn *x.Func) {
					b.Run(name, func(b *testing.B) {
						arg := x.Int(tc.input)
						b.ReportAllocs()
						for b.Loop() {
							if _, err := fn.Call(arg); err != nil {
								b.Fatal(err)
							}
						}
					})
				}
				measure("ixgo2", trial.source)
				measure("loaded", trial.loaded)
			})
		}
	}
}

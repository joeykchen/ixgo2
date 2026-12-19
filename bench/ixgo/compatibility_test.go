package baseline

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// ixgo requires the host to register these native functions. ixgo2 exposes
// the same Go functions through its built-in math bindings.
func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "math", Path: "math",
		Funcs: map[string]reflect.Value{
			"Abs":  reflect.ValueOf(math.Abs),
			"Mod":  reflect.ValueOf(math.Mod),
			"Sqrt": reflect.ValueOf(math.Sqrt),
		},
	})
}

// Each Frame gets the next input on the same instance. This detects
// repeated initialization and accidental loss of global or captured state.
var inputs = []int{0, 1, 5, 2}

type sources = map[string]string

func single(src string) sources { return sources{"main.go": "package main\n" + src} }

type example struct {
	Name  string  `json:"name"`
	Files sources `json:"files"`
	Want  []any   `json:"want"`
}

var examples = []example{
	{"functions", single(`
func square(n int) int { return n*n }
func add(a,b int) int { return a+b }
func Frame(n int) int { return add(square(n),4) }`), []any{4, 5, 29, 8}},
	{"recursion", single(`
func Frame(n int) int {
    if n<2 { return n }
    return Frame(n-1)+Frame(n-2)
}`), []any{0, 1, 5, 1}},
	{"init", single(`
var state = seed+1
var seed = 3
func init(){ state *= 2 }
func init(){ state++ }
func Frame(n int) int { state += n; return state }`), []any{9, 10, 15, 17}},
	// Keep the two init functions above in one file. ixgo's public
	// LoadAstPackage accepts an unordered map, so this test exercises
	// cross-file dependencies independently of file enumeration order.
	{"multiple_files", sources{
		"a.go": `package main
var state=step(seed)
func Frame(n int) int { state+=step(n); return state }`,
		"z.go": `package main
var seed=3
func step(n int) int { return n*2 }
func init() { state++ }`,
	}, []any{7, 9, 19, 23}},
	{"file_imports", sources{
		"main.go": `package main
import m "math"
func Frame(n int) float64 { return m.Sqrt(36)+distance(n) }`,
		"helper.go": `package main
import "math"
func distance(n int) float64 { return math.Abs(float64(-n)) }`,
	}, []any{6., 7., 11., 8.}},
	{"for", single(`
func Frame(n int) int {
    sum:=0
    for i:=0; i<n; i++ {
        if i==4 { break }
        if i%2==0 { continue }
        sum+=i
    }
    return sum
}`), []any{0, 0, 4, 1}},
	{"range_int", single(`
func Frame(n int) int { s:=0; for i:=range n { s+=i+1 }; return s }`), []any{0, 1, 15, 3}},
	{"range_slice", single(`
func Frame(n int) int {
    xs:=[]int{n,2,3}
    s:=0
    for i,v:=range xs { s+=i+v }
    return s
}`), []any{8, 9, 13, 10}},
	{"slices", single(`
func Frame(n int) []int {
    xs:=[]int{1,n}
    xs[0]+=xs[1]
    return append(xs,3)
}`), []any{[]int{1, 0, 3}, []int{2, 1, 3}, []int{6, 5, 3}, []int{3, 2, 3}}},
	{"switch", single(`
func Frame(n int) string {
    switch { case n==0: return "零"; case n%2==1: return "odd"; default: return "even" }
}`), []any{"零", "odd", "odd", "even"}},
	{"short_circuit", single(`
var hits int
func hit() bool { hits++; return true }
func Frame(n int) bool { return n>0 && hit() && hits==n }`), []any{false, true, false, false}},
	{"bitwise", single(`
func Frame(n int) int { return (n<<2)^3 }`), []any{3, 7, 23, 11}},
	{"math", single(`
import "math"
func Frame(n int) float64 {
    return math.Abs(float64(-n))+math.Sqrt(9)+math.Mod(float64(n),2)
}`), []any{3., 5., 9., 5.}},
	{"function_value", single(`
func add(n int) int { return n+2 }
func apply(f func(int)int,n int) int { return f(n) }
func Frame(n int) int { return apply(add,n) }`), []any{2, 3, 7, 4}},
	{"closure", single(`
func Frame(n int) int {
    inc:=func(i int){ n+=i }
    inc(1); inc(2)
    return n
}`), []any{3, 4, 8, 5}},
	{"returned_closure", single(`
func counter(n int) func() int { return func() int { n++; return n } }
func Frame(n int) int { f:=counter(n); return f()*10+f() }`), []any{12, 23, 67, 34}},
	{"struct_copy", single(`
type Point struct { X,Y int }
func Frame(n int) int {
    x:=Point{n,2}
    y:=x; y.X+=5
    return x.X+y.X+y.Y
}`), []any{7, 9, 17, 11}},
	{"value_method", single(`
type Score int
func (s Score) Double() int { return int(s)*2 }
func Frame(n int) int { return Score(n).Double() }`), []any{0, 2, 10, 4}},
	{"pointer_method", single(`
type Cell struct { N int }
func (c *Cell) Add(n int) { c.N+=n }
func Frame(n int) int { c:=Cell{N:2}; c.Add(n); return c.N }`), []any{2, 3, 7, 4}},
	{"alias_receiver", single(`
type T struct{ N int }
type A = T
func (t *A) Bump(n int) int { t.N+=n; return t.N }
func Frame(n int) int {
    var t T
    var h interface{ Bump(int) int } = &t
    return h.Bump(n) + t.Bump(3)
}`), []any{3, 5, 13, 7}},
	{"multiple_results", single(`
func pair(n int) (int,int) { return n,n+1 }
func Frame(n int) int { a,b:=pair(n); return a+b }`), []any{1, 3, 11, 5}},
	{"nested_map_handlers", single(`
func Frame(n int) int {
    value := n
    events := map[string]map[int]func(int)int{
        "add": {1:func(delta int) int { value+=delta; return value }},
    }
    event := events["add"]
    return event[1](2)*10 + events["add"][1](3)
}`), []any{25, 36, 80, 47}},
	{"map", single(`
func Frame(n int) int { m:=map[string]int{"key":n}; m["key"]++; return m["key"] }`), []any{1, 2, 6, 3}},
	{"defer", single(`
func Frame(n int) (result int) { defer func(){ result++ }(); return n }`), []any{1, 2, 6, 3}},
}

type observation struct {
	Phase       string   `json:"phase"`
	ResultTypes []string `json:"resultTypes,omitempty"`
	Values      []any    `json:"values,omitempty"`
	Error       string   `json:"error,omitempty"`
}

func (o *observation) invoke(call func(int) (any, error)) error {
	o.Phase = "call"
	for _, n := range inputs {
		v, err := call(n)
		if err != nil {
			return fmt.Errorf("Frame(%d): %w", n, err)
		}
		o.ResultTypes = append(o.ResultTypes, fmt.Sprintf("%T", v))
		if s, ok := v.([]int); ok {
			v = slices.Clone(s)
		}
		o.Values = append(o.Values, v)
	}
	o.Phase = "done"
	return nil
}

func observe(files sources, run func(sources, *observation) error) (o observation) {
	o.Phase = "compile"
	defer func() {
		if r := recover(); r != nil {
			o.Error = fmt.Sprint(r)
			o.Phase += "_panic"
		}
	}()
	if err := run(maps.Clone(files), &o); err != nil {
		o.Error = err.Error()
	}
	return
}

func runIXGo(files sources, o *observation) error {
	ctx := ixgo.NewContext(ixgo.EnableCachedReg | ixgo.SupportMultipleInterp)
	pkg := &ast.Package{Name: "main", Files: map[string]*ast.File{}}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := ctx.ParseFile(name, files[name])
		if err != nil {
			return err
		}
		pkg.Files[name] = f
	}
	built, err := ctx.LoadAstPackage("main", pkg)
	if err != nil {
		return err
	}
	i, err := ctx.NewInterp(built)
	if err != nil {
		return err
	}
	defer i.UnsafeRelease()
	o.Phase = "init"
	if err := i.RunInit(); err != nil {
		return err
	}
	return o.invoke(func(n int) (any, error) { return i.RunFunc("Frame", n) })
}

func runIXGo2(files sources, o *observation) error {
	p, err := compiler.CompileFiles(files, nil)
	return runProgram(p, err, o)
}

func runProgram(p *ixgo2.Program, err error, o *observation) error {
	if err != nil {
		return err
	}
	o.Phase = "init"
	i, err := p.New()
	if err != nil {
		return err
	}
	o.Phase = "bind"
	f, err := i.Bind("Frame")
	if err != nil {
		return err
	}
	return o.invoke(func(n int) (any, error) {
		v, err := f.Call(ixgo2.Int(n))
		if err != nil {
			return nil, err
		}
		return v.Interface(), nil
	})
}

type row struct {
	example
	IXGo   observation `json:"ixgo"`
	IXGo2  observation `json:"ixgo2"`
	Status string      `json:"status"`
}

// Set IXGO2_MATRIX to an output filename for the complete input and result
// matrix. Any rejected input, panic or mismatched result fails the test.
func TestGoCompatibility(t *testing.T) {
	report := struct {
		Inputs []int          `json:"inputs"`
		Counts map[string]int `json:"counts"`
		Cases  []row          `json:"cases"`
	}{Inputs: inputs, Counts: map[string]int{}}
	for _, ex := range examples {
		r := row{ex, observe(ex.Files, runIXGo), observe(ex.Files, runIXGo2), ""}
		switch {
		case r.IXGo.Phase != "done" || !reflect.DeepEqual(r.IXGo.Values, ex.Want):
			r.Status = "reference_error"
		case r.IXGo2.Phase == "compile" && strings.Contains(r.IXGo2.Error, "unsupported"):
			r.Status = "unsupported"
		case strings.HasPrefix(r.IXGo2.Phase, "compile"):
			r.Status = "compile_error"
		case r.IXGo2.Phase != "done":
			r.Status = "execution_error"
		case !slices.Equal(r.IXGo2.ResultTypes, r.IXGo.ResultTypes) || !reflect.DeepEqual(r.IXGo2.Values, r.IXGo.Values):
			r.Status = "mismatch"
		default:
			r.Status = "matched"
		}
		report.Counts[r.Status]++
		report.Cases = append(report.Cases, r)
		if r.Status == "matched" {
			t.Logf("%s: matched %v", ex.Name, r.IXGo2.Values)
		} else {
			t.Errorf("%s: %s, ixgo %+v, ixgo2 %+v, want %v", ex.Name, r.Status, r.IXGo, r.IXGo2, ex.Want)
		}
	}
	t.Logf("Go compatibility: %v", report.Counts)
	if path := os.Getenv("IXGO2_MATRIX"); path != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

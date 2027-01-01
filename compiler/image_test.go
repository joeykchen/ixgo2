package compiler

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"go/token"
	"go/types"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/vm"
	"github.com/joeykchen/ixgo2/runtime"
)

func reloadProgram(t *testing.T, p *engine.Program) (*engine.Program, error) {
	t.Helper()
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	return runtime.LoadBytecode(data)
}

func statePrograms(t *testing.T, src string) []*engine.Program {
	t.Helper()
	return compileAndReload(t, Options{Memoize: engine.MemoEnabled}, "package main\n"+src)
}

// Exercise the same package both directly and after image linking.
func programVariants(t *testing.T, src string) []*engine.Program {
	t.Helper()
	return compileAndReload(t, Options{}, src)
}

func compileAndReload(t *testing.T, opt Options, src string) []*engine.Program {
	t.Helper()
	p, err := opt.CompileFiles(map[string]string{"state.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	q, err := reloadProgram(t, p)
	if err != nil {
		t.Fatal(err)
	}
	return []*engine.Program{p, q}
}

func BenchmarkBytecode(b *testing.B) {
	for _, n := range []int{1, 256} {
		var src strings.Builder
		src.WriteString("package main\n")
		for j := range n {
			fmt.Fprintf(&src, "func F%d(x int) int {if x<0 {return -x}; return x*%d+%d}\n", j, j+1, j)
		}
		p, err := Compile("bench.go", src.String(), nil)
		if err != nil {
			b.Fatal(err)
		}
		raw, err := runtime.MarshalBytecode(p)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("%d/Encode", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := runtime.MarshalBytecode(p); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(raw)), "bytes/image")
		})
		b.Run(fmt.Sprintf("%d/Entry", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := runtime.MarshalEntryPoints(p, "F0"); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("%d/Decode", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var img image.Program
				if _, err := image.Decode(raw, &img); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("%d/Load", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := runtime.LoadBytecode(raw); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(raw)), "bytes/image")
		})
	}
}

func TestImageEntryNames(t *testing.T) {
	p, err := Compile("names.go", `package main
var z string
var a int
func unused() {}
func helper() int { return a + len(z) + 41 }
func Run() int { return helper()+1 }`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Keep every alias of a reachable function. The unused body could
	// not be serialized even if a later pass were to remove it.
	code := engine.CodeOf(p)
	code.Names["Alias"] = code.Names["Run"]
	compiledFunc(p, "unused").CallPlans = []engine.HostCallPlan{{}}
	data, err := runtime.MarshalEntryPoints(p, "Run", "Alias")
	if err != nil {
		t.Fatal(err)
	}
	var img image.Program
	if _, err := image.Decode(data, &img); err != nil {
		t.Fatal(err)
	}
	want := bytecode.Entries(map[string]engine.Reg{"Alias": 0, "Run": 0, "helper": 1})
	if len(img.Functions) != 2 || !slices.Equal(img.Names, want) {
		t.Fatalf("got %d functions and %v, want two functions and %v", len(img.Functions), img.Names, want)
	}
	vars := []bytecode.Variable[engine.Kind]{
		{Name: "a", Index: 1, Kind: engine.Integer},
		{Name: "z", Index: 0, Kind: engine.Text},
	}
	if !slices.Equal(img.Variables, vars) {
		t.Fatalf("variables = %v, want %v", img.Variables, vars)
	}
	again, err := runtime.MarshalEntryPoints(p, "Alias")
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("unstable entry point image", err)
	}
}

func TestImageMemoReceiverPruning(t *testing.T) {
	const src = `
type T struct{ X int }
func (v T) base(n int) int { return n + v.X }
func (v T) tree(n int) int {
	if n < 2 { return v.base(n) }
	return v.tree(n-1) + v.tree(n-2)
}
func leaf() int { return T{2}.base(40) }
func root() int { return T{2}.tree(7) }`
	for _, p := range statePrograms(t, src) {
		for _, name := range []string{"leaf", "root"} {
			data, err := runtime.MarshalEntryPoints(p, name)
			if err != nil {
				t.Fatal(err)
			}
			var img image.Program
			if _, err := image.Decode(data, &img); err != nil {
				t.Fatal(err)
			}
			for i := range img.Functions {
				fn := &img.Functions[i]
				want := engine.MemoEnabled && name == "root" && (fn.Name == "base" || fn.Name == "tree")
				if fn.Memo != want || (fn.MemoReceiver != nil) != want {
					t.Errorf("%s: %s memo=%v receiver=%v, want both %v", name, fn.Name, fn.Memo, fn.MemoReceiver, want)
				}
			}
		}
	}
}

func TestImageLiteralVariants(t *testing.T) {
	p, err := Compile("literal.go", "package main;func Run() int{return 7}", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	var img image.Program
	files, err := image.Decode(data, &img)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []engine.ImageLiteral{
		{Address: &engine.HostOrigin{Name: "X", External: true}, Closure: 1},
		{Query: "A", Bound: 1},
		{Reentry: &engine.ImageCallback{}, Text: "x"},
		{Imag: 1},
	} {
		img.Functions[0].Literals = []engine.ImageLiteral{x}
		bad, err := image.Encode(files, &img)
		if err != nil {
			t.Fatal(err)
		}
		_, linkErr := runtime.LoadBytecode(bad)
		_, importErr := runtime.BytecodeImports(bad)
		if linkErr == nil || importErr == nil || importErr.Error() != linkErr.Error() {
			t.Fatalf("inconsistent literal validation for %+v: link %v, imports %v", x, linkErr, importErr)
		}
	}
}

// Pin call records, the dense RecordZero mask, the masks used by select
// arms and a sorted name table whose first entry has a zero ID.
func TestImageRecordLayout(t *testing.T) {
	arms := []engine.SelectArm{
		{Instruction: engine.Instruction{Op: engine.OpChanSend, A: 1}, PC: 3},
		{Instruction: engine.Instruction{Op: engine.OpChanRecvOK, D: 2, B: 3}, PC: 4},
	}
	fn := engine.FunctionImage{
		Calls: []engine.HostCall{
			{Origin: engine.HostOrigin{Name: "f"}, X: 1, Y: 2},
			{Table: true, X: 3},
		},
		Operations: []engine.ImageOperation{{Zero: &engine.RecordZero{Missing: true}}},
		Literals:   []engine.ImageLiteral{{Select: &engine.Selection{Arms: arms}}},
	}
	img := image.Program{Functions: []engine.FunctionImage{fn}, Names: bytecode.Entries(map[string]engine.Reg{"z": 1, "a": 0})}
	data, err := image.Encode(token.NewFileSet(), &img)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		1, 2, 96, 2, 131, 32,
		3, 26, 1, 1, 'f', 1, 2, 9, 3,
		2, 4, 4, 2, 128, 128, 4, 1, 3,
		3, 5, 214, 1, 1, 3, 3, 11, 216, 1, 2, 3, 4,
		3, 1, 1, 'a', 3, 1, 'z', 1,
	}
	if !bytes.Equal(data[bytecode.HeaderSize:], want) {
		t.Fatalf("image layout changed: %x", data[bytecode.HeaderSize:])
	}
	var got image.Program
	if _, err := image.Decode(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, img) {
		t.Fatal("record did not round trip")
	}
}

// Regenerate on a 64-bit host with go run ./cmd/ixgo2 build -goos linux -goarch amd64 -o testdata/images/v1.ixb testdata/images/main.go.
func goldenImage(t testing.TB) []byte {
	t.Helper()
	data, err := os.ReadFile("../testdata/images/v1.ixb")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGoldenImage(t *testing.T) {
	data := goldenImage(t)
	p, err := runtime.LoadBytecode(data)
	if strconv.IntSize != 64 {
		if err == nil || err.Error() != "ixgo2: incompatible bytecode header. Rebuild and republish from source with a matching compiler" {
			t.Fatalf("wrong word size: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	again, err := runtime.MarshalBytecode(p)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("golden image changed on save", err)
	}
	checkPublishedPlans(t, p, nil)
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	run, err := i.Bind("Run")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := run.Call(); err != nil || got.Int() != 42 {
		t.Fatalf("Run = %v, %v", got, err)
	}
}

// Keep the checksum valid when exercising the generated record decoder.
func imageWithBody(body []byte) []byte {
	data := make([]byte, bytecode.HeaderSize+len(body))
	copy(data[bytecode.HeaderSize:], body)
	bytecode.WriteHeader(data)
	return data
}

func FuzzUnmarshalImage(f *testing.F) {
	f.Add(goldenImage(f)[bytecode.HeaderSize:])
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 64<<10 {
			return
		}
		// Only decode records. Never link or run generated inputs.
		var img image.Program
		files, err := image.Decode(imageWithBody(body), &img)
		if err != nil {
			return
		}
		// Re-encoding can canonicalize the input, including its varints.
		data, err := image.Encode(files, &img)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := image.Decode(data, new(image.Program)); err != nil {
			t.Fatalf("reading the normalized image: %v", err)
		}
	})
}

// Compare the full and closed images of the same compiler-produced program.
// Vary the operands and adapter, without invoking the published entry point.
func FuzzLoadBytecode(f *testing.F) {
	for _, n := range []int{0, 1, -32768, 32767, 32768, -32769} {
		f.Add(n, int16(n), n%2 == 0)
	}
	f.Fuzz(func(t *testing.T, limit int, delta int16, direct bool) {
		src := fmt.Sprintf(`package main
			func unused() int {return 99}
			func value(i int) int { if i < %d {report("limit")};return i+(%d) }
			func Run(n int) int { s:=0;for i:=0;i<n;i++{s+=value(i)};return s }
		`, limit, delta)
		h := engine.Bindings{"report": engine.HostFunc[func(string)](func(engine.CallFrame) { t.Fatal("unexpected invocation") })}
		if direct {
			h["report"] = func(string) { t.Fatal("unexpected invocation") }
		}
		p, err := Compile("frame.go", src, h)
		if err != nil {
			t.Fatal(err)
		}
		checkPublishedPlans(t, p, h)
	})
}

func checkPublishedPlans(t *testing.T, p *engine.Program, h engine.Bindings) {
	t.Helper()
	before := p.ExplainPlan()
	if after := relinkHostProgram(t, p, h).ExplainPlan(); !slices.Equal(before, after) {
		t.Fatalf("plan changed after reload: %+v vs %+v", before, after)
	}
	data, err := runtime.MarshalEntryPoints(p, "Run")
	if err != nil {
		t.Fatal(err)
	}
	q, err := (runtime.LoadOptions{}).LoadBytecode(data, h)
	if err != nil {
		t.Fatal(err)
	}
	after := q.ExplainPlan()
	namedPlan(t, after, "Run")
	for _, plan := range after {
		if plan.Name == "unused" || !slices.Contains(before, plan) {
			t.Fatalf("unexpected plan after pruning: %+v", plan)
		}
	}
}

func TestImageBinaryValidation(t *testing.T) {
	p, err := Compile("line.go", "package main\n//line origin.go:123:4\nfunc Run()int{return 7}\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := runtime.LoadBytecode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if pos := engine.CodeOf(q).Files.Position(compiledFunc(q, "Run").Entry); pos.Line != 123 || pos.Filename != "origin.go" {
		t.Fatal(pos)
	}
	again, err := runtime.MarshalBytecode(q)
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatal("unstable bytecode", err)
	}
	const incompatible = "ixgo2: incompatible bytecode header. Rebuild and republish from source with a matching compiler"
	checkHeader := func(data []byte, want string) {
		t.Helper()
		if _, err := runtime.LoadBytecode(data); err == nil || err.Error() != want {
			t.Fatalf("header %.5x: got %v, want %s", data, err, want)
		}
	}
	for _, short := range [][]byte{nil, []byte("IXG2"), raw[:bytecode.HeaderSize]} {
		checkHeader(short, "ixgo2: incomplete bytecode header")
	}
	for _, prefix := range []string{"BAD2", "IXG1", "IXG10", "IXG\x02", string(raw[:4]) + "\x00"} {
		other := bytes.Clone(raw)
		copy(other, prefix)
		checkHeader(other, incompatible)
	}
	// Recompute the checksum so the decoder itself has to reject every cut.
	reject := func(body []byte) {
		t.Helper()
		if _, err := runtime.LoadBytecode(imageWithBody(body)); err == nil {
			t.Fatal("accepted malformed body", len(body))
		}
	}
	body := raw[bytecode.HeaderSize:]
	for i := range body {
		reject(body[:i])
	}
	reject(append(body, 0))
	reject(binary.AppendUvarint(nil, 1<<63))
	// Empty FileSet followed by a function count that cannot fit the input.
	reject(binary.AppendUvarint([]byte{0, 1 << 5}, math.MaxUint64))
}

// A function with all fields omitted takes one byte in the image but
// needs a full functionImage in memory. The writer and reader must agree
// on the expansion limit, even when the count fits a 16-bit table.
func TestImageExpansionLimit(t *testing.T) {
	const count = 1 << 14
	img := image.Program{Functions: make([]engine.FunctionImage, count)}
	if _, err := image.Encode(token.NewFileSet(), &img); err == nil {
		t.Fatal("encoded a table exceeding the reader budget")
	}
	body := binary.AppendUvarint([]byte{1, 2, 1 << 5}, count+1)
	body = append(body, make([]byte, count)...)
	data := imageWithBody(body)
	var got image.Program
	if _, err := image.Decode(data, &got); err == nil || got.Functions != nil {
		t.Fatalf("decoded an oversized function table, allocated %d records, err %v", len(got.Functions), err)
	}
}

// Native query and callback wrappers get IDs before user functions.
func TestImageDebugDeclarations(t *testing.T) {
	if bytecode.DebugUnsafePointer != types.UnsafePointer || bytecode.DebugLastBasic != types.UntypedNil {
		t.Fatal("debug type codes no longer match go/types")
	}
	p, err := Compile("debug.go", `package main
func add(x int) int { return x+1 }
func Run() int { return add(41) }`, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	p, err = runtime.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Run")
	if err != nil {
		t.Fatal(err)
	}
	var fn, arg engine.DebugInfo
	i.SetDebug(func(d engine.DebugInfo) {
		switch d.Name() {
		case "add":
			fn = d
		case "x":
			arg = d
		}
	})
	if got, err := f.Call(); err != nil || got.Int() != 42 {
		t.Fatal(got, err)
	}
	if fn.Name() != "add" || arg.Register() < 0 || engine.DebugDeclaration(&fn, nil) != nil || engine.DebugDeclaration(&arg, nil) != nil {
		t.Fatal("name and register lookup should need no Go declarations")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			x, value, ok := AsVar(&arg)
			if !ok || x != Object(&arg) || x.Type() != types.Typ[types.Int] || value != 41 {
				t.Errorf("invalid variable %v = %v", x, value)
			}
			add, ok := AsFunc(&fn)
			if !ok || add != Object(&fn) || add.Type().String() != "func(x int) int" {
				t.Errorf("invalid function %v", add)
			}
		})
	}
	wg.Wait()
	if again, err := runtime.MarshalBytecode(p); err != nil || !bytes.Equal(again, data) {
		t.Fatal("unstable debug declarations", err)
	}

	// A bad signature must fail at load time even without a debug hook.
	var img image.Program
	files, err := image.Decode(data, &img)
	if err != nil {
		t.Fatal(err)
	}
	for i := range img.Functions {
		if refs := img.Functions[i].Refs; len(refs) == 0 && refs != nil {
			t.Fatalf("unexpected empty reference list for %s", img.Functions[i].Name)
		}
	}
	for _, f := range img.Functions {
		for _, r := range f.Refs {
			if s := r.Signature; s != nil && len(s.Params) > 0 {
				s.Params[0].Basic = 0
			}
		}
	}
	bad, err := image.Encode(files, &img)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.LoadBytecode(bad); err == nil {
		t.Fatal("accepted unresolved debug parameter")
	}
}

func TestDebugIdentityAfterPruning(t *testing.T) {
	const src = `package main
func add(x byte) (n rune) { return rune(x)+1 }
func other(unreachable string) string { return unreachable }
func Unused() string { return other("unused") }
func pair[T any](_ T) int { f := add; return int(f(1)) + int(f(2)) }
func Run() int { return int(add(1)) + int(add(2)) + pair(0) + pair("") }`
	var want []byte
	for _, p := range programVariants(t, src) {
		data, err := runtime.MarshalEntryPoints(p, "Run")
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("unreachable")) || want != nil && !bytes.Equal(data, want) {
			t.Fatal("pruning kept unrelated declarations or depends on reload")
		}
		want = data
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		run, err := i.Bind("Run")
		if err != nil {
			t.Fatal(err)
		}
		var calls []*types.Func
		var locals []types.Object
		i.SetDebug(func(d runtime.DebugInfo) {
			switch d.Name() {
			case "f":
				locals = append(locals, Object(&d))
			case "add":
				fn, ok := AsFunc(&d)
				if !ok {
					t.Fatalf("missing declaration at %v", d.Position)
				}
				calls = append(calls, fn)
			}
		})
		if v, err := run.Call(); err != nil || v.Int() != 15 {
			t.Fatal(v, err)
		}
		if len(calls) != 2 || calls[0] != calls[1] || calls[0].Type().String() != "func(x byte) (n rune)" {
			t.Fatalf("declarations: %v", calls)
		}
		// Both instantiations declare f at the same position with the same Go signature.
		if len(locals) != 4 || locals[0] == nil || locals[2] == nil ||
			locals[0] != locals[1] || locals[2] != locals[3] || locals[0] == locals[2] {
			t.Fatalf("function variable declarations %v", locals)
		}
	}
}

func TestImageRegistrationOrder(t *testing.T) {
	const src = `package main
 import "reflect"
 func Run() int {
   a := [2]int{20,22}
   return int(reflect.ValueOf(a).Index(0).Int())+a[1]
 }`
	var want []byte
	for n := range 12 {
		p, err := Compile("main.go", src, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := runtime.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			want = raw
		} else if !bytes.Equal(want, raw) {
			t.Fatalf("unstable registration at build %d", n)
		}
	}
}

func TestImageInstructionBounds(t *testing.T) {
	p, err := Compile("bounds.go", `package main
 var G int
 func pair(a,b int)(int,int){return a,b}
 func Run(n int)int{a,b:=pair(n,G);return a+b}
 func hold(n int)func()int{return func()int{return n}}
 `, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := compiledFunc(p, "Run")
	n, end := engine.Reg(f.Size), engine.Reg(len(f.Code))
	absent, pair := engine.Reg(len(engine.CodeOf(p).Funcs)), engine.CodeOf(p).Names["pair"]
	check := func(name string, pc engine.Reg, bad engine.Instruction) {
		t.Run(name, func(t *testing.T) {
			old := f.Code[pc]
			defer func() { f.Code[pc] = old }()
			f.Code[pc] = bad
			checkBadImage(t, p)
		})
	}
	for _, op := range []engine.Opcode{
		engine.OpHostChain, engine.OpClosureCall, engine.OpGuardCall, engine.OpDirectHost, engine.OpMemoCall, engine.OpMemoReturn, engine.OpMemoWriteRef,
		vm.Invalid, engine.OpSequence + engine.Opcode(engine.Uint16Slice)*engine.SeqStride + engine.SeqStride - 1, ^engine.Opcode(0),
	} {
		old := f.Code[0].Op
		f.Code[0].Op = op
		_, err := runtime.MarshalBytecode(p)
		f.Code[0].Op = old
		if err == nil {
			t.Errorf("serialized runtime opcode %d", op)
		}
	}
	for name, bad := range map[string]engine.Instruction{
		"iterator results": {Op: engine.OpMapNext, D: n - 2, B: 2},
		"iterator arity":   {Op: engine.OpMapNext, B: 3},
		"map source":       {Op: engine.OpMapIter, A: n},
		"clear target":     {Op: engine.OpMapClear, D: n},
		"receiver message": {Op: engine.OpCheckReceiver, A: n},
		"host":             {Op: vm.Host},
		"builtin":          {Op: engine.OpBuiltin},
		"destination":      {Op: vm.IAdd, D: n},
		"source":           {Op: vm.Move, A: n},
		"offset source":    {Op: vm.IAddImm, A: n},
		"operand":          {Op: vm.IAdd, B: n},
		"jump":             {Op: vm.Jump, D: end},
		"branch":           {Op: vm.Next, D: end},
		"comparison":       {Op: vm.JumpIEq, B: n},
		"global load":      {Op: vm.LoadInt, A: engine.Reg(engine.CodeOf(p).GlobalCount)},
		"global store":     {Op: vm.Store, D: engine.Reg(engine.CodeOf(p).GlobalCount)},
		"direct call":      {Op: engine.OpCall, A: absent},
		"deferred call":    {Op: engine.OpDefer, A: absent},
		"spawn":            {Op: engine.OpGo, A: absent},
		"record":           {Op: engine.OpNewRecord, A: n},
		"closure":          {Op: engine.OpClosure, A: absent},
		"arguments":        {Op: engine.OpCall, A: pair, B: n - 1},
		"results":          {Op: engine.OpCall, A: pair, D: n - 1},
		"indirect":         {Op: engine.OpIndirect, A: n},
		"return":           {Op: engine.OpReturn, D: n},
		"tuple":            {Op: engine.OpMapGetOK, D: n - 1},
		"receive":          {Op: engine.OpChanRecvOK, D: n - 1, B: engine.Reg(engine.Integer)},
		"channel":          {Op: engine.OpChanSend, B: ^engine.Reg(0)},
		"array":            {Op: engine.OpArrayZero, B: ^engine.Reg(0)},
		"nested layout":    {Op: engine.OpArrayZero, A: 1, B: engine.Reg(engine.ArrayKind << 8)},
		"rune":             {Op: engine.OpDecodeRune, B: n - 1},
		"lookup":           {Op: engine.OpLookupPC, D: n - 1},
		"unwind":           {Op: engine.OpUnwind},
	} {
		check(name, 0, bad)
	}
	check("missing unwind", end-1, engine.Instruction{Op: engine.OpReturn})
	check("recovery", end-1, engine.Instruction{Op: engine.OpUnwind, D: end})
	t.Run("capture source", func(t *testing.T) {
		for _, child := range engine.CodeOf(p).Funcs {
			if len(child.Captures) > 0 {
				child.Captures[0].Src = ^engine.Reg(0)
				checkBadImage(t, p)
				return
			}
		}
		t.Fatal("missing closure")
	})
}

func checkBadImage(t *testing.T, p *engine.Program) {
	t.Helper()
	// Mutate before encoding so the image carries a freshly computed checksum.
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := runtime.LoadBytecode(data); got != nil || err == nil || !strings.Contains(err.Error(), "invalid bytecode") {
		t.Fatalf("invalid instruction: %v, %v", got, err)
	}
}

func TestImageOperandBoundaries(t *testing.T) {
	p, err := Compile("edges.go", `package main
 func noResult(){}
 func fallthroughEnd(n int) {if n==0{noResult()}}
 func panicOnly()(int,int,int,int){panic(1)}
 func seq(y func()bool){y()}
 func counted() int{return 1}
 func nested(a,b,c,d,e,f,g int){for range seq {defer counted()}}
 func loop(x []uint16) int{n:=0;for i:=0;i<len(x);i++{n+=int(x[i])};return n}
 func flags(ch chan bool)bool{v,ok:=<-ch;return v&&ok}
 func run(n int) int {fallthroughEnd(n);nested(0,1,2,3,4,5,6); return loop([]uint16{20,22})}
 `, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := runtime.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	i, err := q.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("run")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1} {
		if v, err := f.Call(engine.Int(n)); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestMinMaxImages(t *testing.T) {
	p, err := Compile("fold.go", `package main
 func Clamp(x int)int{return min(9,max(x,1))}
 func Float(x,y float64)float64{return min(x,y)}
 func Nested(x,y float64)float64{return Float(x,y)}
 func Wide(x,y uint)uint{return max(x,y)}
 func Concat(x,y string)string{return min(x,y)+max(x,y)}
 `, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := runtime.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*engine.Program{p, q} {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		run := func(name string, args ...engine.Value) engine.Value {
			f, err := i.Bind(name)
			if err != nil {
				t.Fatal(err)
			}
			if scalar := name == "Float" || name == "Clamp" || name == "Nested"; scalar != (len(engine.State(f).Words) > 0) || len(engine.State(f).Entry.Operations) != 0 {
				t.Fatal("unexpected dispatch", name)
			}
			v, err := f.Call(args...)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		if run("Clamp", engine.Int(11)).Int() != 9 || run("Clamp", engine.Int(-1)).Int() != 1 {
			t.Fatal("clamp")
		}
		if run("Wide", engine.Uint(3), engine.Uint(^uint(0))).Uint() != ^uint(0) {
			t.Fatal("unsigned")
		}
		if run("Concat", engine.String("z"), engine.String("a")).Text() != "az" {
			t.Fatal("text")
		}
		for _, fn := range []string{"Nested", "Float"} {
			if !math.Signbit(run(fn, engine.Float(0), engine.Float(math.Copysign(0, -1))).Float()) || !math.IsNaN(run(fn, engine.Float(0), engine.Float(math.NaN())).Float()) {
				t.Fatal(fn)
			}
		}
	}
}

func TestPublishedTarget(t *testing.T) {
	// No runtime import or platform constant is needed to retain source selection.
	opt := Options{Target: Target{GOOS: "js", GOARCH: "wasm"}}
	p, err := opt.CompileFiles(map[string]string{"main.go": "package main;func Run(){};func Other(){}"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, entries := range [][]string{nil, {"Run"}, nil} {
		data, err := image.Marshal(p, entries)
		if err != nil {
			t.Fatal(err)
		}
		p, err = runtime.LoadBytecode(data)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := runtime.SnapshotPlan(p, "test")
		if err != nil || plan.Target != "js/wasm" {
			t.Fatal(plan, err)
		}
	}
}

// Package upstream replays inputs extracted from the selected ixgo test tree.
// It uses only the public ixgo API, without linking ixgo into ixgo2.
package upstream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"io/fs"
	"iter"
	"math"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/bytes"
	_ "github.com/goplus/ixgo/pkg/errors"
	_ "github.com/goplus/ixgo/pkg/io"
	_ "github.com/goplus/ixgo/pkg/iter"
	_ "github.com/goplus/ixgo/pkg/math"
	_ "github.com/goplus/ixgo/pkg/path/filepath"
	_ "github.com/goplus/ixgo/pkg/reflect"
	_ "github.com/goplus/ixgo/pkg/strings"
	_ "github.com/goplus/ixgo/pkg/sync"
	_ "github.com/goplus/ixgo/pkg/sync/atomic"
	_ "github.com/goplus/ixgo/pkg/unique"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// A single test runs the probes serially. Bind both fmt implementations to
// memory so script output cannot be confused with the test runner's output.
var referenceOutput bytes.Buffer

// Exercise recover2's reflective cases without exposing the process environment
// or trapping the test binary when a script assertion fails.
func emptyEnv(string) string { return "" }
func unexpectedBreakpoint()  { panic("unexpected runtime.Breakpoint") }

func init() {
	// Bind process controls to guards so scripts cannot exit the runner.
	// A private variable supports Stdout identity and links without
	// exposing a process descriptor or any file constructors.
	stdout := new(os.File)
	ixgo.RegisterPackage(&ixgo.Package{Name: "os", Path: "os",
		NamedTypes: map[string]reflect.Type{"File": reflect.TypeFor[os.File]()},
		Vars:       map[string]reflect.Value{"Stdout": reflect.ValueOf(&stdout)},
		AliasTypes: map[string]reflect.Type{"FileMode": reflect.TypeFor[fs.FileMode](), "FileInfo": reflect.TypeFor[fs.FileInfo]()},
		Funcs:      map[string]reflect.Value{"Getenv": reflect.ValueOf(emptyEnv), "Exit": reflect.ValueOf(func(int) { panic("unexpected native os.Exit") })},
	})
	ixgo.RegisterPackage(&ixgo.Package{Name: "runtime", Path: "runtime",
		NamedTypes: map[string]reflect.Type{"Func": reflect.TypeFor[runtime.Func](), "Frames": reflect.TypeFor[runtime.Frames](), "Frame": reflect.TypeFor[runtime.Frame](), "MemStats": reflect.TypeFor[runtime.MemStats]()},
		Funcs: map[string]reflect.Value{
			"Callers": reflect.ValueOf(runtime.Callers), "Caller": reflect.ValueOf(runtime.Caller),
			"CallersFrames": reflect.ValueOf(runtime.CallersFrames), "FuncForPC": reflect.ValueOf(runtime.FuncForPC),
			"SetFinalizer": reflect.ValueOf(runtime.SetFinalizer),
			"GC":           reflect.ValueOf(runtime.GC), "ReadMemStats": reflect.ValueOf(runtime.ReadMemStats), "Version": reflect.ValueOf(runtime.Version),
			"Breakpoint": reflect.ValueOf(unexpectedBreakpoint),
			"Goexit":     reflect.ValueOf(func() { panic("unexpected native runtime.Goexit") }),
		},
		UntypedConsts: map[string]ixgo.UntypedConst{"Compiler": {Typ: "string", Value: constant.MakeString(runtime.Compiler)}},
	})
	ixgo.RegisterPackage(&ixgo.Package{Name: "token", Path: "go/token",
		NamedTypes: map[string]reflect.Type{"FileSet": reflect.TypeFor[token.FileSet]()},
	})
	ixgo.RegisterPackage(&ixgo.Package{Name: "fmt", Path: "fmt",
		Interfaces: map[string]reflect.Type{"Stringer": reflect.TypeFor[fmt.Stringer]()},
		Funcs: map[string]reflect.Value{
			"Print":   reflect.ValueOf(func(a ...any) (int, error) { return fmt.Fprint(&referenceOutput, a...) }),
			"Printf":  reflect.ValueOf(func(format string, a ...any) (int, error) { return fmt.Fprintf(&referenceOutput, format, a...) }),
			"Println": reflect.ValueOf(func(a ...any) (int, error) { return fmt.Fprintln(&referenceOutput, a...) }),
			"Sprint":  reflect.ValueOf(fmt.Sprint), "Sprintln": reflect.ValueOf(fmt.Sprintln),
			"Sprintf": reflect.ValueOf(fmt.Sprintf), "Errorf": reflect.ValueOf(fmt.Errorf),
		}})
}

type probe struct {
	name    string
	params  []string
	results int
	runFile bool
	awaitGC bool
	hook    *callbackInput
	closure bool
	variant string
	deref   string
	observe func(*ixgo.Interp, []ixgo2.Value) (any, error)
	literal *literalInput
	bound   [][]ixgo2.Value
	tail    func() [][]ixgo2.Value
}

// A real main takes precedence over synthetic input. For library fragments,
// only call free functions whose complete signature we can construct.
func entries(src string) []probe {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	named := namedTypes(f)
	var out, closures []probe
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || fn.Name.Name == "_" || fn.Name.Name == "init" || fn.Type.TypeParams != nil {
			continue
		}
		params, ok := probeParams(fn.Type.Params, named)
		p := probe{name: fn.Name.Name, params: params, results: fn.Type.Results.NumFields()}
		if !ok {
			p.tail = variadicInputs(fn.Type.Params)
			ok = p.tail != nil
		}
		if !ok {
			p.literal = p.literalInput(fn.Type.Params, named)
		}
		if !probeResults(fn.Type.Results, named) && !p.indirectResult(fn.Type, named, src) {
			continue
		}
		// Use returned functions only when no direct entry is available.
		// Existing scripts keep their entry points and execution order.
		if p.closure {
			if ok {
				closures = append(closures, p)
			}
			continue
		}
		if !ok && p.literal == nil {
			out = append(out, callbackEntries(fn, p)...)
			continue
		}
		if f.Name.Name == "main" && p.name == "main" && fn.Type.Params.NumFields() == 0 && p.results == 0 {
			p.checkProcessCalls(f)
			return []probe{p}
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return closures
	}
	return out
}

// Only RunFile exposes the process status. Check imported references,
// including aliases and dot imports, without matching comments or literals.
func (p *probe) checkProcessCalls(f *ast.File) {
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		op := map[string]string{"os": "Exit", "runtime": "Goexit"}[path]
		if op == "" {
			continue
		}
		name := path
		if imp.Name != nil {
			name = imp.Name.Name
		}
		for n := range ast.Preorder(f) {
			var sym string
			switch e := n.(type) {
			case *ast.Ident:
				if name == "." {
					sym = e.Name
				}
			case *ast.SelectorExpr:
				if id, ok := ast.Unparen(e.X).(*ast.Ident); ok && id.Name == name {
					sym = e.Sel.Name
				}
			}
			if sym == op {
				p.runFile = true
			}
			// RunFile owns the lifetime of outstanding GC callbacks.
			if path == "runtime" && sym == "SetFinalizer" {
				p.runFile, p.awaitGC = true, true
			}
		}
	}
}

// Leave the original five-second timer in charge of script assertions.
const finalizerTimeout = 6 * time.Second

var samples = make(map[string]func(int) ixgo2.Value)

// The same generator supplies value arguments and fresh pointer targets.
// No mutable state is shared between the reference, normal and stepped runs.
func registerSample[T ixgo2.Scalar](box func(T) ixgo2.Value, sample func(int) T) {
	name := reflect.TypeFor[T]().Name()
	samples[name] = func(n int) ixgo2.Value { return box(sample(n)) }
	samples["*"+name] = func(n int) ixgo2.Value { return ixgo2.Pointer(new(sample(n))) }
}

func init() {
	registerSample(ixgo2.Int, func(n int) int { return n })
	registerSample(ixgo2.Int8, func(n int) int8 { return int8(n) })
	registerSample(ixgo2.Int16, func(n int) int16 { return int16(n) })
	registerSample(ixgo2.Rune, func(n int) int32 { return int32(n) })
	registerSample(ixgo2.Int64, func(n int) int64 { return int64(n) })
	registerSample(ixgo2.Uint, func(n int) uint { return uint(n) })
	registerSample(ixgo2.Byte, func(n int) uint8 { return uint8(n) })
	registerSample(ixgo2.Uint16, func(n int) uint16 { return uint16(n) })
	registerSample(ixgo2.Uint32, func(n int) uint32 { return uint32(n) })
	registerSample(ixgo2.Uint64, func(n int) uint64 { return uint64(n) })
	registerSample(ixgo2.Uintptr, func(n int) uintptr { return uintptr(n) })
	registerSample(ixgo2.Float32, func(n int) float32 { return float32(n) + .25 })
	registerSample(ixgo2.Float, func(n int) float64 { return float64(n) + .25 })
	registerSample(ixgo2.Complex64, func(n int) complex64 { return complex(float32(n), .25) })
	registerSample(ixgo2.Complex128, func(n int) complex128 { return complex(float64(n), .25) })
	registerSample(ixgo2.Bool, func(n int) bool { return n%2 == 1 })
	registerSample(ixgo2.String, func(n int) string { return fmt.Sprintf("值%d", n) })
	samples["io.Reader"] = func(n int) ixgo2.Value {
		if n == 1 {
			return ixgo2.Any(bytes.NewBufferString("界"))
		}
		return ixgo2.Any(strings.NewReader("abc"))
	}
	samples["chan int"] = func(n int) ixgo2.Value {
		ch := make(chan int, 2)
		if n == 1 {
			close(ch)
		} else {
			ch <- 42 + n
		}
		return ixgo2.Chan(ch)
	}
	samples["[]struct{}"] = func(n int) ixgo2.Value {
		if n == 0 {
			return ixgo2.EmptyStructs(nil)
		}
		return ixgo2.EmptyStructs(make([]struct{}, n))
	}
	samples["[]int"] = func(n int) ixgo2.Value { return ixgo2.Ints([]int{n, n + 1, n + 2}) }
	samples["[]uint8"] = func(n int) ixgo2.Value { return ixgo2.Bytes([]byte{byte(n), 42, 0}) }
}

func namedTypes(f *ast.File) map[string]*ast.TypeSpec {
	named := map[string]*ast.TypeSpec{}
	for _, d := range f.Decls {
		decl, ok := d.(*ast.GenDecl)
		if !ok || decl.Tok != token.TYPE {
			continue
		}
		for _, s := range decl.Specs {
			spec := s.(*ast.TypeSpec)
			if spec.TypeParams == nil {
				named[spec.Name.Name] = spec
			}
		}
	}
	return named
}

func baseName(expr ast.Expr) string {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return ""
	}
	switch id.Name {
	case "byte":
		return "uint8"
	case "rune":
		return "int32"
	}
	return id.Name
}

// Only one level of native containers can cross the call boundary.
func sampleName(expr ast.Expr) string {
	switch x := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		return baseName(x.X) + "." + x.Sel.Name
	case *ast.StarExpr:
		return "*" + baseName(x.X)
	case *ast.ChanType:
		return "chan " + baseName(x.Value)
	case *ast.ArrayType:
		if x.Len != nil {
			return ""
		}
		if st, ok := ast.Unparen(x.Elt).(*ast.StructType); ok && st.Fields.NumFields() == 0 {
			return "[]struct{}"
		}
		return "[]" + baseName(x.Elt)
	}
	return baseName(expr)
}

func probeParams(list *ast.FieldList, named map[string]*ast.TypeSpec) ([]string, bool) {
	var result []string
	for _, field := range list.List {
		key := sampleName(field.Type)
		if spec := named[key]; spec != nil && spec.Assign.IsValid() {
			key = baseName(spec.Type)
		}
		if samples[key] == nil {
			return nil, false
		}
		for range max(1, len(field.Names)) {
			result = append(result, key)
		}
	}
	return result, true
}

func probeResults(list *ast.FieldList, named map[string]*ast.TypeSpec) bool {
	if list == nil {
		return true
	}
	for _, field := range list.List {
		typ := ast.Unparen(field.Type)
		if underlying := named[baseName(typ)]; underlying != nil && samples[baseName(underlying.Type)] != nil {
			continue
		}
		if a, ok := typ.(*ast.ArrayType); ok {
			typ = a.Elt
			if a.Len == nil && baseName(typ) == "any" {
				continue
			}
		}
		if samples[baseName(typ)] == nil {
			return false
		}
	}
	return true
}

type outcome struct {
	Stage   string   `json:"stage,omitempty"`
	Values  []string `json:"values,omitempty"`
	Print   string   `json:"print,omitempty"`
	Failure string   `json:"failure,omitempty"`
}

func (p probe) arguments(test string, indices []int) iter.Seq[[]ixgo2.Value] {
	if p.tail != nil {
		return slices.Values(p.tail())
	}
	if p.bound != nil {
		return slices.Values(p.bound)
	}
	if p.literal != nil {
		return slices.Values(p.literal.rows())
	}
	return func(yield func([]ixgo2.Value) bool) {
		for _, n := range indices {
			args := make([]ixgo2.Value, len(p.params))
			for j, k := range p.params {
				args[j] = samples[k](n + j)
				// Reproduce the zero-sized append overflow without allocating elements.
				if k == "[]struct{}" && n == 2 && test == "TestAppendLengthOverflowDiagnostic" {
					args[j] = ixgo2.EmptyStructs(make([]struct{}, math.MaxInt))
				}
			}
			if !yield(args) {
				return
			}
		}
	}
}

func (p probe) inputs(fixture *replayFixture, fn func([]ixgo2.Value) (any, error)) (o outcome) {
	if fixture.methods != nil {
		return fixture.methods.run(fixture.test, fn)
	}
	if fixture.callbacks != nil {
		return fixture.callbacks.run(p.name, fn)
	}
	if fixture.inner != nil {
		defer fixture.inner.check(&o)
	}
	samplesForCall := []int{0, 1, 5, 2}
	if p.deref != "" {
		samplesForCall = append(samplesForCall, -1)
	}
	if fixture.test == "TestBytecodeDeferredAndObjectEdges" {
		// The source passes -1 to exercise recovery. Each view has
		// only one backing scalar, so positive lengths cannot exceed 1.
		switch p.name {
		case "Slice", "String":
			samplesForCall = []int{-1, 0, 1}
		case "ObjectIndex", "Channel":
			samplesForCall = append(samplesForCall, -1)
		case "Local":
			samplesForCall = append(samplesForCall, 8)
		}
	}
	if h := p.hook; h != nil {
		samplesForCall, fn = h.inputs, h.wrap(fn, &o)
	}
	for args := range p.arguments(fixture.test, samplesForCall) {
		v, err := fn(args)
		for j, k := range p.params {
			o.capture(j, k, args[j])
		}
		if result, ok := p.termination(err); ok {
			return result
		}
		if err != nil {
			o.Stage = "call"
			if errors.Is(err, ixgo2.ErrBudget) {
				o.Stage = "budget"
			} else if errors.Is(err, ixgo2.ErrWouldBlock) {
				o.Stage = "blocked"
			}
			o.Failure = err.Error()
			switch e := err.(type) {
			case ixgo.FatalError:
				// ixgo reports both bounds errors and an escaped host panic as fatal.
				if _, ok := e.Value.(runtime.Error); ok || p.hook.panicked(e.Value) {
					o.Stage, o.Failure = "panic", panicPayload(e.Value)
				}
			case runtime.Error:
				o.Stage, o.Failure = "panic", panicPayload(e)
			case *ixgo2.PanicError:
				o.Stage, o.Failure = "panic", panicPayload(e.Value)
			case ixgo.PanicError:
				o.Stage, o.Failure = "panic", panicPayload(e.Value)
			}
			break
		}
		o.Values = append(o.Values, typedValue(v, p.results))
		if p.name == "main" || fixture.inner != nil {
			break
		}
	}
	return o
}

// Every input is private to one call. Drain its channel without blocking
// to compare sends, receives and close, even when the call panicked.
func (o *outcome) capture(j int, k string, v ixgo2.Value) {
	switch {
	case k == "chan int":
		ch := v.Interface().(chan int)
		values, closed := drainInput(ch)
		o.Values = append(o.Values, fmt.Sprintf("chan%d=%v closed=%t", j, values, closed))
	case strings.HasPrefix(k, "map[") || strings.HasPrefix(k, "[]") && k != "[]struct{}":
		o.Values = append(o.Values, fmt.Sprintf("arg%d=%s", j, typedValue(v.Interface(), 1)))
	case strings.HasPrefix(k, "*"):
		elem := reflect.ValueOf(v.Interface()).Elem().Interface()
		o.Values = append(o.Values, fmt.Sprintf("*arg%d=%s", j, typedValue(elem, 1)))
	}
}

func drainInput(ch chan int) (values []int, closed bool) {
	for {
		select {
		case n, ok := <-ch:
			if !ok {
				return values, true
			}
			values = append(values, n)
		default:
			return values, false
		}
	}
}

func panicPayload(v any) string {
	if err, ok := v.(error); ok {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("%T:%#v", v, v)
}

// A multi-result call crosses two different embedding APIs. Compare every
// element with its dynamic type and position, not the wrapper slice's name.
func typedValue(v any, results int) string {
	if results > 1 {
		t := reflect.ValueOf(v)
		if t.Kind() == reflect.Slice && t.Len() == results {
			values := make([]string, results)
			for i := range values {
				values[i] = typedValue(t.Index(i).Interface(), 1)
			}
			return "(" + strings.Join(values, ", ") + ")"
		}
	}
	return fmt.Sprintf("%T:%#v", v, v)
}

func nativeArgs(args []ixgo2.Value) []any {
	in := make([]any, len(args))
	for j, v := range args {
		in[j] = v.Interface()
	}
	return in
}

func (p probe) reference(src string, fixture *replayFixture) (o outcome) {
	referenceOutput.Reset()
	defer func() {
		if r := recover(); r != nil {
			o.Stage = "reference"
			o.Failure = fmt.Sprint(r)
		}
		o.Print = referenceOutput.String()
	}()
	// GC tracking must be requested at construction, before loading a program.
	mode := ixgo.SupportMultipleInterp | fixture.mode
	if !fixture.customBuiltins() {
		mode |= ixgo.DisableCustomBuiltin
	}
	ctx := ixgo.NewContext(mode)
	ctx.SetPrintOutput(&referenceOutput)
	if printAny(fixture.test) {
		ctx.Mode |= ixgo.EnablePrintAny
	}
	if op := directOps[fixture.test]; op != nil {
		defer installDirect(ctx, fixture.test, op)()
	}
	if err := fixture.register(ctx); err != nil {
		return outcome{Stage: "fixture", Failure: err.Error()}
	}
	if fixture.test == "TestRegisterBuiltin" {
		defer referenceBuiltins.check(&o)
	}
	if p.runFile {
		if p.awaitGC {
			var cancel context.CancelFunc
			ctx.RunContext, cancel = context.WithTimeout(context.Background(), finalizerTimeout)
			defer cancel()
		}
		// A deadline changes ixgo's Goexit outcome into a timeout. Use
		// the upstream RunFile configuration for process-level results.
		code, err := ctx.RunFile("main.go", src, nil)
		if errors.Is(err, ixgo.ErrGoexitDeadlock) && code == 2 {
			return outcome{Values: []string{err.Error()}}
		}
		if err != nil {
			return outcome{Stage: "reference", Failure: err.Error()}
		}
		return processStatus(code)
	}
	var cancel context.CancelFunc
	ctx.RunContext, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if fixture.session != nil {
		return referenceSession(ctx, src)
	}
	if fixture.test == "TestPanicPreserved" {
		return p.transformReference(ctx, src, fixture)
	}
	if fixture.test == inspectTest {
		return p.inspectPackage(ctx, src, fixture)
	}
	// A patch to fmt can import fmt itself only when loaded as a patch.
	if fixture.fmtPatch {
		src = fmt.Sprintf(`package main;import "fmt";func %[1]s(v ...any){fmt.%[1]s(v...)}`, p.name)
	}
	i, err := fixture.loadReference(ctx, src)
	if err != nil {
		return outcome{Stage: "compile", Failure: err.Error()}
	}
	defer i.UnsafeRelease()
	if err = i.RunInit(); err != nil {
		return outcome{Stage: "init", Failure: err.Error()}
	}
	if fixture.test == "TestNamedBindingsIndependentOfMembers" {
		addr, ok := i.GetVarAddr("offset")
		if !ok {
			return outcome{Stage: "fixture", Failure: "missing offset"}
		}
		*addr.(*int) = 2
	}
	if p.observe != nil {
		return p.inputs(fixture, func(args []ixgo2.Value) (any, error) { return p.observe(i, args) })
	}
	if p.needsClosedChannel(fixture) {
		if v, err := i.RunFunc("Run"); err != nil || v != true {
			return setupFailure(v, err)
		}
	}
	if fixture.workers != nil {
		return fixture.workers.run(func(n int) (any, error) { return i.RunFunc(p.name, n) })
	}
	if p.hook != nil {
		p.hook.value = ixgo2.Any(p.hook.host)
	}
	return p.inputs(fixture, func(args []ixgo2.Value) (any, error) {
		in := nativeArgs(args)
		if fixture.callbacks != nil && p.name == "Worker" {
			return nil, runGoexit(i, p.name, in)
		}
		v, err := i.RunFunc(p.name, in...)
		if p.closure && err == nil {
			if fn := v.(func() int); fn != nil {
				return fn(), nil
			}
			return nil, nil
		}
		if p.deref != "" && err == nil {
			v = pointee(v.(*int))
		}
		return v, err
	})
}

func processStatus(code int) outcome {
	return outcome{Values: []string{fmt.Sprintf("exit(%d)", code)}}
}

func (p probe) termination(err error) (outcome, bool) {
	if !p.runFile {
		return outcome{}, false
	}
	var exit *ixgo2.ExitError
	switch {
	case err == nil:
		return processStatus(0), true
	case errors.As(err, &exit):
		return processStatus(exit.Code), true
	case errors.Is(err, ixgo2.ErrGoexitDeadlock):
		return outcome{Values: []string{ixgo2.ErrGoexitDeadlock.Error()}}, true
	}
	return outcome{}, false
}

// Keep a short scheduling quantum, but permit long recursive workloads
// to resume. Both modes have the same total instruction ceiling.
const limit = 200_000
const callLimit = 8_000_000

func (p probe) candidate(prog *ixgo2.Program, buf *bytes.Buffer, budget int, fixture *replayFixture) (o outcome) {
	buf.Reset()
	defer func() { o.Print = buf.String() }()
	if fixture.lines != nil {
		defer fixture.lines.stopAll()
	}
	if err := fixture.reset(budget); err != nil {
		return outcome{Stage: "fixture", Failure: err.Error()}
	}
	if fixture.test == "TestRegisterBuiltin" {
		defer fixture.builtins.check(&o)
	}
	inst, err := prog.NewWithConfig(ixgo2.InstanceConfig{InitBudget: limit})
	if errors.Is(err, ixgo2.ErrWouldBlock) {
		return outcome{Stage: "blocked", Failure: err.Error()}
	}
	if errors.Is(err, ixgo2.ErrBudget) {
		return outcome{Stage: "budget", Failure: err.Error()}
	}
	if err != nil {
		if result, ok := p.termination(err); ok {
			return result
		}
		return outcome{Stage: "init", Failure: err.Error()}
	}
	if fixture.workers != nil {
		return fixture.workers.run(func(n int) (any, error) {
			fn, err := inst.Bind(p.name)
			if err != nil {
				return nil, err
			}
			v, err := invoke(fn, budget, ixgo2.Int(n))
			return v.Interface(), err
		})
	}
	if fixture.test == "TestNamedBindingsIndependentOfMembers" {
		if err := inst.SetGlobal("offset", ixgo2.Int(2)); err != nil {
			return outcome{Stage: "fixture", Failure: err.Error()}
		}
	}
	if p.needsClosedChannel(fixture) {
		setup, err := inst.Bind("Run")
		if err != nil {
			return setupFailure(nil, err)
		}
		if v, err := invoke(setup, budget); err != nil || v.Interface() != true {
			return setupFailure(v.Interface(), err)
		}
	}
	if p.literal != nil {
		if err := p.bindLiterals(inst); err != nil {
			return outcome{Stage: "fixture", Failure: err.Error()}
		}
	}
	if p.observe != nil {
		p.name = "Check"
	}
	if p.deref != "" {
		p.name = p.deref
	}
	f, err := inst.Bind(p.name)
	if err != nil {
		return outcome{Stage: "bind", Failure: err.Error()}
	}
	if fixture.session != nil {
		return fixture.session.candidate(f, budget)
	}
	if p.hook != nil {
		v, ok := inst.Global(p.hook.name)
		if !ok {
			return outcome{Stage: "fixture", Failure: "missing callback " + p.hook.name}
		}
		p.hook.value = v
	}
	return p.inputs(fixture, func(args []ixgo2.Value) (any, error) {
		var ctx context.Context
		if fixture.test == "TestContextCancelRace" || p.awaitGC {
			var cancel context.CancelFunc
			timeout := 2 * time.Second
			if p.awaitGC {
				timeout = finalizerTimeout
			}
			ctx, cancel = context.WithTimeout(context.Background(), timeout)
			defer cancel()
		}
		v, err := invokeContext(ctx, f, budget, args...)
		if p.closure && err == nil {
			fn := v.Func()
			if fn == nil {
				return nil, nil
			}
			v, err = invokeContext(ctx, fn, budget)
		}
		return v.Interface(), err
	})
}

func invoke(f *ixgo2.Func, budget int, args ...ixgo2.Value) (ixgo2.Value, error) {
	return invokeContext(nil, f, budget, args...)
}

func invokeContext(ctx context.Context, f *ixgo2.Func, budget int, args ...ixgo2.Value) (ixgo2.Value, error) {
	f.Budget = budget
	v, err := f.CallContext(ctx, args...)
	return finishCall(ctx, f, v, err)
}

func finishCall(ctx context.Context, f *ixgo2.Func, v ixgo2.Value, err error) (ixgo2.Value, error) {
	for n := f.Budget; errors.Is(err, ixgo2.ErrBudget) && n < callLimit; n += f.Budget {
		v, err = f.ResumeContext(ctx)
	}
	if errors.Is(err, ixgo2.ErrBudget) || errors.Is(err, ixgo2.ErrWouldBlock) {
		f.Cancel()
	}
	return v, err
}

func (o outcome) limited() bool {
	return o.Stage == "budget" || o.Stage == "blocked"
}

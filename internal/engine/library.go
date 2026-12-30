package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/constant"
	"io"
	"io/fs"
	"iter"
	"log"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/joeykchen/ixgo2/internal/engine/libcall"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Only named operations are exposed. No filesystem importer or runtime
// reflect.Call is needed, including in js/wasm.
var standardBindings = Bindings{
	"math.Sin": math.Sin, "math.Cos": math.Cos, "math.Tan": math.Tan,
	"math.Asin": math.Asin, "math.Acos": math.Acos, "math.Atan": math.Atan, "math.Atan2": math.Atan2,
	"math.Mod": math.Mod, "math.Sqrt": math.Sqrt, "math.Abs": math.Abs, "math.Pow": math.Pow,
	"math.Round": math.Round, "math.Trunc": math.Trunc, "math.Floor": math.Floor, "math.Ceil": math.Ceil,
	"math.Min": math.Min, "math.Max": math.Max, "math.Hypot": math.Hypot,
	"math.Exp": math.Exp, "math.Log": math.Log, "math.Log10": math.Log10,
	"math.IsNaN": math.IsNaN, "math.IsInf": math.IsInf, "math.Signbit": math.Signbit,
	"math.Copysign": math.Copysign, "math.NaN": math.NaN, "math.Inf": math.Inf,

	"log.Println":      Procedure{Signature: reflect.TypeOf(log.Println), Invoke: log.Println},
	"context.Canceled": LibraryError{context.Canceled}, "context.DeadlineExceeded": LibraryError{context.DeadlineExceeded},
	"reflect.TypeOf": viewOf, "reflect.SliceOf": SliceViewOf, "reflect.PointerTo": PointerViewOf,
	"errors.New": errors.New,

	"fmt.Sscan": scanText(fmt.Sscan), "fmt.Sscanln": scanText(fmt.Sscanln),
	"fmt.Sscanf": HostSpec{GoFunc: fmt.Sscanf, Invoke: func(f CallFrame) {
		scanInto(f, 2, func(args []any) (int, error) { return fmt.Sscanf(f.String(0), f.String(1), args...) })
	}},
	"fmt.Print": FormatBinding{fmt.Print}, "fmt.Println": FormatBinding{fmt.Println}, "fmt.Printf": FormatBinding{fmt.Printf},
	"fmt.Sprint": FormatBinding{fmt.Sprint}, "fmt.Sprintln": FormatBinding{fmt.Sprintln}, "fmt.Sprintf": FormatBinding{fmt.Sprintf}, "fmt.Errorf": FormatBinding{fmt.Errorf},

	"bytes.Equal": bytes.Equal, "bytes.Compare": bytes.Compare, "bytes.IndexByte": bytes.IndexByte,
	"strings.IndexByte": strings.IndexByte,
	"strings.Contains":  strings.Contains, "strings.HasPrefix": strings.HasPrefix, "strings.HasSuffix": strings.HasSuffix,
	"strings.TrimPrefix": strings.TrimPrefix, "strings.TrimSuffix": strings.TrimSuffix, "strings.TrimSpace": strings.TrimSpace,
	"strings.ToUpper": strings.ToUpper, "strings.ToLower": strings.ToLower, "strings.ToTitle": strings.ToTitle,
	"strings.Cut": strings.Cut, "strings.Join": strings.Join, "strings.Split": strings.Split, "strings.Repeat": strings.Repeat,

	"path/filepath.Split": filepath.Split, "path/filepath.Base": filepath.Base,
	"path/filepath.Dir": filepath.Dir, "path/filepath.Clean": filepath.Clean,
	"os.Getenv":     processGetenv,
	"os.ErrInvalid": LibraryError{fs.ErrInvalid}, "os.ErrClosed": LibraryError{fs.ErrClosed},
	"io.EOF": LibraryError{io.EOF}, "io.ErrShortWrite": LibraryError{io.ErrShortWrite},
	"io.ErrUnexpectedEOF": LibraryError{io.ErrUnexpectedEOF}, "io.ErrShortBuffer": LibraryError{io.ErrShortBuffer},
	"runtime.GC": runtime.GC, "runtime.Version": runtime.Version, "runtime.NumCPU": runtime.NumCPU,
}

// StandardBindings exposes runtime symbols without sharing the linker's map.
func StandardBindings() iter.Seq2[string, any] { return maps.All(standardBindings) }

func scanText(fn func(string, ...any) (int, error)) HostSpec {
	return HostSpec{GoFunc: fn, Invoke: func(f CallFrame) {
		scanInto(f, 1, func(args []any) (int, error) { return fn(f.String(0), args...) })
	}}
}

func scanInto(f CallFrame, tail int, scan func([]any) (int, error)) {
	var n int
	err := f.WithNativeArgs(tail, func(args []any) error {
		var e error
		n, e = scan(args)
		return e
	})
	f.SetInt(0, n)
	f.SetError(1, err)
}

// Keep the original identity when fmt.Errorf wraps a script value. Only
// the precomputed message crosses into Go's formatter.
type formattedCause struct {
	cause   any
	message string
}

func (c *formattedCause) Error() string { return c.message }

func errorCause(err error) any {
	if c, ok := err.(*formattedCause); ok {
		return c.cause
	}
	return err
}

var libraryAdapters = map[string]map[string]libcall.Adapter{
	"hash/maphash": libcall.Hash(hashKey),
	"math/rand/v2": libcall.Rand,
	"time":         libcall.Time,
	"context":      libcall.Context,
	"unique":       uniqueAdapters,
	"weak":         weakAdapters,
	"runtime":      cleanupAdapters,
	"sync/atomic": {
		"sameType": libcall.Func[func(any, any) bool](func(r []Slot, d, x, y Reg) {
			r[d] = vm.Boolean(sameDynamicType(r[x].X, r[y].X))
		}),
	},
	"strings": libcall.Strings,
	"embed":   libcall.Embed,
	"fmt": {
		"plan": libcall.Func[func(string, []any) (string, []any, []int, string)](func(r []Slot, d, x, y Reg) {
			f, out, order, modes := planFormat(r[x].Text(), sliceOf[any](r[y].X))
			r[d], r[d+1], r[d+2], r[d+3] = vm.Str(f), Slot{X: out}, Slot{X: order}, vm.Str(modes)
		}),
		"nilReceiver": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) {
			b, ok := r[x].X.(*scriptBox)
			r[d] = Slot{}
			if ok && b.typ.Kind == PointerKind && nilAddress(b.value) {
				r[d].X = printedNil{}
			}
		}),
		"data": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) { r[d] = Slot{X: printable(hostAny(&r[x]))} }),
		"words": libcall.Func[func(any, string) any](func(r []Slot, d, x, y Reg) {
			v := r[x].X
			if b, ok := v.(*scriptBox); ok && b.typ.Kind == Text || reflect.TypeOf(v).Kind() == reflect.String {
				r[d] = Slot{X: r[y].Text()}
			} else {
				r[d] = Slot{X: printedValue{r[y].Text()}}
			}
		}),
		"syntax": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) { r[d] = Slot{X: goSyntax(r[x].X)} }),
		"formatCause": libcall.Func[func(error, string) error](func(r []Slot, d, x, y Reg) {
			r[d] = Slot{X: &formattedCause{cause: r[x].X, message: r[y].Text()}}
		}),
	},
	"errors": {
		"nativeUnwrap": libcall.Func[func(error) error](func(r []Slot, d, x, _ Reg) {
			err, _ := r[x].X.(error)
			r[d] = Slot{X: errorCause(errors.Unwrap(err))}
		}),
		"nativeChildren": libcall.Func[func(error) []any](func(r []Slot, d, x, _ Reg) {
			var out []any
			if e, ok := r[x].X.(interface{ Unwrap() []error }); ok {
				for _, child := range e.Unwrap() {
					out = append(out, errorCause(child))
				}
			}
			r[d] = Slot{X: out}
		}),
		"nativeIs": libcall.Func[func(error, error) bool](func(r []Slot, d, x, y Reg) {
			e, ok := r[x].X.(interface{ Is(error) bool })
			target, _ := r[y].X.(error)
			r[d] = vm.Boolean(ok && target != nil && e.Is(target))
		}),
	},
}

func LibraryAdapters(pkg string) iter.Seq2[string, libcall.Adapter] {
	return maps.All(libraryAdapters[pkg])
}

func (s *HostCallPlan) linkLibrary() (NativeCall, error) {
	o := s.Origin
	pkg, name, _ := strings.Cut(o.Name, ".")
	a, ok := libraryAdapters[pkg][name]
	if !ok || o.Signature != a.Signature || s.Boxed != nil || o.Linked || o.External ||
		a.In < 1 && s.X != 0 || a.In < 2 && s.Y != 0 {
		return NativeCall{}, fmt.Errorf("ixgo2: invalid private library adapter %q", o.Name)
	}
	s.In, s.Out = a.In, a.Out
	return NativeCall{X: s.X, Y: s.Y, Invoke: a.Invoke}, nil
}

func isConstant(x any) bool { _, ok := x.(constant.Value); return ok }

// Reuse the same Go declaration for the imported interface, a host
// argument and native dispatch through a structurally identical interface.
type StreamMethod struct {
	NativeAssertion
	Run NativeQuery
}

func stream[T any](name string, method any, run nativeQueryFunc) *StreamMethod {
	assertion := nativeInterface[T](name)
	entry := &queryEntry{
		name: assertion.GoType.String() + "." + name,
		call: run,
		decl: queryDecl{Sig: reflect.TypeOf(method), Form: StreamQuery},
	}
	return &StreamMethod{assertion, NativeQuery{entry}}
}

// A dynamic reflect.Type.Method query keeps every exported method of
// reachable host types linked, even when the receiver is an interface.
func indexStreams(methods ...*StreamMethod) map[string]*StreamMethod {
	m := make(map[string]*StreamMethod, len(methods))
	for _, s := range methods {
		m[s.name] = s
	}
	return m
}

func streamFor(t reflect.Type) *StreamMethod {
	if t.NumMethod() == 1 {
		for _, s := range streamMethods {
			if t.Implements(s.GoType) {
				return s
			}
		}
	}
	return nil
}

var streamMethods = indexStreams(
	stream[io.Reader]("Read", io.Reader.Read, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.Reader).Read(sliceOf[byte](r[1].X))
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	}),
	stream[io.ByteReader]("ReadByte", io.ByteReader.ReadByte, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.ByteReader).ReadByte()
		r[0], r[1] = Slot{I: int(n)}, Slot{X: err}
	}),
	stream[io.Writer]("Write", io.Writer.Write, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.Writer).Write(sliceOf[byte](r[1].X))
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	}),
	stream[io.StringWriter]("WriteString", io.StringWriter.WriteString, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.StringWriter).WriteString(r[1].Text())
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	}),
)

// StreamMethods returns copies so compiler declarations cannot change the linker.
func StreamMethods() iter.Seq2[string, StreamMethod] {
	return func(yield func(string, StreamMethod) bool) {
		for name, s := range streamMethods {
			if !yield(name, *s) {
				return
			}
		}
	}
}

func bindReader[T, U any](q *querySet, name string, method func(T) U, in func(Slot) T, out func(U) Slot) {
	q.method(name, reflect.TypeOf(method), func(_ *Instance, r []Slot) { r[0] = out(method(in(r[0]))) })
}

type nativeQueryFunc func(*Instance, []Slot)

// NativeQuery identifies one immutable registration, even for closures
// that share a function entry point.
type NativeQuery struct{ *queryEntry }

type queryEntry struct {
	name string
	call nativeQueryFunc
	decl queryDecl // Keep the declaration private on NativeQuery.
}

func (q NativeQuery) Valid() bool { return q.queryEntry != nil && q.call != nil }

func (q NativeQuery) registered() bool { return q.Valid() && queries.Load().byName[q.name] == q }

func (q NativeQuery) invoke(i *Instance, r []Slot) { q.call(i, r) }

type queryForm uint8

const (
	packageQuery queryForm = iota
	MethodQuery
	StreamQuery
)

// Method expressions include the receiver in the first parameter slot.
type queryDecl struct {
	Sig     reflect.Type
	Form    queryForm
	Selects bool
}

// The compiler gets a copy of the declaration and an opaque handle.
type queryTarget struct {
	Run NativeQuery
	queryDecl
}

type querySet struct{ byName map[string]NativeQuery }

var coreQueries = newQuerySet()
var queries atomic.Pointer[querySet]

func init() {
	queries.Store(&coreQueries)
	if nativeMethods {
		EnableExactConstants()
		EnableScriptReflection()
	}
}

// CoreQuery uses the same keys as the linker, including method receivers.
func CoreQuery(name string) bool {
	_, ok := coreQueries.byName[name]
	return ok
}

// EnableScriptReflection adds the optional script library at package init.
// Publish once so concurrent callers keep the same handles.
func EnableScriptReflection() {
	if queries.Load() != &coreQueries {
		return
	}
	q := querySet{maps.Clone(coreQueries.byName)}
	q.bindReflection()
	queries.CompareAndSwap(&coreQueries, &q)
}

// NativeQueries yields a stable order for method and interface declarations.
func NativeQueries() iter.Seq2[string, queryTarget] {
	return func(yield func(string, queryTarget) bool) {
		targets := queries.Load().byName
		for _, name := range slices.Sorted(maps.Keys(targets)) {
			run := targets[name]
			if !yield(name, queryTarget{run, run.decl}) {
				return
			}
		}
	}
}

func (q *querySet) add(name string, call nativeQueryFunc, decl queryDecl) {
	// Match go/types.Func.FullName for method expressions.
	if decl.Form == MethodQuery {
		t := decl.Sig.In(0)
		prefix := ""
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
			prefix = "*"
		}
		if t.PkgPath() != "" {
			prefix += t.PkgPath() + "."
		}
		name = "(" + prefix + t.Name() + ")." + name
	}
	q.byName[name] = NativeQuery{&queryEntry{name, call, decl}}
}

// Register only a query's signature. Passing a live function to a
// non-inlined registry can link its native implementation into the player.
func (q *querySet) method(name string, sig reflect.Type, run nativeQueryFunc) {
	q.add(name, run, queryDecl{Sig: sig, Form: MethodQuery})
}

func (q *querySet) function(name string, sig reflect.Type, run nativeQueryFunc) {
	q.add(name, run, queryDecl{Sig: sig})
}

// Queries backed only by the VM have no corresponding Go declaration.
func bindQuery[Sig any](q *querySet, name string, run nativeQueryFunc) {
	q.function(name, reflect.TypeFor[Sig](), run)
}

func newQuerySet() querySet {
	q := querySet{make(map[string]NativeQuery)}
	for _, s := range streamMethods {
		q.byName[s.Run.name] = s.Run
	}
	q.bindTypeIdentity()
	q.method("Error", reflect.TypeOf(error.Error), func(_ *Instance, r []Slot) { r[0] = vm.Str(r[0].X.(error).Error()) })
	q.method("RuntimeError", reflect.TypeOf(runtime.Error.RuntimeError), func(_ *Instance, r []Slot) { r[0].X.(runtime.Error).RuntimeError() })
	// String has the same signature on reflect.Type and constant.Value.
	q.method("Kind", reflect.TypeOf(constant.Value.Kind), func(_ *Instance, r []Slot) { r[0] = Slot{I: int(r[0].X.(constant.Value).Kind())} })
	q.method("ExactString", reflect.TypeOf(constant.Value.ExactString), func(_ *Instance, r []Slot) { r[0] = vm.Str(r[0].X.(constant.Value).ExactString()) })
	mode := func(v Slot) fs.FileMode { return fs.FileMode(v.I) }
	pack := func(v fs.FileMode) Slot { return vm.Integer(int(v)) }
	bindReader(&q, "String", fs.FileMode.String, mode, vm.Str)
	bindReader(&q, "IsDir", fs.FileMode.IsDir, mode, vm.Boolean)
	bindReader(&q, "IsRegular", fs.FileMode.IsRegular, mode, vm.Boolean)
	bindReader(&q, "Perm", fs.FileMode.Perm, mode, pack)
	bindReader(&q, "Type", fs.FileMode.Type, mode, pack)
	q.bindProcess()
	q.function("runtime.ReadMemStats", reflect.TypeOf(runtime.ReadMemStats), func(_ *Instance, r []Slot) {
		libcall.ReadMemStats(resolvePointer(nil, r[0].X, r[0].I))
	})
	q.function("go/constant.MakeInt64", reflect.TypeOf(constant.MakeInt64), func(_ *Instance, r []Slot) { r[0] = Slot{X: constant.MakeInt64(int64(r[0].I))} })
	q.function("go/constant.Int64Val", reflect.TypeOf(constant.Int64Val), func(_ *Instance, r []Slot) {
		v, _ := r[0].X.(constant.Value)
		n, ok := constant.Int64Val(v)
		r[0], r[1] = Slot{I: int(n)}, vm.Boolean(ok)
	})
	return q
}

func queryKind(t reflect.Type) Kind {
	switch t {
	case reflect.TypeFor[reflect.Value]():
		return ReflectValueKind
	case reflect.TypeFor[[]reflect.Value]():
		return ReferenceSlice
	}
	if t.Kind() == reflect.UnsafePointer {
		return OpaqueKind
	}
	return hostKind(t)
}

func (f *Function) validQuery(name string, sig reflect.Type) bool {
	if f.Name != QueryFrameName(name) || f.Variadic != sig.IsVariadic() || len(f.Params) != sig.NumIn() || len(f.Results) != sig.NumOut() {
		return false
	}
	for j, k := range f.Params {
		want := queryKind(sig.In(j))
		if k != want && !(j == 0 && want == ErrorKind && k == InterfaceKind) {
			return false
		}
	}
	for j, k := range f.Results {
		if k != queryKind(sig.Out(j)) {
			return false
		}
	}
	return true
}

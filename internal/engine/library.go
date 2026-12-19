package engine

import (
	"context"
	"errors"
	"fmt"
	"go/constant"
	"io"
	"io/fs"
	"log"
	"math"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine/libcall"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Only named operations are exposed. No filesystem importer or runtime
// reflect.Call is needed, including in js/wasm.
var mathLib = Bindings{
	// The script target has a 64-bit word, even when compiled by a 32-bit host.
	"math.MinInt": int64(math.MinInt64), "math.MaxInt": int64(math.MaxInt64), "math.MaxUint": uint64(math.MaxUint64),
	"math.MinInt8": math.MinInt8, "math.MaxInt8": math.MaxInt8, "math.MaxUint8": math.MaxUint8,
	"math.MinInt16": math.MinInt16, "math.MaxInt16": math.MaxInt16, "math.MaxUint16": math.MaxUint16,
	"math.MinInt32": math.MinInt32, "math.MaxInt32": math.MaxInt32, "math.MaxUint32": uint64(math.MaxUint32),
	"math.MinInt64": int64(math.MinInt64), "math.MaxInt64": int64(math.MaxInt64), "math.MaxUint64": uint64(math.MaxUint64),

	"math.Pi":                     Decimal("3.14159265358979323846264338327950288419716939937510582097494459"),
	"math.E":                      Decimal("2.71828182845904523536028747135266249775724709369995957496696763"),
	"math.MaxFloat64":             math.MaxFloat64,
	"math.SmallestNonzeroFloat64": math.SmallestNonzeroFloat64,
	"math.Sin":                    math.Sin, "math.Cos": math.Cos, "math.Tan": math.Tan,
	"math.Asin": math.Asin, "math.Acos": math.Acos, "math.Atan": math.Atan, "math.Atan2": math.Atan2,
	"math.Mod": math.Mod, "math.Sqrt": math.Sqrt, "math.Abs": math.Abs, "math.Pow": math.Pow,
	"math.Round": math.Round, "math.Trunc": math.Trunc, "math.Floor": math.Floor, "math.Ceil": math.Ceil,
	"math.Min": math.Min, "math.Max": math.Max, "math.Hypot": math.Hypot,
	"math.Exp": math.Exp, "math.Log": math.Log, "math.Log10": math.Log10,
	"math.IsNaN": math.IsNaN, "math.IsInf": math.IsInf, "math.Signbit": math.Signbit,
	"math.Copysign": math.Copysign, "math.NaN": math.NaN, "math.Inf": math.Inf,
}

var Standard = map[string]Bindings{
	"log":     {"log.Println": Procedure{Signature: reflect.TypeOf(log.Println), Invoke: log.Println}},
	"context": {"context.Canceled": LibraryError{context.Canceled}, "context.DeadlineExceeded": LibraryError{context.DeadlineExceeded}},
	"math":    mathLib,
	"reflect": {"reflect.TypeOf": viewOf, "reflect.SliceOf": SliceViewOf, "reflect.PointerTo": PointerViewOf},
	"errors":  {"errors.New": errors.New},
	"fmt": {
		"fmt.Sscan": scanText(fmt.Sscan), "fmt.Sscanln": scanText(fmt.Sscanln),
		"fmt.Sscanf": HostSpec{GoFunc: fmt.Sscanf, Invoke: func(f CallFrame) {
			scanInto(f, 2, func(args []any) (int, error) { return fmt.Sscanf(f.String(0), f.String(1), args...) })
		}},
		"fmt.Print": fmt.Print, "fmt.Println": fmt.Println, "fmt.Printf": FormatBinding{fmt.Printf},
		"fmt.Sprint": fmt.Sprint, "fmt.Sprintln": fmt.Sprintln, "fmt.Sprintf": FormatBinding{fmt.Sprintf}, "fmt.Errorf": FormatBinding{fmt.Errorf},
	},
	"strings": {
		"strings.Contains": strings.Contains, "strings.HasPrefix": strings.HasPrefix, "strings.HasSuffix": strings.HasSuffix,
		"strings.TrimPrefix": strings.TrimPrefix, "strings.TrimSuffix": strings.TrimSuffix, "strings.TrimSpace": strings.TrimSpace,
		"strings.ToUpper": strings.ToUpper, "strings.ToLower": strings.ToLower, "strings.ToTitle": strings.ToTitle,
		"strings.Cut": strings.Cut, "strings.Join": strings.Join, "strings.Split": strings.Split, "strings.Repeat": strings.Repeat,
	},
	"path/filepath": {
		"path/filepath.Split": filepath.Split, "path/filepath.Base": filepath.Base,
		"path/filepath.Dir": filepath.Dir, "path/filepath.Clean": filepath.Clean,
	},
	"os": {"os.Exit": ControlOp(OpExit)},
	"io": {
		"io.EOF":           LibraryError{io.EOF},
		"io.ErrShortWrite": LibraryError{io.ErrShortWrite},
	},
	"runtime": {
		"runtime.GC": runtime.GC, "runtime.Version": runtime.Version, "runtime.Compiler": runtime.Compiler, "runtime.Goexit": ControlOp(opGoexit),
	},
}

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

var LibraryAdapters = map[string]map[string]libcall.Adapter{
	"hash/maphash": libcall.Hash(hashKey),
	"math/rand/v2": libcall.Rand,
	"time":         libcall.Time,
	"context":      libcall.Context,
	"unique":       uniqueAdapters,
	"weak":         weakAdapters,
	"runtime":      cleanupAdapters,
	"strings":      libcall.Strings,
	"embed":        libcall.Embed,
	"fmt": {
		"scriptCause": libcall.Func[func(error) bool](func(r []Slot, d, x, _ Reg) {
			_, ok := r[x].X.(*scriptBox)
			r[d] = Slot{B: ok}
		}),
		"formatCause": libcall.Func[func(error, string) error](func(r []Slot, d, x, y Reg) {
			r[d] = Slot{X: &formattedCause{cause: r[x].X, message: r[y].Text}}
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
			r[d] = Slot{B: ok && target != nil && e.Is(target)}
		}),
	},
}

func (s *HostCallPlan) linkLibrary() (NativeCall, error) {
	o := s.Origin
	pkg, name, _ := strings.Cut(o.Name, ".")
	a, ok := LibraryAdapters[pkg][name]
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
	Run NativeQueryFunc
	sig reflect.Type
}

func stream[T any](method any, run NativeQueryFunc) *StreamMethod {
	return &StreamMethod{
		sig:             reflect.TypeOf(method),
		NativeAssertion: nativeInterface[T](reflect.TypeFor[T]().Method(0).Name),
		Run:             run,
	}
}

var StreamMethods = map[string]*StreamMethod{
	"Read": stream[io.Reader](io.Reader.Read, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.Reader).Read(sliceOf[byte](r[1].X))
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	}),
	"ReadByte": stream[io.ByteReader](io.ByteReader.ReadByte, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.ByteReader).ReadByte()
		r[0], r[1] = Slot{I: int(n)}, Slot{X: err}
	}),
	"Write": stream[io.Writer](io.Writer.Write, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.Writer).Write(sliceOf[byte](r[1].X))
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	}),
	"WriteString": stream[io.StringWriter](io.StringWriter.WriteString, func(_ *Instance, r []Slot) {
		n, err := r[0].X.(io.StringWriter).WriteString(r[1].Text)
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	}),
}

func bindReader[T, U any](q *querySet, name string, method func(T) U, in func(Slot) T, out func(U) Slot) {
	q.method(name, method, func(_ *Instance, r []Slot) { r[0] = out(method(in(r[0]))) })
}

type NativeQueryFunc func(*Instance, []Slot)

type queryForm uint8

const (
	packageQuery queryForm = iota
	MethodQuery
	StreamQuery
)

// The same declarations describe the runtime ABI and the optional Go type view.
// Method expressions include the receiver in the first parameter slot.
type queryTarget struct {
	Run     *NativeQueryFunc
	Sig     reflect.Type
	Form    queryForm
	Selects bool
}

type querySet struct {
	Names   map[*NativeQueryFunc]string
	Targets map[string]queryTarget
}

var Queries = newQuerySet()

func (q *querySet) add(name string, target queryTarget) {
	// Preserve go/types.Func.FullName for methods and the original
	// unparenthesized io.Reader.Read form for stream bindings.
	if target.Form == MethodQuery {
		t := target.Sig.In(0)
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
	q.Names[target.Run], q.Targets[name] = name, target
}

func (q *querySet) method(name string, expr any, run NativeQueryFunc) {
	q.add(name, queryTarget{Run: &run, Sig: reflect.TypeOf(expr), Form: MethodQuery})
}

func (q *querySet) function(name string, expr any, run NativeQueryFunc) {
	q.add(name, queryTarget{Run: &run, Sig: reflect.TypeOf(expr)})
}

func newQuerySet() querySet {
	q := querySet{make(map[*NativeQueryFunc]string), make(map[string]queryTarget)}
	for name, s := range StreamMethods {
		q.add(s.GoType.String()+"."+name, queryTarget{Run: &s.Run, Sig: s.sig, Form: StreamQuery})
	}
	q.bindReflection()
	q.method("Error", error.Error, func(_ *Instance, r []Slot) { r[0] = Slot{Text: r[0].X.(error).Error()} })
	// String has the same signature on reflect.Type and constant.Value.
	q.method("Kind", constant.Value.Kind, func(_ *Instance, r []Slot) { r[0] = Slot{I: int(r[0].X.(constant.Value).Kind())} })
	q.method("ExactString", constant.Value.ExactString, func(_ *Instance, r []Slot) { r[0] = Slot{Text: r[0].X.(constant.Value).ExactString()} })
	mode := func(v Slot) fs.FileMode { return fs.FileMode(v.I) }
	pack := func(v fs.FileMode) Slot { return vm.Integer(int(v)) }
	bindReader(&q, "String", fs.FileMode.String, mode, vm.Str)
	bindReader(&q, "IsDir", fs.FileMode.IsDir, mode, vm.Boolean)
	bindReader(&q, "IsRegular", fs.FileMode.IsRegular, mode, vm.Boolean)
	bindReader(&q, "Perm", fs.FileMode.Perm, mode, pack)
	bindReader(&q, "Type", fs.FileMode.Type, mode, pack)
	q.function("runtime.ReadMemStats", runtime.ReadMemStats, func(_ *Instance, r []Slot) {
		libcall.ReadMemStats(resolvePointer(nil, r[0].X, r[0].I))
	})
	q.function("go/constant.MakeInt64", constant.MakeInt64, func(_ *Instance, r []Slot) { r[0] = Slot{X: constant.MakeInt64(int64(r[0].I))} })
	q.function("go/constant.Int64Val", constant.Int64Val, func(_ *Instance, r []Slot) {
		v, _ := r[0].X.(constant.Value)
		n, ok := constant.Int64Val(v)
		r[0], r[1] = Slot{I: int(n)}, Slot{B: ok}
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

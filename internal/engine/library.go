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
	"math/bits"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/goplus/ixgo2/internal/engine/storage"
	"github.com/goplus/ixgo2/internal/vm"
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

// Private functions use VM slots, even for types such as time.Time.
// The Go signature supplies the serialized identity and both register
// widths. Calls use invoke directly, with no reflection in the VM.
type LibraryAdapter struct {
	Signature string
	In, Out   int
	Invoke    adapter
}

func libraryFunc[T any](invoke adapter) LibraryAdapter {
	t := reflect.TypeFor[T]()
	return LibraryAdapter{t.String(), t.NumIn(), t.NumOut(), invoke}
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

var LibraryAdapters = map[string]map[string]LibraryAdapter{
	"hash/maphash": hashAdapters,
	"math/rand/v2": randAdapters,
	"time":         clockAdapters,
	"context":      contextAdapters,
	"unique":       uniqueAdapters,
	"weak":         weakAdapters,
	"runtime":      cleanupAdapters,
	"strings": {
		"newReplacer": libraryFunc[func([]string) any](func(r []Slot, d, x, _ Reg) {
			r[d] = Slot{X: strings.NewReplacer(sliceOf[string](r[x].X)...)}
		}),
		"replace": libraryFunc[func(any, string) string](func(r []Slot, d, x, y Reg) {
			r[d] = Slot{Text: r[x].X.(*strings.Replacer).Replace(r[y].Text)}
		}),
	},
	"fmt": {
		"scriptCause": libraryFunc[func(error) bool](func(r []Slot, d, x, _ Reg) {
			_, ok := r[x].X.(*scriptBox)
			r[d] = Slot{B: ok}
		}),
		"formatCause": libraryFunc[func(error, string) error](func(r []Slot, d, x, y Reg) {
			r[d] = Slot{X: &formattedCause{cause: r[x].X, message: r[y].Text}}
		}),
	},
	"errors": {
		"nativeUnwrap": libraryFunc[func(error) error](func(r []Slot, d, x, _ Reg) {
			err, _ := r[x].X.(error)
			r[d] = Slot{X: errorCause(errors.Unwrap(err))}
		}),
		"nativeChildren": libraryFunc[func(error) []any](func(r []Slot, d, x, _ Reg) {
			var out []any
			if e, ok := r[x].X.(interface{ Unwrap() []error }); ok {
				for _, child := range e.Unwrap() {
					out = append(out, errorCause(child))
				}
			}
			r[d] = Slot{X: out}
		}),
		"nativeIs": libraryFunc[func(error, error) bool](func(r []Slot, d, x, y Reg) {
			e, ok := r[x].X.(interface{ Is(error) bool })
			target, _ := r[y].X.(error)
			r[d] = Slot{B: ok && target != nil && e.Is(target)}
		}),
	},
	"embed": {"readFile": libraryFunc[func(any, string) ([]byte, error)](readEmbeddedFile)},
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

func readEmbeddedFile(r []Slot, d, x, y Reg) {
	tree, _ := r[x].X.(*storage.EmbeddedFS)
	data, err := tree.ReadFile(r[y].Text)
	if err != nil {
		r[d], r[d+1] = Slot{}, Slot{X: err}
		return
	}
	r[d], r[d+1] = Slot{X: data}, Slot{}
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

func timeSlot(t time.Time) Slot {
	if t.IsZero() {
		return Slot{X: Fields{{}}}
	}
	return Slot{X: Fields{{X: t}}}
}

func slotTime(data Slot) time.Time {
	t, _ := data.X.(Fields)[0].X.(time.Time)
	return t
}

var clockAdapters = map[string]LibraryAdapter{
	"now": libraryFunc[func() time.Time](func(r []Slot, d, _, _ Reg) { r[d] = timeSlot(time.Now()) }),
	// No registry or helper goroutine retains timers after a call is
	// canceled. The Go runtime can reclaim unreachable channel timers.
	"timer": libraryFunc[func(time.Duration) (<-chan time.Time, any)](func(r []Slot, d, x, _ Reg) {
		t := time.NewTimer(time.Duration(r[x].I))
		r[d], r[d+1] = Slot{X: t.C}, Slot{X: t}
	}),
	"stop": libraryFunc[func(any) bool](func(r []Slot, d, x, _ Reg) {
		r[d] = Slot{B: r[x].X.(*time.Timer).Stop()}
	}),
	"add":      libraryFunc[func(time.Time, time.Duration) time.Time](func(r []Slot, d, x, y Reg) { r[d] = timeSlot(slotTime(r[x]).Add(time.Duration(r[y].I))) }),
	"sub":      libraryFunc[func(time.Time, time.Time) time.Duration](func(r []Slot, d, x, y Reg) { r[d] = Slot{I: int(slotTime(r[x]).Sub(slotTime(r[y])))} }),
	"unixNano": libraryFunc[func(time.Time) int64](func(r []Slot, d, x, _ Reg) { r[d] = Slot{I: int(slotTime(r[x]).UnixNano())} }),
	"fromUnix": libraryFunc[func(int64, int64) time.Time](func(r []Slot, d, x, y Reg) { r[d] = timeSlot(time.Unix(int64(r[x].I), int64(r[y].I))) }),
	"toUnix":   libraryFunc[func(time.Time) int64](func(r []Slot, d, x, _ Reg) { r[d] = Slot{I: int(slotTime(r[x]).Unix())} }),
	"utc":      libraryFunc[func(time.Time) time.Time](func(r []Slot, d, x, _ Reg) { r[d] = timeSlot(slotTime(r[x]).UTC()) }),
	"parseDuration": libraryFunc[func(string) (time.Duration, error)](func(r []Slot, d, x, _ Reg) {
		v, err := time.ParseDuration(r[x].Text)
		r[d], r[d+1] = Slot{I: int(v)}, Slot{X: err}
	}),
	"showDuration": libraryFunc[func(time.Duration) string](func(r []Slot, d, x, _ Reg) {
		r[d] = Slot{Text: time.Duration(r[x].I).String()}
	}),
	"parse": libraryFunc[func(string, string) (time.Time, error)](func(r []Slot, d, x, y Reg) {
		t, e := time.Parse(r[x].Text, r[y].Text)
		r[d], r[d+1] = timeSlot(t), Slot{X: e}
	}),
	"format": libraryFunc[func(time.Time, string) string](func(r []Slot, d, x, y Reg) { r[d] = Slot{Text: slotTime(r[x]).Format(r[y].Text)} }),
	"show":   libraryFunc[func(time.Time) string](func(r []Slot, d, x, _ Reg) { r[d] = Slot{Text: slotTime(r[x]).String()} }),
	"date": libraryFunc[func(time.Time) (int, int, int)](func(r []Slot, d, x, _ Reg) {
		year, month, day := slotTime(r[x]).Date()
		r[d], r[d+1], r[d+2] = Slot{I: year}, Slot{I: int(month)}, Slot{I: day}
	}),
}

// A timer carries a native time.Time until a receive commits. Ordinary
// script-only channels carry private slots and require no conversion.
func assignReceive(r []Slot, in Instruction, value reflect.Value, ok bool) {
	x := value.Interface()
	if Kind(in.B) == ReferenceKind {
		switch v := x.(type) {
		case struct{}:
			r[in.D] = Slot{X: Fields{}}
		case time.Time:
			r[in.D] = timeSlot(v)
		case Slot:
			r[in.D] = v
		default:
			panic("unsupported native signal channel")
		}
	} else {
		r[in.D], _ = assertValue(x, Kind(in.B))
	}
	if in.Op == OpChanRecvOK {
		r[in.D+1].B = ok
	}
}

// No script frames, closures, or user values are reachable from the
// native deadline timer. CancelFunc releases the timer immediately.
type contextState struct {
	context.Context
	cancel context.CancelFunc
}

func contextSlot(ctx context.Context, cancel context.CancelFunc) Slot {
	return Slot{X: &contextState{ctx, cancel}}
}

func slotContext(s Slot) *contextState { return s.X.(*contextState) }

var contextAdapters = map[string]LibraryAdapter{
	"root": libraryFunc[func(bool) any](func(r []Slot, d, x, _ Reg) {
		base := context.Background()
		if r[x].B {
			base = context.TODO()
		}
		r[d] = contextSlot(base, nil)
	}),
	"derive": libraryFunc[func(any) any](func(r []Slot, d, x, _ Reg) {
		r[d] = contextSlot(context.WithCancel(slotContext(r[x]).Context))
	}),
	"until": libraryFunc[func(any, time.Time) any](func(r []Slot, d, x, y Reg) {
		r[d] = contextSlot(context.WithDeadline(slotContext(r[x]).Context, slotTime(r[y])))
	}),
	"done": libraryFunc[func(any) <-chan struct{}](func(r []Slot, d, x, _ Reg) {
		ch := slotContext(r[x]).Done()
		r[d] = Slot{}
		if ch != nil {
			r[d].X = ch
		}
	}),
	"reason": libraryFunc[func(any) error](func(r []Slot, d, x, _ Reg) { r[d] = Slot{X: slotContext(r[x]).Err()} }),
	"deadline": libraryFunc[func(any) (time.Time, bool)](func(r []Slot, d, x, _ Reg) {
		t, ok := slotContext(r[x]).Deadline()
		r[d], r[d+1] = timeSlot(t), Slot{B: ok}
	}),
	"cancel": libraryFunc[func(any)](func(r []Slot, _, x, _ Reg) { slotContext(r[x]).cancel() }),
}

// Lemire's multiply-high reduction. Reject the short interval of low
// products so every accepted value in [0, n) has the same probability.
func reduceDraw(x, n uint64) (uint64, bool) {
	if n&(n-1) == 0 {
		return x & (n - 1), true
	}
	hi, lo := bits.Mul64(x, n)
	return hi, lo >= n || lo >= -n%n
}

// Keep state by value so copied PCGs evolve independently. The zero
// generator must compare equal to a default-initialized script value.
func pcgState(p rand.PCG) Slot {
	if p == (rand.PCG{}) {
		return Slot{}
	}
	return Slot{X: p}
}

var randAdapters = map[string]LibraryAdapter{
	"random": libraryFunc[func() uint64](func(r []Slot, d, _, _ Reg) { r[d] = Slot{I: int(rand.Uint64())} }),
	"reduce": libraryFunc[func(uint64, uint64) (uint64, bool)](func(r []Slot, d, x, y Reg) {
		v, ok := reduceDraw(uint64(r[x].I), uint64(r[y].I))
		r[d], r[d+1] = Slot{I: int(v)}, Slot{B: ok}
	}),
	"pcg": libraryFunc[func(uint64, uint64) any](func(r []Slot, d, x, y Reg) {
		r[d] = pcgState(*rand.NewPCG(uint64(r[x].I), uint64(r[y].I)))
	}),
	"step": libraryFunc[func(any) (any, uint64)](func(r []Slot, d, x, _ Reg) {
		p, _ := r[x].X.(rand.PCG)
		n := p.Uint64()
		r[d], r[d+1] = pcgState(p), Slot{I: int(n)}
	}),
}

// Use the target toolchain's complete public layout, including the GC
// history and size classes. Keep script pointers out of the native call.
func readMemStats(_ *Instance, r []Slot) {
	addr := resolvePointer(nil, r[0].X, r[0].I)
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	storage.Store(addr, Slot{X: memoryRecord(reflect.ValueOf(&stats).Elem())})
}

// Values are copied into the same record and array storage as literals.
// A previously obtained slice of a history array must observe the update.
func memoryRecord(v reflect.Value) Fields {
	out := make(Fields, v.NumField())
	for i := range out {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.Uint64, reflect.Uint32:
			out[i].I = int(f.Uint())
		case reflect.Bool:
			out[i].B = f.Bool()
		case reflect.Float64:
			out[i].F = f.Float()
		case reflect.Array:
			if f.Type().Elem().Kind() == reflect.Uint64 {
				out[i].X = f.Slice(0, f.Len()).Interface()
				continue
			}
			list := make([]Slot, f.Len())
			for j := range list {
				list[j].X = memoryRecord(f.Index(j))
			}
			out[i].X = list
		default:
			panic("unsupported runtime.MemStats field: " + f.Type().String())
		}
	}
	return out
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
	q.function("runtime.ReadMemStats", runtime.ReadMemStats, readMemStats)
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

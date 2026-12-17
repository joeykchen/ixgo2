// Package runtime exposes the current script stack, independent of the host.
package runtime

// Private VM primitives. PCs refer only to code in this program.
var capture func(int, []uintptr) int
var lookup func(uintptr) (string, string, int, uintptr, int)

var registerFinalizer func(any, any)

// SetFinalizer accepts exact one-argument functions on VM-owned pointers.
func SetFinalizer[T any](p *T, fn func(*T)) { registerFinalizer(p, fn) }

func Callers(skip int, pc []uintptr) int { return capture(skip, pc) }

func Caller(skip int) (pc uintptr, file string, line int, ok bool) {
	buf := make([]uintptr, 1)
	if skip >= 0 && capture(skip+1, buf) > 0 {
		pc = buf[0]
		_, file, line, _, _ = lookup(pc)
		ok = true
	}
	return
}

type Func struct {
	name  string
	entry uintptr
}

func FuncForPC(pc uintptr) *Func {
	name, _, _, entry, _ := lookup(pc)
	if entry == 0 {
		return nil
	}
	return &Func{name, entry}
}

func (f *Func) Name() string {
	if f == nil {
		return ""
	}
	return f.name
}

func (f *Func) Entry() uintptr { return f.entry }

func (f *Func) FileLine(pc uintptr) (string, int) {
	_, file, line, entry, _ := lookup(pc)
	if entry != f.entry {
		return "", 0
	}
	return file, line
}

type Frame struct {
	PC        uintptr
	Func      *Func
	Function  string
	File      string
	Line      int
	StartLine int
	Entry     uintptr
}

type Frames struct{ pcs []uintptr }

func CallersFrames(pcs []uintptr) *Frames { return &Frames{pcs} }

func (fs *Frames) Next() (Frame, bool) {
	for len(fs.pcs) > 0 {
		pc := fs.pcs[0]
		fs.pcs = fs.pcs[1:]
		name, file, line, entry, start := lookup(pc)
		if entry != 0 {
			f := Frame{pc, &Func{name, entry}, name, file, line, start, entry}
			return f, len(fs.pcs) > 0 && fs.pcs[0] != 0
		}
	}
	return Frame{}, false
}

// A call is a use of its argument for the VM lifetime analysis.
func KeepAlive(x any) {}

// Cleanup is a copyable handle. Stopping any copy cancels the registration.
type Cleanup struct{ handle any }

var registerCleanup func(any, func()) any
var stopCleanup func(any)

func AddCleanup[T, S any](p *T, cleanup func(S), arg S) Cleanup {
	if p == nil {
		panic("runtime.AddCleanup: ptr is nil")
	}
	if any(p) == any(arg) {
		panic("runtime.AddCleanup: ptr is equal to arg, cleanup will never run")
	}
	return Cleanup{handle: registerCleanup(any(p), func() { cleanup(arg) })}
}

func (c Cleanup) Stop() {
	if c.handle != nil {
		stopCleanup(c.handle)
	}
}

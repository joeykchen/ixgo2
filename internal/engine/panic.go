package engine

import (
	"fmt"
	"go/token"
	"iter"
	"reflect"
	"runtime"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Faults raised by script operations must satisfy runtime.Error after recover.
type runtimeFault string

func (e runtimeFault) Error() string { return string(e) }

func (runtimeFault) RuntimeError() {}

// PanicError is an unrecovered script panic. Value is the active payload,
// even when a deferred call panicked while handling an earlier failure.
type PanicError struct {
	Position token.Position
	Function string
	Value    any
	Previous *PanicError
	frames   *[]DebugInfo
}

// Frames visits unwound frames from the failing instruction outward.
// Frames are recorded when SetUnhandledPanic is installed or the failing
// instruction has no source position. Snapshots do not retain live registers.
func (e *PanicError) Frames() iter.Seq[DebugInfo] {
	var frames []DebugInfo
	if e.frames != nil {
		frames = *e.frames
	}
	return slices.Values(frames)
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("%s in %s: %s", e.Position, e.Function, e.Message())
}

// Message formats the active panic payload without its source location.
func (e *PanicError) Message() string { return panicMessage(e.Value) }

func panicMessage(v any) string {
	box, ok := v.(*scriptBox)
	if !ok {
		if nilHostPointer(v) {
			return fmt.Sprintf("(%T) 0x0", v)
		}
		return fmt.Sprint(v)
	}
	if !box.initialized() {
		return "<nil>"
	}
	name, k := box.typ.Name, box.typ.Kind
	switch {
	case k == Text:
		return fmt.Sprintf("%s(%q)", name, box.value.Text())
	case k.IsScalar():
		return fmt.Sprintf("%s(%v)", name, Value{box.value, k}.Interface())
	case k.IsAddress() && box.value.X == nil && box.value.I == 0:
		return "(" + name + ") 0x0"
	}
	// Never expose the instance or its private storage in diagnostics.
	return "(" + name + ")"
}

// Preserve the explicit nil argument across the Go runtime's panic boundary.
// A host error reports the original value. A recovering defer still needs a
// non-nil payload to distinguish panic(nil) from normal return.
func nonNilPanic(v any) any {
	if v == nil {
		return new(runtime.PanicNilError)
	}
	return v
}

type rawFrame struct {
	fn *Function
	pc int
}

// Propagate one frame at a time. A deferred function can recover a panic
// without discarding the continuation of the caller above its owner.
type scriptPanic struct {
	value            any
	origin           rawFrame
	rawFrames        []rawFrame // nil when the unwound frames are not requested
	previous, oldest *scriptPanic
	explicit         bool
	history          *trace.History
	propagate        any
	resume           int
}

// Only an escaping panic needs a detached diagnostic, including any
// earlier panics superseded by deferred calls. No pooled state escapes.
func (p *scriptPanic) materialize() *PanicError {
	var result *PanicError
	link := &result
	for ; p != nil; p = p.previous {
		err := &PanicError{Value: p.value}
		if len(p.rawFrames) > 0 {
			infos := make([]DebugInfo, len(p.rawFrames))
			for i, rf := range p.rawFrames {
				infos[i] = rf.fn.debugInfo(rf.pc)
			}
			err.frames = &infos
			if p.rawFrames[0] == p.origin {
				err.Position, err.Function = infos[0].Position, infos[0].Function
			}
		}
		if fn := p.origin.fn; fn != nil && err.Function == "" {
			err.Position = fn.Module.code.Files.Position(fn.sourcePos(p.origin.pc))
			err.Function = fn.Name
		}
		*link = err
		link = &err.Previous
	}
	return result
}

// Cache only a completed panic. A suspended coroutine or an earlier
// panic in a chain can still own a live one across calls to this Func.
func (f *Func) allocPanic(value any, origin rawFrame) *scriptPanic {
	p := f.state.freePanic
	if p == nil {
		p = &scriptPanic{}
	}
	f.state.freePanic = nil
	p.value, p.oldest, p.origin = value, p, origin
	// Synthetic adapters can lack a location before the host has a
	// chance to install an observer. Preserve their callers as well.
	if origin.fn == nil || f.state.Instance.onUnhandled == nil && origin.fn.sourcePos(origin.pc).IsValid() {
		p.rawFrames = nil
	} else if p.rawFrames == nil {
		p.rawFrames = make([]rawFrame, 0, 4)
	}
	return p
}

func (f *Func) releasePanic(p *scriptPanic) {
	if f.state.freePanic == nil {
		clear(p.rawFrames)
		*p = scriptPanic{rawFrames: p.rawFrames[:0]}
		f.state.freePanic = p
	}
}

type PanicInfo struct {
	DebugInfo
	Value     any
	CommaOK   bool
	Unhandled bool
}

// Message formats the current panic payload without its source location.
func (p *PanicInfo) Message() string { return panicMessage(p.Value) }

func (f *Func) scriptFault(fr *Frame, pc int, v any, inAdapter bool) *scriptPanic {
	fn := fr.Fn
	op := fn.Code[pc].Op
	// resume sets fr.host only after a host yields a request. Entering
	// that script frame can still fail, for example at the stack limit.
	parked := fr.host != nil
	// Attribute synthetic wrappers to the script call that invoked them.
	transparent := len(f.state.Frames) > 1 && (fn.HostWrap || parked && op == OpHostCallback)
	owner := fn
	where := pc
	if transparent {
		j := len(f.state.Frames) - 1
		caller := &f.state.Frames[j-1]
		owner, where = caller.Fn, caller.callPC(fr)
	}
	fault := f.allocPanic(v, rawFrame{owner, where})
	if f.PropagateHostPanics && !parked && (inAdapter || op == vm.Host) {
		fault.propagate = v
	}
	fault.history = f.panicTrace(pc)
	fault.explicit = op == OpPanic
	if f.state.Instance.onPanic == nil || transparent {
		return fault
	}
	switch op {
	case vm.IDiv, vm.IRem, vm.Shl, vm.Shr, opUDiv, opURem, opUShr, OpInterfaceEqual:
		// Arithmetic and comparison faults reach defers without an
		// instruction callback. Report only those that escape recovery.
		return fault
	}
	fault.value = f.observePanic(PanicInfo{DebugInfo: owner.debugInfo(where), Value: v})
	// Compare interface identity, not values. The original payload may
	// be a slice or map and a replacement can have identical contents.
	fault.explicit = fault.explicit && reflect.ValueOf(v) == reflect.ValueOf(fault.value)
	return fault
}

func (f *Func) observePanic(info PanicInfo) any {
	defer f.observerFailed()
	v := info.Value
	allow := !info.CommaOK && !info.Unhandled
	f.state.Instance.onPanic(&info)
	if allow && info.Value != nil {
		return info.Value
	}
	return v
}

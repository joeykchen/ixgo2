package engine

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type SourcePackage map[string]string

type SourceFingerprint string

// Fingerprint hashes file names and contents in lexical order.
func (files SourcePackage) Fingerprint() SourceFingerprint {
	return SourceFingerprint(hostabi.Fingerprint(files))
}

type scopeDefaults = hostabi.ScopeDefaults[SourcePackage, SourceFingerprint, DirectMethod]

type ScopedExit struct {
	Scope, Exit string
	Code        int
	Invoke      func(func())
	Method      DirectMethod
	Host        any
	// Valid must be a pure test of the non-nil handle passed to Host.
	Valid         func(any) bool
	Unconditional bool
	defaults      *scopeDefaults
	digest        string
}

func DefaultScopedExits(bindings Bindings, dependencies []string, rules ...ScopedExit) []ScopedExit {
	bindings, err := hostabi.NormalizeMethods[DirectMethod](bindings)
	if err != nil {
		// Linking reports duplicate method registrations.
		return nil
	}
	d := new(scopeDefaults)
	d.Init(bindings, dependencies)
	out := make([]ScopedExit, 0, len(rules))
	for _, s := range rules {
		path, id := d.Capture(bindings, s.Scope)
		s.Invoke, _ = bindings[s.Scope].(func(func()))
		if s.Invoke == nil && (bindings[s.Scope] != nil || id == "") {
			continue
		}
		s.defaults = d
		s.Exit = hostabi.MethodName(s.Exit)
		d.Capture(bindings, s.Exit)
		s.Host = bindings[s.Exit]
		if _, runtime := bindings[path].(SourceFingerprint); runtime && s.Host == nil {
			continue
		}
		if method, ok := s.Host.(DirectMethod); ok {
			s.Method, s.Host = method, nil
		}
		out = append(out, s)
	}
	return out
}

// Entry addresses alone cannot distinguish closures with different captures.
func sameScopeBinding(want, got any) bool {
	if a, ok := want.(HostSpec); ok {
		b, ok := got.(HostSpec)
		return ok && a.Async == b.Async && a.Effect == b.Effect && reflect.ValueOf(a.GoFunc) == reflect.ValueOf(b.GoFunc) &&
			reflect.ValueOf(a.Invoke) == reflect.ValueOf(b.Invoke)
	}
	v := reflect.ValueOf(want)
	return v.Kind() == reflect.Func && v == reflect.ValueOf(got)
}

func ScopedBindings(opt LoadOptions, explicit Bindings, matchesImage func(string) bool) (Bindings, map[string][]ScopedExit, error) {
	// Resolve aliases before deciding whether an explicit override disables a scope.
	explicit, err := hostabi.NormalizeMethods[DirectMethod](explicit)
	if err != nil || len(opt.ScopedExits) == 0 {
		return explicit, nil, err
	}
	var hosts Bindings
	checked := make(map[*scopeDefaults]bool)
	// Validate all rules, even when an override disables the first one.
	names := make(hostabi.ScopeNames)
	active := make(map[string][]ScopedExit)
	for _, s := range opt.ScopedExits {
		exit := s.Host
		if s.Method != nil && s.Host == nil && s.Valid == nil {
			s.Exit = hostabi.MethodName(s.Exit)
			exit = s.Method
		} else {
			h, _ := s.Host.(HostSpec)
			if _, ok := h.GoFunc.(func(any, int)); !ok || s.Method != nil || h.Invoke == nil || h.Async {
				return nil, nil, fmt.Errorf("invalid scoped exit binding %q", s.Exit)
			}
		}
		if err := names.Add(s.Scope, s.Exit, s.Invoke); err != nil {
			return nil, nil, err
		}
		scope, hasScope := explicit[s.Scope]
		bound, hasExit := explicit[s.Exit]
		if d := s.defaults; d != nil {
			if s.Invoke == nil && hasScope || s.Invoke != nil && !sameScopeBinding(s.Invoke, scope) {
				continue
			}
			if _, ok := checked[d]; !ok {
				checked[d] = d.Matches(explicit, opt.patches, matchesImage != nil, sameScopeBinding)
			}
			if !checked[d] || !sameScopeBinding(exit, bound) {
				continue
			}
			if s.Invoke == nil {
				s.digest = d.Digest(s.Scope, s.Exit, s.Code, s.Method != nil, s.Valid != nil, s.Unconditional)
				if matchesImage != nil && !matchesImage(s.digest) {
					continue
				}
			}
		} else {
			if hosts == nil {
				hosts = make(Bindings, len(explicit)+2*len(opt.ScopedExits))
			}
			hosts[s.Exit] = exit
			if s.Invoke != nil {
				hosts[s.Scope] = s.Invoke
			}
			if hasScope || hasExit {
				continue
			}
		}
		active[s.Scope] = append(active[s.Scope], s)
	}
	if hosts == nil {
		return explicit, active, nil
	}
	maps.Copy(hosts, explicit)
	return hosts, active, nil
}

func (scope *Function) scopeRules(active map[string][]ScopedExit) []ScopedExit {
	if len(scope.Params) != 1 || scope.Params[0] != Callable || len(scope.Results) != 0 || len(scope.Captures) != 0 {
		return nil
	}
	name := scope.Qualified
	isHost := len(scope.Code) > 0 && scope.Code[0].Op == OpHostCallback
	if isHost {
		v := scope.literalSlot(scope.Code[0].D)
		if v == nil {
			return nil
		}
		host, _ := v.X.(*CallbackHost)
		if host == nil || host.Method != nil || host.async {
			return nil
		}
		name = host.Origin.Name
	}
	specs := active[name]
	if len(specs) == 0 || (specs[0].Invoke != nil) != isHost {
		return nil
	}
	return specs
}

// Plans are local to this link. Neither a closure's entry address nor
// serialized code identifies the host binding that will run it.
func (p *Program) planScopes(active map[string][]ScopedExit) {
	if len(active) == 0 || p.code.Tracker != nil {
		return
	}
	callbacks := make([]*Function, 0, 16)
	for _, scope := range p.code.Funcs {
		specs := scope.scopeRules(active)
		if len(specs) == 0 {
			continue
		}
		// Collect candidates once, only when a scope is actually linked.
		if len(callbacks) == 0 {
			for _, cb := range p.code.Funcs {
				if len(cb.Captures) != 0 && len(cb.Params) == 0 && len(cb.Results) == 0 {
					callbacks = append(callbacks, cb)
				}
			}
			if len(callbacks) == 0 {
				return
			}
		}
		scopeCalls := scope.scopeCalls()
		var exits map[*Function]exitPlan
		for _, cb := range callbacks {
			for _, spec := range specs {
				exit, ok := spec.plan(cb)
				if !ok {
					continue
				}
				if scopeCalls != nil {
					exit.skipped = append(exit.skipped, scopeCalls...)
				} else {
					exit.skipped = nil
				}
				if exits == nil {
					exits = make(map[*Function]exitPlan)
				}
				exits[cb] = exit
				if spec.digest != "" && !slices.Contains(p.code.scopeDigests, spec.digest) {
					p.code.scopeDigests = append(p.code.scopeDigests, spec.digest)
				}
				break
			}
		}
		if exits != nil {
			scope.scopeExits = exits
		}
	}
}

// A filtered function hook may still observe the scope's deferred handler.
// Accept only a call to the original parameter and statically known leaf
// defers. For more complex scopes any function hook disables elision.
func (fn *Function) scopeCalls() []*Function {
	if fn.BodyEnd == 0 {
		return nil
	}
	calls := []*Function{fn}
	body := fn.Code[:fn.BodyEnd]
	for pc := 0; pc < len(body); pc++ {
		in := body[pc]
		var handler *Function
		switch in.Op {
		case OpNilRef, vm.True, vm.False, OpDrain, OpReturn, vm.Zero, OpBox, OpWriteCell, OpReadCell:
			continue
		case OpIndirect:
			if in.A != 0 {
				return nil
			}
			continue
		case OpDefer:
			handler = fn.Module.code.Funcs[in.A]
		case OpClosure:
			// A deferred literal capturing a local is built at runtime. Only
			// pair it with an immediate defer of that exact closure.
			pc++
			if pc == len(body) || body[pc].Op != OpDeferIndirect || body[pc].A != in.D {
				return nil
			}
			handler = fn.Module.code.Funcs[in.A]
		case OpDeferIndirect:
			if lit := fn.literalSlot(in.A); lit != nil {
				if cl, _ := lit.X.(*Closure); cl != nil {
					handler = cl.Fn
				}
			}
		default:
			return nil
		}
		if handler == nil {
			return nil
		}
		for _, op := range handler.Code {
			switch op.Op {
			case OpRecover, OpPanic, OpInterfaceEqual, OpNilRef, OpReturn, OpUnwind, OpReadCell, OpWriteCell:
			default:
				if op.Op >= vm.Extension {
					return nil
				}
			}
		}
		calls = append(calls, handler)
	}
	return calls
}

func (p *exitPlan) unobserved(f *Func) bool {
	return len(p.skipped) != 0 && f.unobserved(p.skipped...)
}

// A wrapper may box its parameters and pass a single closure to the scope.
// Test the original receiver at the caller before allocating any of these.
func (fn *Function) scopedGuard() *returnGuard {
	body := fn.Code[:fn.BodyEnd]
	if len(body) > 0 && body[len(body)-1].Op == OpReturn {
		body = body[:len(body)-1]
	}
	for len(body) > 0 && body[0].Op == OpBox {
		if body[0].D != body[0].A || int(body[0].A) >= len(fn.Params) {
			return nil
		}
		body = body[1:]
	}
	if len(body) < 2 || body[0].Op != OpClosure {
		return nil
	}
	cb, arg := fn.Module.code.Funcs[body[0].A], body[0].D
	body = body[1:]
	for len(body) > 0 && body[0].Op == vm.Move && body[0].A == arg {
		arg = body[0].D
		body = body[1:]
	}
	if len(body) != 1 || body[0].Op != OpCall || body[0].B != arg {
		return nil
	}
	scope := fn.Module.code.Funcs[body[0].A]
	plan, ok := scope.scopeExits[cb]
	if !ok || cb.Captures[plan.capture].Src != 0 {
		return nil
	}
	// A proven no-op consumes just the call already charged by the VM.
	// Charging an unused body here would intermittently allocate closures
	// when a polling quantum ends in the middle of that body.
	return &returnGuard{scope: &plan, callBounds: callBounds{
		frames: 2 + plan.frames, size: fn.Size + scope.Size + plan.slots,
	}}
}

type exitPlan struct {
	skipped                []*Function
	capture, frames, slots int
	path                   []Reg // one-based field indices from the captured pointer to a handle
	handle                 bool
	valid                  func(any) bool
}

func (p *exitPlan) matches(arg *Slot) bool {
	if !p.handle {
		ptr, _ := arg.X.(*Slot)
		return ptr != nil
	}
	if len(p.path) != 0 {
		arg = storage.ScriptCell(arg, 0)
		if arg == nil {
			return false
		}
		for _, field := range p.path {
			rec, ok := arg.X.(Fields)
			if !ok || field == 0 || int(field) > len(rec) {
				return false
			}
			arg = &rec[field-1]
		}
	}
	if arg.Kind == storage.ViewKind || arg.X == nil {
		return false
	}
	return p.valid == nil || p.valid(hostAny(arg))
}

// A direct caller can skip the scope before pushing it. A host callback
// entered indirectly uses the same plan with the scope already on the stack.
// All plans belong to the linked function, never to a shared host adapter.
func (scope *Function) canSkipScope(f *Func, arg *Slot, depth, base int) bool {
	cl, _ := arg.X.(*Closure)
	if cl == nil {
		return false
	}
	plan, ok := scope.scopeExits[cl.Fn]
	return ok && depth+plan.frames <= MaxCallFrames && base+plan.slots <= MaxSlots &&
		(f.canElideCalls() || plan.unobserved(f)) && plan.matches(cl.cells[plan.capture])
}

// Trace captured arguments through straight-line forwarding calls. All
// dereferences must use one capture and the only allowed getter must supply
// the actual exit handle. Other operations can panic or have side effects.
func (s ScopedExit) plan(fn *Function) (exitPlan, bool) {
	const (
		code   = -1
		method = -2
		handle = -3
	)
	// Positive origins are one-based capture indices. Zero is unknown.
	type origin struct {
		id   int
		path []Reg
	}
	var plan exitPlan
	var projected int
	regs := map[Reg]origin{}
	for plan.frames < 8 {
		if len(fn.Results) != 0 || fn.RangeCell != 0 {
			return exitPlan{}, false
		}
		plan.frames++
		plan.skipped = append(plan.skipped, fn)
		plan.slots += fn.Size
		for _, l := range fn.Literals {
			if l.Val.Kind == vm.IntKind && l.Val.I == s.Code {
				regs[l.Index] = origin{id: code}
			}
			if m, ok := l.Val.X.(*BoundMethod); ok && s.Method != nil && m.Name == s.Exit && m.Pointer &&
				m.Result == Void && len(m.Params) == 1 && m.Params[0] == Integer {
				regs[l.Index] = origin{id: method}
			}
		}
		body := fn.Code[:fn.BodyEnd]
		// A host replacing a bodyless declaration has a synthetic wrapper.
		if len(body) == 0 && len(fn.Code) >= 2 && fn.Code[0].Op == vm.Host && fn.Code[1].Op == OpReturn {
			body = fn.Code[:1]
		}
		var next *Function
		for pc, in := range body {
			last := s.Unconditional || pc+1 == len(body) || pc+2 == len(body) && body[pc+1].Op == OpReturn
			switch in.Op {
			case OpReadCell:
				var capture int
				for j, c := range fn.Captures {
					if c.Dst == in.A {
						capture = j + 1
						break
					}
				}
				if capture == 0 {
					return exitPlan{}, false
				}
				regs[in.D] = origin{id: capture}
			case vm.Move, vm.CopyInt, vm.CopyBool, vm.CopyFloat:
				regs[in.D] = regs[in.A]
			case OpFieldAddr:
				base := regs[in.A]
				if base.id <= 0 || projected != 0 && base.id != projected {
					return exitPlan{}, false
				}
				projected = base.id
				base.path = append(slices.Clone(base.path), in.B)
				regs[in.D] = base
			case OpCall:
				callee := fn.Module.code.Funcs[in.A]
				if len(callee.Results) != 0 {
					base := regs[in.B]
					if s.Host == nil || plan.path != nil || base.id <= 0 || projected != 0 && projected != base.id {
						return exitPlan{}, false
					}
					path := callee.guardedHandle()
					if path == nil {
						return exitPlan{}, false
					}
					projected = base.id
					plan.path = append(slices.Clone(base.path), path...)
					plan.skipped = append(plan.skipped, callee)
					plan.slots += callee.Size
					plan.frames++
					regs[in.D] = origin{id: handle}
					continue
				}
				if !last || len(callee.Captures) != 0 {
					return exitPlan{}, false
				}
				args := make(map[Reg]origin, len(callee.Params))
				for j := range callee.Params {
					args[Reg(j)] = regs[in.B+Reg(j)]
				}
				next, regs = callee, args
			case OpDirectCall:
				base := regs[in.B].id
				plan.capture = base - 1
				return plan, last && regs[in.A].id == method && regs[in.B+1].id == code &&
					base > 0 && (projected == 0 || base == projected)
			case vm.Host:
				call := fn.CallPlans[in.A]
				if !last || s.Host == nil || call.Origin.Name != s.Exit || call.In != 2 || call.Out != 0 || regs[call.Y].id != code {
					return exitPlan{}, false
				}
				base := regs[call.X].id
				if plan.path != nil {
					if base != handle {
						return exitPlan{}, false
					}
					base = projected
				} else if projected != 0 {
					return exitPlan{}, false
				}
				plan.capture, plan.handle, plan.valid = base-1, true, s.Valid
				return plan, base > 0
			default:
				return exitPlan{}, false
			}
			if next != nil {
				break
			}
		}
		if next == nil {
			return exitPlan{}, false
		}
		fn = next
	}
	return exitPlan{}, false
}

// Follow only the non-nil path of a pointer getter. Initialization may be
// skipped only if the tested field is the exact handle returned to the host.
func (fn *Function) guardedHandle() []Reg {
	if len(fn.Params) != 1 || fn.Params[0] != PointerKind || len(fn.Results) != 1 ||
		fn.Results[0] != AnyKind || len(fn.Captures) != 0 || fn.RangeCell != 0 {
		return nil
	}
	code := fn.Code[:fn.BodyEnd]
	pc := 0
	// Optional early return for a nil receiver.
	if len(code) > 2 && code[0].Op == OpPointerEqual && code[0].A == 0 && fn.nilLiteral(code[0].B) &&
		code[1].Op == vm.False && code[1].A == code[0].D {
		pc = int(code[1].D)
	}
	path, value, pc := plan.FieldPath(code, pc)
	if len(path) == 0 || pc >= len(code) {
		return nil
	}
	if test := code[pc]; test.Op == OpNilRef && test.A == value ||
		test.Op == OpInterfaceEqual && (test.A == value && fn.nilLiteral(test.B) || test.B == value && fn.nilLiteral(test.A)) {
		if pc+1 >= len(code) {
			return nil
		}
		branch := code[pc+1]
		if branch.Op != vm.False || branch.A != test.D || int(branch.D) <= pc+1 {
			return nil
		}
		again, dst, next := plan.FieldPath(code, int(branch.D))
		if !slices.Equal(path, again) {
			return nil
		}
		value, pc = dst, next
	}
	if pc >= len(code) || code[pc].Op != OpReturn || code[pc].D != value {
		return nil
	}
	return path
}

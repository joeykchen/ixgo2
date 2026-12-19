package engine

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/goplus/ixgo2/internal/engine/storage"
	hostabi "github.com/goplus/ixgo2/internal/host"
	"github.com/goplus/ixgo2/internal/vm"
)

type SourcePackage map[string]string

type SourceFingerprint string

// Fingerprint hashes file names and contents in lexical order. Lengths
// separate adjacent fields, even for empty files or arbitrary source bytes.
func (files SourcePackage) Fingerprint() SourceFingerprint {
	if len(files) == 0 {
		return ""
	}
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(h, "%d:%s%d:", len(name), name, len(files[name]))
		h.Write([]byte(files[name]))
	}
	return SourceFingerprint(fmt.Sprintf("%x", h.Sum(nil)))
}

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

// Keep the snapshot so repeated source compilations only compare strings.
type scopeSource struct {
	files SourcePackage
	id    SourceFingerprint
}

func (s scopeSource) matches(value any, loading bool) bool {
	if id, ok := value.(SourceFingerprint); ok {
		return loading && id == s.id
	}
	src, _ := value.(SourcePackage)
	if s.files != nil {
		return maps.Equal(s.files, src)
	}
	return src.Fingerprint() == s.id
}

type scopeDefaults struct {
	packages map[string]scopeSource
	required Bindings
}

func DefaultScopedExits(bindings Bindings, dependencies []string, rules ...ScopedExit) []ScopedExit {
	bindings, err := hostabi.NormalizeMethods[DirectMethod](bindings)
	if err != nil {
		// Linking reports duplicate method registrations.
		return nil
	}
	d := &scopeDefaults{packages: make(map[string]scopeSource), required: make(Bindings)}
	capture := func(name string) string {
		var path string
		if _, ok := bindings[name].(DirectMethod); ok {
			path, _ = hostabi.SplitMethod(name)
		} else if i := strings.LastIndexByte(name, '.'); i > 0 {
			path = name[:i]
		}
		if _, seen := d.packages[path]; !seen && path != "" {
			files, _ := bindings[path].(SourcePackage)
			id, _ := bindings[path].(SourceFingerprint)
			if files != nil {
				id = files.Fingerprint()
			}
			d.packages[path] = scopeSource{maps.Clone(files), id}
		}
		return path
	}
	for _, name := range dependencies {
		name = hostabi.MethodName(name)
		capture(name)
		d.required[name] = bindings[name]
	}
	out := make([]ScopedExit, 0, len(rules))
	for _, s := range rules {
		path := capture(s.Scope)
		s.Invoke, _ = bindings[s.Scope].(func(func()))
		if s.Invoke == nil && (bindings[s.Scope] != nil || d.packages[path].id == "") {
			continue
		}
		s.defaults = d
		s.Exit = hostabi.MethodName(s.Exit)
		capture(s.Exit)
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
		return ok && a.Effect == b.Effect && reflect.ValueOf(a.GoFunc) == reflect.ValueOf(b.GoFunc) &&
			reflect.ValueOf(a.Invoke) == reflect.ValueOf(b.Invoke)
	}
	v := reflect.ValueOf(want)
	return v.Kind() == reflect.Func && v == reflect.ValueOf(got)
}

func (d *scopeDefaults) matches(b Bindings, patches map[string]SourcePackage, loading bool) bool {
	for path, want := range d.packages {
		if _, patched := patches[path]; patched || !want.matches(b[path], loading) {
			return false
		}
	}
	for name, v := range d.required {
		if !sameScopeBinding(v, b[name]) {
			return false
		}
	}
	return true
}

// The digest identifies an eligible script rule, not an executable plan.
// Function identities are process-local and checked against the current
// host separately. The image cannot grant permission to skip any calls.
func (s ScopedExit) scopeDigest() string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %d %t %t %t", s.Scope, s.Exit, s.Code, s.Method != nil, s.Valid != nil, s.Unconditional)
	for _, path := range slices.Sorted(maps.Keys(s.defaults.packages)) {
		fmt.Fprintf(h, " %q=%q", path, s.defaults.packages[path].id)
	}
	for _, name := range slices.Sorted(maps.Keys(s.defaults.required)) {
		fmt.Fprintf(h, " +%q", name)
	}
	return string(h.Sum(nil))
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
	// Keep scope names separate from exits until all names are checked.
	scopes := make(map[string]func(func()))
	exits := make(map[string]bool)
	active := make(map[string][]ScopedExit)
	for _, s := range opt.ScopedExits {
		exit := s.Host
		if s.Method != nil && s.Host == nil && s.Valid == nil {
			s.Exit = hostabi.MethodName(s.Exit)
			exit = s.Method
		} else {
			h, _ := s.Host.(HostSpec)
			if _, ok := h.GoFunc.(func(any, int)); !ok || s.Method != nil || h.Invoke == nil {
				return nil, nil, fmt.Errorf("invalid scoped exit binding %q", s.Exit)
			}
		}
		_, exitIsScope := scopes[s.Exit]
		if s.Scope == "" || s.Exit == "" || s.Scope == s.Exit || exitIsScope || exits[s.Scope] || exits[s.Exit] {
			return nil, nil, fmt.Errorf("invalid or duplicate scoped exit %q / %q", s.Scope, s.Exit)
		}
		if prev, ok := scopes[s.Scope]; ok && reflect.ValueOf(prev) != reflect.ValueOf(s.Invoke) {
			return nil, nil, fmt.Errorf("conflicting scoped exit invokers for %q", s.Scope)
		}
		scopes[s.Scope] = s.Invoke
		exits[s.Exit] = true
		scope, hasScope := explicit[s.Scope]
		bound, hasExit := explicit[s.Exit]
		if d := s.defaults; d != nil {
			if s.Invoke == nil && hasScope || s.Invoke != nil && !sameScopeBinding(s.Invoke, scope) {
				continue
			}
			if _, ok := checked[d]; !ok {
				checked[d] = d.matches(explicit, opt.patches, matchesImage != nil)
			}
			if !checked[d] || !sameScopeBinding(exit, bound) {
				continue
			}
			if s.Invoke == nil {
				s.digest = s.scopeDigest()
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

// Plans are local to this link. Neither a closure's entry address nor
// serialized code identifies the host binding that will run it.
func (p *Program) planScopes(active map[string][]ScopedExit) {
	if len(active) == 0 || p.code.Tracker != nil || p.code.Tracing || p.code.Finalizers {
		return
	}
	for _, scope := range p.code.Funcs {
		if len(scope.Params) != 1 || scope.Params[0] != Callable || len(scope.Results) != 0 || len(scope.Captures) != 0 {
			continue
		}
		name := scope.Qualified
		isHost := len(scope.Code) > 0 && scope.Code[0].Op == OpHostCallback
		if isHost {
			v := scope.literalSlot(scope.Code[0].D)
			if v == nil {
				continue
			}
			host, _ := v.X.(*CallbackHost)
			if host == nil || host.Method != nil {
				continue
			}
			name = host.Origin.Name
		}
		specs := active[name]
		if len(specs) == 0 || (specs[0].Invoke != nil) != isHost {
			continue
		}
		scopeCalls := scope.scopeCalls()
		exits := make(map[*Function]exitPlan)
		for _, cb := range p.code.Funcs {
			if len(cb.Captures) == 0 || len(cb.Params) != 0 || len(cb.Results) != 0 {
				continue
			}
			for _, spec := range specs {
				if plan, ok := spec.plan(cb); ok {
					if scopeCalls != nil {
						plan.skipped = append(plan.skipped, scopeCalls...)
					} else {
						plan.skipped = nil
					}
					exits[cb] = plan
					if spec.digest != "" && !slices.Contains(p.code.scopeDigests, spec.digest) {
						p.code.scopeDigests = append(p.code.scopeDigests, spec.digest)
					}
					break
				}
			}
		}
		if len(exits) != 0 {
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
	read := func() ([]Reg, Reg) {
		var path []Reg
		var src Reg
		addr := true
		for pc < len(code) {
			in := code[pc]
			if in.A != src {
				break
			}
			switch {
			case addr && in.Op == OpFieldAddr:
				path = append(path, in.B)
			case addr && in.Op == OpReadRef:
				if in.B != 0 {
					path = append(path, in.B)
				}
				addr = false
			case !addr && in.Op == OpGetField:
				path = append(path, in.B+1)
			case in.Op == vm.Move:
			default:
				return path, src
			}
			pc++
			src = in.D
		}
		return path, src
	}
	path, value := read()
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
		pc = int(branch.D)
		again, dst := read()
		if !slices.Equal(path, again) {
			return nil
		}
		value = dst
	}
	if pc >= len(code) || code[pc].Op != OpReturn || code[pc].D != value {
		return nil
	}
	return path
}

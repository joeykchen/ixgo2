package engine

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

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
		return ok && a.Async == b.Async && a.Effect == b.Effect &&
			reflect.ValueOf(a.GoFunc) == reflect.ValueOf(b.GoFunc) &&
			reflect.ValueOf(a.Invoke) == reflect.ValueOf(b.Invoke) &&
			reflect.ValueOf(a.InvokeWithContext) == reflect.ValueOf(b.InvokeWithContext)
	}
	v := reflect.ValueOf(want)
	return v.Kind() == reflect.Func && v == reflect.ValueOf(got)
}

func (s *ScopedExit) binding() (any, error) {
	if s.Method != nil && s.Host == nil && s.Valid == nil {
		s.Exit = hostabi.MethodName(s.Exit)
		return s.Method, nil
	}
	h, _ := s.Host.(HostSpec)
	if _, ok := h.GoFunc.(func(any, int)); !ok || s.Method != nil || h.Invoke == nil || h.Async {
		return nil, fmt.Errorf("invalid scoped exit binding %q", s.Exit)
	}
	return s.Host, nil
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
		exit, err := s.binding()
		if err != nil {
			return nil, nil, err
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
	isHost := scope.callbackWrapper()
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

// Plans are local to this link. Each exit name belongs to exactly one
// scope, which may have more than one linked callback wrapper.
func (p *Program) planScopes(active map[string][]ScopedExit) {
	if len(active) == 0 || p.code.Tracker != nil {
		return
	}
	type target struct {
		scope *Function
		calls []*Function
	}
	targets := make(map[string][]target)
	rules := make(map[string]*ScopedExit)
	for _, scope := range p.code.Funcs {
		specs := scope.scopeRules(active)
		if len(specs) == 0 {
			continue
		}
		name := specs[0].Scope
		targets[name] = append(targets[name], target{scope, scope.scopeCalls()})
		for i := range specs {
			rules[specs[i].Exit] = &specs[i]
		}
	}
	if len(rules) == 0 {
		return
	}
	var path [maxExitFrames + 1]*Function // plus a possible handle getter
	for _, cb := range p.code.Funcs {
		if len(cb.Captures) == 0 || len(cb.Params) != 0 || len(cb.Results) != 0 {
			continue
		}
		exit := exitPlan{capture: -1, skipped: path[:0]}
		s := exit.trace(cb, rules)
		if s == nil {
			continue
		}
		if s.digest != "" && !slices.Contains(p.code.scopeDigests, s.digest) {
			p.code.scopeDigests = append(p.code.scopeDigests, s.digest)
		}
		for _, t := range targets[s.Scope] {
			if t.scope.scopeExits == nil {
				t.scope.scopeExits = make(map[*Function]exitPlan)
			}
			plan := exit
			plan.skipped = nil
			if t.calls != nil {
				plan.skipped = slices.Concat(exit.skipped, t.calls)
			}
			t.scope.scopeExits[cb] = plan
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
		if handler == nil || !handler.leafHandler() {
			return nil
		}
		calls = append(calls, handler)
	}
	return calls
}

func (fn *Function) leafHandler() bool {
	for _, in := range fn.Code {
		switch in.Op {
		case OpRecover, OpPanic, OpInterfaceEqual, OpNilRef, OpReturn, OpUnwind, OpReadCell, OpWriteCell:
		default:
			if in.Op >= vm.Extension {
				return false
			}
		}
	}
	return true
}

package engine

import (
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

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
	arg = attachedHandle(arg, p.path)
	return arg != nil && (p.valid == nil || p.valid(hostAny(arg)))
}

// A direct caller can skip the scope before pushing it. A host callback
// entered indirectly uses the same plan with the scope already on the stack.
// All plans belong to the linked function, never to a shared host adapter.
func (scope *Function) canSkipScope(f *Func, arg *Slot, frames, base int) bool {
	cl, _ := arg.X.(*Closure)
	if cl == nil {
		return false
	}
	plan, ok := scope.scopeExits[cl.Fn]
	return ok && plan.frames <= frames && base+plan.slots <= MaxSlots &&
		(f.canElideCalls() || plan.unobserved(f)) && plan.matches(captureCell(cl.cells[plan.capture]))
}

func (p *exitPlan) unobserved(f *Func) bool {
	return f.canFilterCalls() && !p.observed(f.state.Instance.hooks)
}

func (p *exitPlan) observed(h *funcHooks) bool {
	return len(p.skipped) == 0 || slices.ContainsFunc(p.skipped, h.watches)
}

// Positive origins are one-based capture indices. Zero is unknown or a
// literal. Preserve the literal until we know which exit the call targets.
const exitHandleOrigin = -1
const maxExitFrames = 8

type exitOrigin struct {
	id      int
	path    []Reg
	literal *Slot
}

type exitRegisters map[Reg]exitOrigin

// The argument window always moves toward register zero, so it can be
// shifted in place. Drop caller values before loading the next frame.
func (r exitRegisters) forward(base Reg, count int) {
	for j := range count {
		r[Reg(j)] = r[base+Reg(j)]
	}
	for index := range r {
		if int(index) >= count {
			delete(r, index)
		}
	}
}

func (o exitOrigin) method() string {
	if o.literal != nil {
		if m, _ := o.literal.X.(*BoundMethod); m != nil && m.Pointer && m.Result == Void &&
			len(m.Params) == 1 && m.Params[0] == Integer {
			return m.Name
		}
	}
	return ""
}

// Wrappers may end in an implicit or explicit return. Bodyless declarations
// replaced by a host have a synthetic two-instruction body.
func (fn *FunctionCode) scopeBody() []Instruction {
	body := fn.Code[:fn.BodyEnd]
	if n := len(body); n != 0 && body[n-1].Op == OpReturn {
		return body[:n-1]
	}
	if len(body) == 0 && len(fn.Code) >= 2 && fn.Code[0].Op == vm.Host && fn.Code[1].Op == OpReturn {
		return fn.Code[:1]
	}
	return body
}

func (p *exitPlan) include(fn *Function) {
	p.skipped = append(p.skipped, fn)
	p.slots += fn.Size
	p.frames++
}

// Every dereference and the eventual exit must share one captured receiver.
func (p *exitPlan) selectCapture(id int) bool {
	if id <= 0 || p.capture >= 0 && p.capture != id-1 {
		return false
	}
	p.capture = id - 1
	return true
}

func (p *exitPlan) projectHandle(getter *Function, base exitOrigin) bool {
	if p.path != nil || !p.selectCapture(base.id) {
		return false
	}
	path, _ := getter.guardedHandle()
	if path == nil {
		return false
	}
	p.path = append(slices.Clone(base.path), path...)
	p.include(getter)
	return true
}

// A getter must supply the actual handle. A direct handle must not skip
// any earlier dereference that could fail.
func (p *exitPlan) hostReceiver(id int) bool {
	if p.path != nil {
		return id == exitHandleOrigin
	}
	return p.capture < 0 && p.selectCapture(id)
}

type exitRules map[string]*ScopedExit

func (rules exitRules) match(name string, code *Slot, tail bool) *ScopedExit {
	s := rules[name]
	if s == nil || code == nil || code.Kind() != vm.IntKind || code.I != s.Code || !tail && !s.Unconditional {
		return nil
	}
	return s
}

// Trace a straight-line callback once, independently of how many scopes
// and exit adapters a host registers. Only an unconditional exit may skip
// work after the terminating call or one of its forwarding calls.
func (p *exitPlan) trace(fn *Function, rules exitRules) *ScopedExit {
	regs := exitRegisters{}
	tail := true
frame:
	for p.frames < maxExitFrames && len(fn.Results) == 0 && fn.RangeCell == 0 {
		p.include(fn)
		for i := range fn.Literals {
			l := &fn.Literals[i]
			regs[l.Index] = exitOrigin{literal: &l.Val}
		}
		body := fn.scopeBody()
		for pc, in := range body {
			last := tail && pc+1 == len(body)
			switch in.Op {
			case OpReadCell:
				capture := slices.IndexFunc(fn.Captures, func(c Capture) bool { return c.Dst == in.A })
				if capture < 0 {
					return nil
				}
				regs[in.D] = exitOrigin{id: capture + 1}
			case vm.Move, vm.CopyInt, vm.CopyBool, vm.CopyFloat:
				regs[in.D] = regs[in.A]
			case OpFieldAddr:
				base := regs[in.A]
				if !p.selectCapture(base.id) {
					return nil
				}
				base.path = append(slices.Clone(base.path), in.B)
				regs[in.D] = base
			case OpCall:
				callee := fn.Module.code.Funcs[in.A]
				if len(callee.Results) != 0 {
					if !p.projectHandle(callee, regs[in.B]) {
						return nil
					}
					regs[in.D] = exitOrigin{id: exitHandleOrigin}
					continue
				}
				if len(callee.Captures) != 0 {
					return nil
				}
				tail = last
				regs.forward(in.B, len(callee.Params))
				fn = callee
				continue frame
			case OpDirectCall:
				rule := rules.match(regs[in.A].method(), regs[in.B+1].literal, last)
				if rule == nil || rule.Method == nil || p.path != nil || !p.selectCapture(regs[in.B].id) {
					return nil
				}
				return rule
			case vm.Host:
				call := &fn.CallPlans[in.A]
				rule := rules.match(call.Origin.Name, regs[call.Y].literal, last)
				if rule == nil || rule.Host == nil || call.In != 2 || call.Out != 0 || !p.hostReceiver(regs[call.X].id) {
					return nil
				}
				p.handle, p.valid = true, rule.Valid
				return rule
			default:
				return nil
			}
		}
		break
	}
	return nil
}

// Follow only the non-nil path of a pointer getter. Initialization may be
// skipped only if the tested field is the exact handle returned to the host.
func (fn *Function) guardedHandle() ([]Reg, int) {
	if len(fn.Params) != 1 || fn.Params[0] != PointerKind || len(fn.Results) != 1 ||
		fn.Results[0] != AnyKind || len(fn.Captures) != 0 || fn.RangeCell != 0 || fn.Memo {
		return nil, 0
	}
	code := plan.ReturningBody(fn.Code, fn.BodyEnd)
	pc, skipped := 0, 0
	// Optional early return for a nil receiver.
	if len(code) > 2 && fn.testsNilReceiver(code[0]) &&
		code[1].Op == vm.False && code[1].A == code[0].D {
		pc = int(code[1].D)
		if pc < 2 {
			return nil, 0
		}
		skipped = pc - 2
	}
	path, value, pc := plan.FieldPath(code, pc)
	if len(path) == 0 || pc >= len(code) {
		return nil, 0
	}
	if test := code[pc]; test.Op == OpNilRef && test.A == value ||
		test.Op == OpInterfaceEqual && (test.A == value && fn.nilLiteral(test.B) || test.B == value && fn.nilLiteral(test.A)) {
		if pc+1 >= len(code) {
			return nil, 0
		}
		branch := code[pc+1]
		if branch.Op != vm.False || branch.A != test.D || int(branch.D) <= pc+1 {
			return nil, 0
		}
		skipped += int(branch.D) - pc - 2
		pc = int(branch.D)
		// A managed getter returns the tested register directly. Source
		// getters may instead load the same field again after the guard.
		if pc >= len(code) || code[pc].Op != OpReturn || test.D == value {
			again, dst, next := plan.FieldPath(code, pc)
			if !slices.Equal(path, again) {
				return nil, 0
			}
			value, pc = dst, next
		}
	}
	if pc >= len(code) || code[pc].Op != OpReturn || code[pc].D != value {
		return nil, 0
	}
	return path, pc + 1 - skipped
}

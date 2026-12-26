package engine

import (
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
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

// Positive origins are one-based capture indices. Zero is unknown.
const (
	exitCodeOrigin   = -1
	exitMethodOrigin = -2
	exitHandleOrigin = -3
)

type exitOrigin struct {
	id   int
	path []Reg
}

type exitRegisters map[Reg]exitOrigin

func (r exitRegisters) loadLiterals(fn *Function, rule *ScopedExit) {
	for i := range fn.Literals {
		l := &fn.Literals[i]
		if l.Val.Kind == vm.IntKind && l.Val.I == rule.Code {
			r[l.Index] = exitOrigin{id: exitCodeOrigin}
		}
		if m, ok := l.Val.X.(*BoundMethod); ok && rule.Method != nil && m.Name == rule.Exit && m.Pointer &&
			m.Result == Void && len(m.Params) == 1 && m.Params[0] == Integer {
			r[l.Index] = exitOrigin{id: exitMethodOrigin}
		}
	}
}

func (r exitRegisters) forward(base Reg, count int) exitRegisters {
	args := make(exitRegisters, count)
	for j := range count {
		args[Reg(j)] = r[base+Reg(j)]
	}
	return args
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
	path := getter.guardedHandle()
	if path == nil {
		return false
	}
	p.path = append(slices.Clone(base.path), path...)
	p.include(getter)
	return true
}

func (p *exitPlan) hostExit(rule *ScopedExit, call *HostCallPlan, regs exitRegisters) bool {
	if rule.Host == nil || call.Origin.Name != rule.Exit || call.In != 2 || call.Out != 0 || regs[call.Y].id != exitCodeOrigin {
		return false
	}
	// A getter must supply the actual handle. A direct handle must not
	// skip any earlier dereference that could fail.
	base := regs[call.X].id
	if p.path != nil {
		if base != exitHandleOrigin {
			return false
		}
	} else if p.capture >= 0 || !p.selectCapture(base) {
		return false
	}
	p.handle, p.valid = true, rule.Valid
	return true
}

// Trace captured arguments through straight-line forwarding calls. Stop
// before any operation whose effects are not covered by the exit rule.
func (s ScopedExit) plan(fn *Function) (exitPlan, bool) {
	p := exitPlan{capture: -1}
	regs := exitRegisters{}
frame:
	for p.frames < 8 && len(fn.Results) == 0 && fn.RangeCell == 0 {
		p.include(fn)
		regs.loadLiterals(fn, &s)
		body := fn.Code[:fn.BodyEnd]
		// A host replacing a bodyless declaration has a synthetic wrapper.
		if len(body) == 0 && len(fn.Code) >= 2 && fn.Code[0].Op == vm.Host && fn.Code[1].Op == OpReturn {
			body = fn.Code[:1]
		}
		for pc, in := range body {
			last := s.Unconditional || pc+1 == len(body) || pc+2 == len(body) && body[pc+1].Op == OpReturn
			switch in.Op {
			case OpReadCell:
				capture := slices.IndexFunc(fn.Captures, func(c Capture) bool { return c.Dst == in.A })
				if capture < 0 {
					return exitPlan{}, false
				}
				regs[in.D] = exitOrigin{id: capture + 1}
			case vm.Move, vm.CopyInt, vm.CopyBool, vm.CopyFloat:
				regs[in.D] = regs[in.A]
			case OpFieldAddr:
				base := regs[in.A]
				if !p.selectCapture(base.id) {
					return exitPlan{}, false
				}
				base.path = append(slices.Clone(base.path), in.B)
				regs[in.D] = base
			case OpCall:
				callee := fn.Module.code.Funcs[in.A]
				if len(callee.Results) != 0 {
					if s.Host == nil || !p.projectHandle(callee, regs[in.B]) {
						return exitPlan{}, false
					}
					regs[in.D] = exitOrigin{id: exitHandleOrigin}
					continue
				}
				if !last || len(callee.Captures) != 0 {
					return exitPlan{}, false
				}
				regs = regs.forward(in.B, len(callee.Params))
				fn = callee
				continue frame
			case OpDirectCall:
				ok := last && regs[in.A].id == exitMethodOrigin && regs[in.B+1].id == exitCodeOrigin && p.selectCapture(regs[in.B].id)
				return p, ok
			case vm.Host:
				ok := last && p.hostExit(&s, &fn.CallPlans[in.A], regs)
				return p, ok
			default:
				return exitPlan{}, false
			}
		}
		break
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
	if len(code) > 2 && fn.testsNilReceiver(code[0]) &&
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

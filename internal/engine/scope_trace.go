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
func (scope *Function) canSkipScope(f *Func, arg *Slot, depth, base int) bool {
	cl, _ := arg.X.(*Closure)
	if cl == nil {
		return false
	}
	plan, ok := scope.scopeExits[cl.Fn]
	return ok && depth+plan.frames <= MaxCallFrames && base+plan.slots <= MaxSlots &&
		(f.canElideCalls() || plan.unobserved(f)) && plan.matches(cl.cells[plan.capture])
}

func (p *exitPlan) unobserved(f *Func) bool {
	return len(p.skipped) != 0 && f.unobserved(p.skipped...)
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

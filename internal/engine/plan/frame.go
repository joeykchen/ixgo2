package plan

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Frame retains the entry guard or the first obstacle to a word frame.
// Index identifies a parameter, result, host, instruction, literal or callee.
type Frame struct {
	Cause, Guard uint8
	Index        uint16
}

const (
	PanicEntry = iota + 1
	LiteralHostEntry
)

const (
	SlotMemo uint8 = 1 + iota
	SlotCapture
	SlotParameter
	SlotResult
	SlotHost
	SlotReentry
	SlotLiteral
	SlotInstruction
	SlotGuardJump
	SlotCallee
)

func (f Frame) EntryGuard() string {
	return [...]string{PanicEntry: "panic", LiteralHostEntry: "literal_host"}[f.Guard]
}

// Reason explains local frame decisions. The engine supplies the descriptions
// that require type information or names from the linked program.
func (f Frame) Reason(code []vm.Instruction) string {
	switch f.Cause {
	case SlotMemo:
		return "memoization requires tagged arguments"
	case SlotCapture:
		return "closure captures"
	case SlotReentry:
		return "host call may reenter script"
	case SlotLiteral:
		return fmt.Sprintf("non-scalar literal in r%d", f.Index)
	case SlotInstruction:
		return fmt.Sprintf("non-scalar opcode %d at pc %d", code[f.Index].Op, f.Index)
	case SlotGuardJump:
		return fmt.Sprintf("jump into entry guard at pc %d", f.Index)
	}
	return ""
}

// Callers records direct dependencies for word frame selection.
type Callers [][]uint16

// Scan checks the body after the entry guard. A nonnegative target names
// the sole function called, allowing its constants to be shared.
func (callers Callers) Scan(id uint16, code []vm.Instruction, start int, supports func(vm.Instruction) bool) (Frame, int) {
	target := -1
	multiple := false
	for pc := start; pc < len(code); pc++ {
		in := code[pc]
		switch in.Op {
		case vm.Call:
			if int(in.A) == target {
				continue
			}
			multiple = multiple || target >= 0
			target = int(in.A)
			if in.A == id {
				continue
			}
			// Each caller is scanned in one pass, so its previous edge
			// to this callee, if any, is still the last one.
			list := callers[in.A]
			if len(list) == 0 || list[len(list)-1] != id {
				callers[in.A] = append(list, id)
			}
		case vm.Return:
		case vm.Host:
			if !supports(in) {
				return Frame{Cause: SlotHost, Index: in.A}, -1
			}
		default:
			if !in.Op.Scalar() && !supports(in) {
				return Frame{Cause: SlotInstruction, Index: uint16(pc)}, -1
			}
			if in.Op.IsJump() && int(in.D) < start {
				return Frame{Cause: SlotGuardJump, Index: uint16(pc)}, -1
			}
		}
	}
	if multiple {
		target = -1
	}
	return Frame{}, target
}

// Propagate visits each newly mixed frame once, including recursive cycles.
// Retain the first reason to give stable diagnostics after relinking.
func (callers Callers) Propagate(mixed []uint16, frame func(uint16) *Frame) {
	for head := 0; head < len(mixed); head++ {
		id := mixed[head]
		for _, caller := range callers[id] {
			if f := frame(caller); f.Cause == 0 {
				*f = Frame{Cause: SlotCallee, Index: id}
				mixed = append(mixed, caller)
			}
		}
	}
}

// The caller checks the call targets. The shared instruction whitelist
// excludes stores, address-taking, host effects and indirect calls.
func ReadOnly(code []vm.Instruction, receiver bool, visit func(uint16) bool) bool {
	return scan(code, 0, func(in vm.Instruction, _ int) bool {
		return readOnlyInstruction(in, receiver, visit)
	})
}

func readOnlyInstruction(in vm.Instruction, receiver bool, visit func(uint16) bool) bool {
	switch in.Op {
	case vm.Call:
		return visit(in.A)
	case vm.GetField, vm.CopyRecord:
		return receiver
	case vm.Move, vm.Float32, vm.Narrow, vm.Return:
		return true
	default:
		return in.Op <= vm.Zero && in.Op.Scalar()
	}
}

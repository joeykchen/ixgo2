package memo

import (
	"math/bits"
	"slices"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Arguments identifies pointer parameters by position.
type Arguments struct {
	Count    int
	Pointers uint8
}

func (a Arguments) pointer(i uint16) bool {
	return int(i) < a.Count && a.Pointers&(1<<i) != 0
}

// Follow only unchanged pointers. A pointer into a field would change
// the meaning of every path in the callee.
func (a Arguments) forwarded(in vm.Instruction, origin func(uint16) source) (Call, bool) {
	call := Call{Target: in.A}
	if uint(a.Count) > MaxArgs {
		return Call{}, false
	}
	for j := range uint16(a.Count) {
		if !a.pointer(j) {
			continue
		}
		ref := origin(in.B + j)
		if ref.path[0] != 0 {
			return Call{}, false
		}
		call.Sources[j] = ref.param
	}
	return call, true
}

func (p *Path) push(field uint16) bool {
	if field == 0 {
		return true
	}
	for j := range p {
		if p[j] == 0 {
			p[j] = field
			return true
		}
	}
	return false
}

// A pointer temporary names its parameter and its selected value fields
// only within the basic block where it was formed.
type source struct {
	param uint16 // one-based
	path  Path
}

func (s source) selectField(field uint16) source {
	if !s.path.push(field) {
		return source{}
	}
	return s
}

type operation struct {
	Effect
	last    int
	op      vm.ExecOpcode
	operand uint16
}

// Both compound and ordinary assignments end in an operation, an
// optional width conversion and a store. A second field may be loaded
// between the original value and the operation. The caller still visits
// that load, so any dependency on its value becomes part of the key.
func (s source) matchUpdate(code []vm.Instruction, entries []bool, origin func(uint16) source, validNarrow func(vm.Instruction) bool) operation {
	if len(code) < 3 {
		return operation{}
	}
	src := code[0].D
	next := 1
	if code[next].Op == vm.ReadRef {
		if code[next].D == src || code[next].A == src {
			return operation{}
		}
		next++
		if code[next].Op == vm.Narrow && code[next].A == code[next-1].D && code[next].D != src {
			next++
		}
		if next+1 >= len(code) {
			return operation{}
		}
	}
	op := code[next]
	_, mode := transformFor(op.Op, 0, []vm.Value{{}})
	operand := op.B
	usesReg := op.Op != vm.Inv && op.Op != vm.INeg && op.Op != vm.IAddImm
	if mode == None || next > 1 && (!usesReg || operand != code[next-1].D) {
		return operation{}
	}
	if op.A != src {
		if op.B != src {
			return operation{}
		}
		switch op.Op {
		case vm.IAdd, vm.IMul, vm.And, vm.Or, vm.Xor:
			operand = op.A
		default:
			return operation{}
		}
	}
	// Only binary register operations need a live second source at the store.
	if usesReg && (operand == src || operand == op.D) {
		return operation{}
	}
	last := next + 1
	var width uint16
	if narrow := code[last]; narrow.Op == vm.Narrow || narrow.Op == vm.Float32 {
		if narrow.D != op.D || narrow.A != op.D || last+1 >= len(code) || !validNarrow(narrow) ||
			(narrow.Op == vm.Float32) != (mode == FloatSum) {
			return operation{}
		}
		width = narrow.B
		if mode == FloatSum {
			width = 1
		}
		last++
	}
	// A nested assignment may compute the destination address after the
	// arithmetic. Follow only a consecutive chain preserving both operands.
	addr := code[last].D
	if code[last].Op == vm.FieldAddr {
		addr = code[last].A
	}
	dst := origin(addr)
	for code[last].Op == vm.FieldAddr {
		field := code[last]
		if last+1 == len(code) || field.A != addr || field.D == op.D || usesReg && field.D == operand {
			return operation{}
		}
		addr, dst = field.D, dst.selectField(field.B)
		last++
	}
	store := code[last]
	if store.Op != vm.WriteRef || store.D != addr || store.B != op.D ||
		dst.selectField(store.A) != s || slices.Contains(entries[1:last+1], true) {
		return operation{}
	}
	return operation{Effect{mode, width}, last, op.Op, operand}
}

// Infer the storage kind of a receiver field from the first integer
// operation that consumes it. An assignment may load its right operand
// before reading the destination, or narrow a separate shift count.
// Stop at a branch target, a dependency or an overwrite.
func integerUse(code []vm.Instruction, entries []bool, r uint16) bool {
	// Field addresses may precede the single load of a nested destination.
	addresses := 0
	for j, in := range code {
		if entries[j] {
			return false
		}
		switch in.Op {
		case vm.Narrow:
			if in.A == r {
				return true
			}
			if in.D == r {
				return false
			}
		case vm.FieldAddr, vm.ReadRef:
			if j != addresses || in.D == r || in.A == r {
				return false
			}
			if in.Op == vm.FieldAddr {
				addresses++
			}
		case vm.CopyInt, vm.INeg, vm.Inv, vm.IAddImm:
			return in.A == r
		default:
			return vm.IAdd <= in.Op && in.Op <= vm.Shr && (in.A == r || in.B == r)
		}
	}
	return false
}

// A nested read uses value selections; a write uses addresses.
// Only follow consecutive selections in the same basic block.
func (p *Path) selectFields(code []vm.Instruction, entries []bool, pc int) (int, bool) {
	for pc+1 < len(code) && !entries[pc+1] {
		next := code[pc+1]
		if next.Op != vm.GetField || next.A != code[pc].D {
			break
		}
		if next.B+1 == 0 || !p.push(next.B+1) {
			return 0, false
		}
		pc++
	}
	return pc, true
}

// Analyze proves the local reads, writes and forwarding of a candidate.
// The caller checks its signature. Finalize validates all targets together.
func Analyze(code []vm.Instruction, params Arguments, returns bool,
	target func(uint16) Arguments, reset func(uint16) vm.Kind, validNarrow func(vm.Instruction) bool,
) (*Update, []Call) {
	if params.Pointers == 0 || params.Count > MaxArgs {
		return nil, nil
	}
	pointers := bits.OnesCount8(params.Pointers)
	var input uint16
	var cell *Update
	var single Field
	transform := !returns
	var calls []Call
	entries := make([]bool, len(code))
	for _, in := range code {
		if in.Op.IsJump() && int(in.D) < len(code) {
			entries[in.D] = true
		}
	}
	aliases := map[uint16]source{}
	origin := func(r uint16) source {
		if params.pointer(r) {
			return source{param: r + 1}
		}
		return aliases[r]
	}
	for pc := 0; pc < len(code); pc++ {
		if entries[pc] {
			clear(aliases)
		}
		in := code[pc]
		switch in.Op {
		case vm.Move, vm.FieldAddr:
			if int(in.D) < params.Count {
				return nil, nil
			}
			ref := origin(in.A)
			if in.Op == vm.FieldAddr {
				ref = ref.selectField(in.B)
				if ref.param == 0 || in.B == 0 {
					return nil, nil
				}
				transform = false
			}
			aliases[in.D] = ref
		case vm.ReadRef, vm.WriteRef:
			addr, field := in.A, in.B
			if in.Op == vm.WriteRef {
				if cell != nil {
					if _, matched := cell.stores[pc]; matched {
						continue
					}
				}
				addr, field = in.D, in.A
			}
			ref := origin(addr).selectField(field)
			if ref.param == 0 {
				return nil, nil
			}
			var op operation
			var integerRead bool
			if in.Op == vm.ReadRef {
				var ok bool
				pc, ok = ref.path.selectFields(code, entries, pc)
				if !ok {
					return nil, nil
				}
				if code[pc].Op == vm.GetField {
					transform = false
				}

				op = ref.matchUpdate(code[pc:], entries[pc:], origin, validNarrow)
				integerRead = integerUse(code[pc+1:], entries[pc+1:], code[pc].D)
				// A second pointer may supply an integer, never a write.
				if pointers == 2 && ref.path[0] == 0 && integerRead && op.Mode == None {
					if input != 0 && input != ref.param {
						return nil, nil
					}
					input = ref.param
					transform = false
					continue
				}
			}
			if cell == nil {
				cell = &Update{Param: ref.param - 1, Mode: Snapshot, seeded: !returns}
			} else if cell.Param != ref.param-1 {
				return nil, nil
			}
			count := cell.Count
			column, target := cell.trackField(Field{Path: ref.path})
			if target == nil {
				return nil, nil
			}
			if in.Op == vm.ReadRef {
				if field != 0 && integerRead {
					target.Kind = vm.IntKind
				}
				// Retain the field plan too. A later access can disqualify
				// the single-target shortcut without exposing this operand.
				private := field != 0 && (op.Mode == Affine || op.Mode == Bitwise)
				if private {
					cell.trackStore(pc, column, op, column == count)
				}
				if transform && op.Mode != None && code[pc+1].A == in.D && code[pc+op.last].B == in.D {
					candidate := Field{Path: ref.path, Effect: op.Effect}
					if single.Effect.Mode == None || single == candidate {
						single = candidate
						pc += op.last
						continue
					}
				}
				if private {
					transform = false
					continue
				}
			}
			target.Effect = Effect{}
			transform = false
			if in.Op == vm.WriteRef {
				if k := reset(in.B); scalar(k) {
					target.Kind = k
					cell.seeded = true
				}
			}
		case vm.Call:
			call, ok := target(in.A).forwarded(in, origin)
			if !ok {
				return nil, nil
			}
			calls = append(calls, call)
		case vm.Return, vm.Float32, vm.Narrow, vm.ShiftCount:
		default:
			if in.Op >= vm.Zero || !in.Op.Scalar() {
				return nil, nil
			}
			if in.Op.IsJump() {
				clear(aliases)
			}
		}
	}
	if transform {
		if cell != nil {
			// Reuse the candidate once no fallback snapshot is needed.
			*cell = Update{Param: cell.Param, Mode: single.Effect.Mode, Count: 1}
			cell.Fields[0] = single
		}
		return cell, calls
	}
	if pointers > 2 || cell == nil || input == cell.Param+1 {
		return nil, nil
	}
	for _, field := range cell.Fields[:cell.Count] {
		if !scalar(field.Kind) || pointers == 2 && field.Path[0] == 0 {
			return nil, nil
		}
	}
	cell.Input = input
	return cell, calls
}

func scalar(k vm.Kind) bool {
	return k == vm.IntKind || k == vm.FloatKind || k == vm.BoolKind
}

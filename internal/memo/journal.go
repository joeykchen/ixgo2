package memo

import "github.com/joeykchen/ixgo2/internal/vm"

// Inputs track pending children only. Completed calls keep a compact
// output index alongside the stack cost in Entry.
type Journal struct {
	inputs, outputs   []vm.Word
	active, completed []Effects
	index             map[Tuple]vm.Word
	values            []Tuple
	Suspended         Checkpoint
}

type Tuple [MaxFields]vm.Word
type Checkpoint struct {
	Fields [2 * MaxFields]vm.Word
	Input  vm.Word
}
type Effects [MaxFields]Transform

func (s *Journal) reset() {
	s.Discard()
	s.outputs = s.outputs[:0]
	s.active = s.active[:0]
	s.completed = s.completed[:0]
	if len(s.index) > retainLimit {
		s.index, s.values = nil, nil
	} else {
		clear(s.index)
		s.values = s.values[:0]
	}
}

func (s *Journal) Depth() int             { return len(s.inputs) }
func (s *Journal) Outputs() int           { return len(s.outputs) }
func (s *Journal) Tuples() int            { return len(s.values) }
func (s *Journal) Tuple(id vm.Word) Tuple { return s.values[id] }
func (s *Journal) Discard()               { s.inputs = s.inputs[:0] }

// One input and output per entry fit. Changes made by the host while a
// call is suspended may exhaust this limit early.
const TupleLimit = 2 * Limit

func (s *Journal) Intern(key Tuple) (vm.Word, bool) {
	if id, ok := s.index[key]; ok {
		return id, true
	}
	if len(s.values) >= TupleLimit {
		s.Discard()
		return 0, false
	}
	if s.index == nil {
		s.index = make(map[Tuple]vm.Word)
	}
	id := vm.Word(len(s.values))
	s.values = append(s.values, key)
	s.index[key] = id
	return id, true
}

func (c *Session) BeginState(u *Update, before vm.Word) {
	if c.Len() >= Limit {
		return
	}
	s := c.State
	if u.Mixed() {
		var effects Effects
		for i, field := range u.Effects() {
			effects[i] = field.Effect.Mode.Identity()
		}
		putEffects(&s.active, len(s.inputs), effects)
	}
	s.inputs = append(s.inputs, before)
}

func (s *Journal) Pop() vm.Word {
	n := len(s.inputs) - 1
	before := s.inputs[n]
	s.inputs = s.inputs[:n]
	return before
}

// Replacing a cached subtree near the VM stack limit reuses its output
// index. This also bounds the log when an entry is recomputed many times.
func (c *Session) Complete(u *Update, key Key, after vm.Word) uint16 {
	s := c.State
	var index uint16
	if prev, ok := c.entries[key]; ok {
		index = prev.Output
		s.outputs[index] = after
	} else {
		index = uint16(len(s.outputs))
		s.outputs = append(s.outputs, after)
	}
	if u.Mixed() {
		effects := s.active[len(s.inputs)]
		putEffects(&s.completed, int(index), effects)
		s.compose(u, effects)
	}
	return index
}

func (s *Journal) Replay(u *Update, index uint16) (vm.Word, Effects) {
	var effects Effects
	if u.Mixed() {
		effects = s.completed[index]
		s.compose(u, effects)
	}
	return s.outputs[index], effects
}

func (s *Journal) compose(u *Update, effects Effects) {
	if n := len(s.inputs); n > 0 {
		active := &s.active[n-1]
		for j, field := range u.Effects() {
			active[j].Then(field.Effect.Mode, effects[j])
		}
	}
}

// Cancellations may rewind either log. Only mixed plans need these arrays.
func putEffects(log *[]Effects, i int, effects Effects) {
	if n := i + 1 - len(*log); n > 0 {
		*log = append(*log, make([]Effects, n)...)
	}
	(*log)[i] = effects
}

// Record consumes the operand at a store before the VM writes its result.
// A host can edit the destination between resumes, independently of this call.
func (s *Session) Record(u *Update, code []vm.Instruction, pc int, r []vm.Value) {
	if s.Disabled() {
		return
	}
	if u.Exact() {
		write, ok := u.stores[pc]
		if ok && s.Pending() {
			t, mode := TransformFor(write.op, &r[write.operand])
			s.State.active[s.State.Depth()-1][write.column].Then(mode, t)
		}
		return
	}
	// A narrowed store has a conversion between arithmetic and write.
	if u.Fields[0].Effect.Width != 0 {
		pc--
	}
	op := code[pc-1]
	t, _ := TransformFor(op.Op, &r[op.B])
	s.Compose(u.Mode, t)
}

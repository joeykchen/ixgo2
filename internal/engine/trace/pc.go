package trace

// The lowest block is reserved for runtime frames.
const PanicPC = 1

// PC encodes a function and instruction in 16-bit blocks. Instruction -1
// denotes the declaration, so the entry address has an offset of zero.
func PC(id uint16, instruction int) uintptr {
	return (uintptr(id)+1)<<16 + uintptr(instruction+1)
}

// DecodePC returns a negative function index for runtime frames.
func DecodePC(pc uintptr) (function, instruction int) {
	return int(pc>>16) - 1, int(pc&0xffff) - 1
}

// History preserves unwound frames for deferred handlers. Nested panics
// share their outer frames, even after recover.
type History struct {
	frames []uintptr
	outer  *History
}

// AddPanic takes ownership of the captured frames in innermost-first order.
func (h *History) AddPanic(frames []uintptr) *History {
	return &History{frames: frames, outer: h}
}

func (h *History) Walk(visit func(uintptr) bool) {
	for ; h != nil; h = h.outer {
		if !visit(PanicPC) {
			return
		}
		for _, pc := range h.frames {
			if !visit(pc) {
				return
			}
		}
	}
}

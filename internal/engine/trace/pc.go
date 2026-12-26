package trace

const (
	// Each PC component reserves zero for a runtime frame or declaration.
	// Keep both components representable even on a 32-bit host.
	pcBits          = 16
	MaxFunctions    = 1<<pcBits - 1
	MaxInstructions = 1<<pcBits - 1
	PanicPC         = 1
	CallbackPC      = 2 // Non-nil native callback code, outside the script address space.
)

// PC encodes a function and instruction in 16-bit blocks. Instruction -1
// denotes the declaration, so the entry address has an offset of zero.
// Invalid positions have no PC. Never carry into the next function ID.
func PC(id uint16, instruction int) uintptr {
	if id >= MaxFunctions || uint(instruction+1) > MaxInstructions {
		return 0
	}
	return (uintptr(id)+1)<<pcBits | uintptr(instruction+1)
}

// DecodePC returns a negative function index for runtime frames.
func DecodePC(pc uintptr) (function, instruction int) {
	return int(pc>>pcBits) - 1, int(pc&MaxInstructions) - 1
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

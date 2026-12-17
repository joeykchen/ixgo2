//go:build ixgo2_nomemo

package engine

// Memo dispatch instructions are installed only after a successful plan.
// Reject explicit requests at compile and load time, leaving ordinary frames
// free of cache and receiver state.
const MemoEnabled = false

type memoPlan struct{}
type memoSession struct{}

func selectMemo([]*Function, func(Reg) bool, func(Reg, memoPlan)) bool { return false }
func planMemo(*Program, func(Reg) bool)                                {}
func (*Function) installMemoOps()                                      {}
func (*memoSession) Reset()                                            {}
func PendingState(*Func) bool                                          { return false }
func (*Func) resumeState()                                             {}
func (*Func) suspendState()                                            {}
func MemoCall(*Func, *Function, []Slot, []Slot) bool                   { return false }
func (*Func) memoReturn(*Function, []Slot)                             {}
func (*Func) recordUpdate(*Function, int, []Slot)                      {}

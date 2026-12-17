package engine

// Internal access to VM state for cross-package integration tests.
func State(f *Func) *funcState              { return &f.state }
func SnapshotOf(d *DebugInfo) *debugValue   { return d.snapshot }
func SelectBufOf(i *Instance) *selectBuffer { return &i.selectBuf }
func SlotOf(v Value) Slot                   { return v.slot }

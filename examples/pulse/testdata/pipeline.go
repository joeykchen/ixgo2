package pipeline

const XGoPackage = true

type Workflow struct{ Count int }
type Step struct{}

// The host implements these declarations. Only the signature is needed
// here, for XGo name resolution and the Go compiler's receiver layout.
func (*Workflow) Advance(int) int
func Register(func(int) int)
func Scale(int) int

func (*Workflow) OnPulse(cb func(int) int) { Register(cb) }
func (*Workflow) Triple(n int) int         { return Scale(n) }

// The generated launcher constructs the root and its jobs, then calls us.
func XGot_Workflow_Main(root interface{ MainEntry() }, jobs ...interface{ Main() }) {
	root.MainEntry()
	for _, job := range jobs {
		job.Main()
	}
}

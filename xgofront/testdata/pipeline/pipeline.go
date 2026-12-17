// Package pipeline runs all jobs after the workflow has initialized.
package pipeline

const XGoPackage = true

type Workflow struct{}
type Step struct{}

func (w *Workflow) Emit(n int) { println(n) }

func XGot_Workflow_Main(w interface{ MainEntry() }, steps ...interface{ Main() }) {
	w.MainEntry()
	for _, step := range steps {
		step.Main()
	}
}

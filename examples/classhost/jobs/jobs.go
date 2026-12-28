// Package jobs owns the native objects and decides when a job runs.
package jobs

const XGoPackage = true

type Plan struct{}
type TaskBase struct{ Total int }

func (t *TaskBase) Record(total int) { t.Total = total }

type Task interface {
	Main()
	JobClassName() string
	JobCloneMain(Task)
}

type Project interface {
	MainEntry()
	JobGroupClass(string) string
	JobSetGroup(string, []Task)
}

func XGot_Plan_Main(p Project, tasks ...Task) {
	p.MainEntry()
	for _, task := range tasks {
		task.Main()
	}
}

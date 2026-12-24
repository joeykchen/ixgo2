package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestScriptCallers(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
type T struct{}
func (*T) inspect() bool {
	if runtime.Callers(0,nil)!=0 || runtime.FuncForPC(0)!=nil || runtime.FuncForPC(^uintptr(0))!=nil{return false}
	pc,file,line,ok:=runtime.Caller(0)
	fn:=runtime.FuncForPC(pc)
	if !ok || runtime.FuncForPC(fn.Entry())!=fn || fn.Name()!="main.(*T).inspect" || file!="script.go" || line!=6 {return false}
	file,line=fn.FileLine(fn.Entry())
	if file!="script.go" || line!=4 {return false}
	buf:=make([]uintptr,2)
	if runtime.Callers(1,buf)!=2{return false}
	fs:=runtime.CallersFrames(buf)
	fr,more:=fs.Next()
	if !more || fr.Function!=fn.Name() || fr.Func!=fn || fr.Func.Entry()!=fr.Entry || fr.Line!=12 {return false}
	fr,more=fs.Next()
	if more || fr.Function!="main.run" || fr.File!="script.go" {return false}
	_,_,_,over:=runtime.Caller(2)
	return !over
}
func run() bool { return new(T).inspect() }
`, nil)
	f := ixgotest.Func(t, p, "run")
	for _, budget := range []int{1, x.DefaultBudget} {
		f.Budget = budget
		v, err := f.Call()
		for errors.Is(err, x.ErrBudget) {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatalf("budget=%d: %v, %v", budget, v, err)
		}
	}
}

func TestScriptRuntimeSettings(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
	func run() bool {
		if runtime.NumCPU() <= 0 || runtime.GOOS == "" || runtime.GOARCH == "" { return false }
		if runtime.GOMAXPROCS(4) != 1 { return false }
		runtime.Breakpoint()
		return runtime.GOMAXPROCS(-1) == 4 && runtime.GOMAXPROCS(1) == 4 && runtime.GOMAXPROCS(0) == 1
	}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f, g := ixgotest.Func(t, program, "run"), ixgotest.Func(t, program, "run")
		for _, task := range []*x.Func{f, g} {
			if _, err := task.Call(); err != x.ErrYield {
				t.Fatalf("breakpoint: %v", err)
			}
		}
		for _, task := range []*x.Func{f, g} {
			if v, err := task.Resume(); err != nil || !v.Bool() {
				t.Fatalf("resume: %v, %v", v, err)
			}
		}
	}
}

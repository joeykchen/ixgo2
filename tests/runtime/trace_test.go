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
	if !ok || fn.Name()!="main.(*T).inspect" || file!="script.go" || line!=6 {return false}
	file,line=fn.FileLine(fn.Entry())
	if file!="script.go" || line!=4 {return false}
	buf:=make([]uintptr,2)
	if runtime.Callers(1,buf)!=2{return false}
	fs:=runtime.CallersFrames(buf)
	fr,more:=fs.Next()
	if !more || fr.Function!=fn.Name() || fr.Func.Entry()!=fr.Entry || fr.Line!=12 {return false}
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

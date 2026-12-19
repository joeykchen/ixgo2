package image_test

import (
	"context"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageLibrary(t *testing.T) {
	const src = `import ("time"; "context"; "embed")
 var start=time.Now()
 func clock() bool {
    t:=time.NewTimer(time.Hour)
    if !t.Stop() || start.UnixNano()<=0 {return false}
    tick:=<-time.After(0)
    return !tick.IsZero() && !tick.Before(start) && tick.Add(time.Second).Sub(tick)==time.Second
 }
 func cancel() bool {
    ctx,stop:=context.WithTimeout(context.Background(),time.Hour)
    child,release:=context.WithCancel(ctx)
    defer release()
    deadline,ok:=child.Deadline()
    stop()
    <-child.Done()
    return ok && deadline.After(start) && child.Err()!=nil
 }
 func missing() bool {
    var files embed.FS
    _,err:=files.ReadFile("none")
    return err!=nil
 }`
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, budget := range []int{x.DefaultBudget, 1} {
		p, err := (x.LoadOptions{}).LoadBytecode(data, x.Bindings{"time.now": func() { t.Fatal("private adapter rebound") }})
		if err != nil {
			t.Fatal(err)
		}
		inst := ixgotest.New(t, p)
		for _, name := range []string{"clock", "cancel", "missing"} {
			f := ixgotest.Bind(t, inst, name)
			f.Budget = budget
			v, err := f.CallContext(ctx)
			for i := 0; i < 1000 && err == x.ErrBudget; i++ {
				v, err = f.ResumeContext(ctx)
			}
			if err != nil || !v.Bool() {
				t.Fatalf("%s budget=%d: %v %v", name, budget, v, err)
			}
		}
		data = ixgotest.Marshal(t, p)
	}
}

package runtime_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestExecutionLifetime(t *testing.T) {
	var saved x.HostCallback
	b := x.Bindings{"save": x.HostFunc[func(func())](func(f x.CallFrame) { saved = f.Callback(0) })}
	code := ixgotest.Compile(t, `import "os"
func save(func())
func capture(){ save(func(){ println("later") }) }
func init(){
    capture()
    println("init")
    if os.Getenv("fail") == "init" { panic("startup") }
}
func main(){
    println("main")
    if os.Getenv("fail") == "main" { panic("launch") }
}`, b)
	for _, p := range []*x.Program{code, ixgotest.Rebind(t, code, b)} {
		var log bytes.Buffer
		e := x.Execution{Code: p, Config: x.InstanceConfig{PrintToStdout: true, Stdout: &log, Env: map[string]string{}}}
		e.Setup = func(*x.Instance) { log.WriteString("default/") }
		first := func(*x.Instance) { log.WriteString("one/") }
		second := func(*x.Instance) { log.WriteString("two/") }
		for _, tc := range []struct {
			run        func(...func(*x.Instance)) (int, error)
			fail, want string
		}{
			{e.RunSession, "", "default/one/two/init\nmain\n"},
			{e.RunMain, "", "default/one/two/init\nmain\nlater\n"},
			{e.RunSession, "init", "default/one/two/init\n"},
			{e.RunMain, "main", "default/one/two/init\nmain\n"},
		} {
			saved = nil
			log.Reset()
			e.Config.Env["fail"] = tc.fail
			status, err := tc.run(first, nil, second)
			if saved == nil || (err != nil) != (tc.fail != "") || (status == 2) != (tc.fail != "") {
				t.Fatal(tc.fail, status, err)
			}
			saved()
			if log.String() != tc.want {
				t.Fatalf("%s got %q, want %q", tc.fail, log.String(), tc.want)
			}
		}
		log.Reset()
		saved = nil
		e.Config.Env["fail"] = "init"
		if i, err := p.NewWithConfig(e.Config); err == nil || i != nil || saved == nil {
			t.Fatal("expected a failed initializer", err)
		}
		saved()
		if log.String() != "init\n" {
			t.Fatal("callback retained a failed instance", log.String())
		}
		log.Reset()
		saved = nil
		failSetup := func(i *x.Instance) {
			ixgotest.Invoke(t, i, "capture")
			panic("configure")
		}
		e.Setup = nil
		if got := callbackPanic(func() { e.RunSession(failSetup) }); got != "configure" || saved == nil {
			t.Fatal(got)
		}
		saved()
		if log.Len() != 0 {
			t.Fatal("live callback after failed setup", log.String())
		}
		saved = nil
		e.Setup = failSetup
		if got := callbackPanic(func() { e.RunMain(first) }); got != "configure" || saved == nil {
			t.Fatal(got)
		}
		saved()
		if log.Len() != 0 {
			t.Fatal("called a later hook or kept a callback after default setup failed", log.String())
		}
	}
}

func TestExecutionFactory(t *testing.T) {
	code := ixgotest.Compile(t, `import "os"
var n int
func init(){
    n=40
    defer println("init")
    if os.Getenv("exit")!="" { os.Exit(0) }
}
func Build()int{n+=2;return n}
func main(){panic("unexpected launch")}`, nil)
	build := func(i *x.Instance) (int, error) { return ixgotest.Invoke(t, i, "Build").Int(), nil }
	for _, p := range []*x.Program{code, ixgotest.RoundTrip(t, code)} {
		var out bytes.Buffer
		exec := x.Execution{Code: p, Config: x.InstanceConfig{Stdout: &out, PrintToStdout: true, Env: map[string]string{}}}
		exec.Setup = func(*x.Instance) { out.WriteString("host/") }
		setup := func(*x.Instance) { out.WriteString("hook/") }
		for _, key := range []string{"", "missing"} {
			if _, err := x.Instantiate(exec, key, build, setup); err == nil {
				t.Fatal("accepted missing entry")
			}
		}
		if _, err := x.Instantiate[int](exec, "Build", nil, setup); err == nil || out.Len() != 0 {
			t.Fatal("ran init before validating factory", err)
		}
		exec.Config.Env["exit"] = "1"
		var exit *x.ExitError
		if got, err := x.Instantiate(exec, "Build", build, setup); got != 0 || !errors.As(err, &exit) || exit.Code != 0 || out.String() != "host/hook/init\n" {
			t.Fatal(got, err, out.String())
		}
		delete(exec.Config.Env, "exit")
		for range 2 {
			if got, err := x.Instantiate(exec, "Build", build, setup); err != nil || got != 42 {
				t.Fatal(got, err)
			}
		}
		var stale *x.Instance
		failed := errors.New("failed factory")
		got, err := x.Instantiate(exec, "Build", func(i *x.Instance) (int, error) { stale = i; return 42, failed })
		if got != 0 || err != failed || stale == nil || ixgotest.Invoke(t, stale, "Build").Interface() != nil {
			t.Fatal("failed factory retained state", got, err)
		}
	}
}

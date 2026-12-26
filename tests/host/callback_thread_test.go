//go:build !wasm

package host_test

import (
	"os"
	"os/exec"
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A coroutine lock mismatch terminates the whole process, bypassing recover.
func TestCallbackThreadSwitch(t *testing.T) {
	if os.Getenv("IXGO2_THREAD_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCallbackThreadSwitch$", "-test.timeout=30s")
		cmd.Env = append(os.Environ(), "IXGO2_THREAD_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("callback thread switch: %v\n%s", err, out)
		}
		return
	}
	cleaned, returned := 0, 0
	p := ixgotest.Compile(t, `func visit(func())
func run() int { visit(func(){ pause() }); return 42 }`, x.Bindings{
		"pause": x.Yield{},
		"visit": func(next func()) {
			defer func() { cleaned++ }()
			next()
			returned++
		},
	})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	start := func() {
		t.Helper()
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
	}
	finish := func() {
		t.Helper()
		if v, err := f.Resume(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
	locked := func(run func()) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		run()
	}

	start()
	locked(finish)
	locked(start)
	finish()
	locked(func() {
		start()
		locked(func() {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		})
	})

	// Hold the original thread until cleanup finishes on a different one.
	locked(func() {
		start()
		i.Abort()
		done := make(chan error)
		go locked(func() {
			_, err := f.Resume()
			done <- err
		})
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	if cleaned != 4 || returned != 2 {
		t.Fatalf("host returned %d times, ran %d defers", returned, cleaned)
	}
	if err := f.Release(); err != nil {
		t.Fatal(err)
	}
}

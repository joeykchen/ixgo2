package runtime_test

import (
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostFactoriesSetAsyncMode(t *testing.T) {
	sync := x.HostFunc[func()](func(x.CallFrame) {})
	async := x.HostAsync[func()](func(x.CallFrame) {})
	await := x.Await(func() <-chan struct{} { return nil })
	if sync.Async {
		t.Fatal("HostFunc unexpectedly enabled async mode")
	}
	if !async.Async || !await.Async {
		t.Fatal("async host factory did not enable async mode")
	}
	if got := x.Await(nil); got.Async {
		t.Fatal("nil Await unexpectedly enabled async mode")
	}
}

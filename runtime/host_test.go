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

type namedHostCount int

type namedHostValue struct{ count namedHostCount }

func (v namedHostValue) Count() namedHostCount { return v.count }

func TestBindGetterPreservesNamedScalar(t *testing.T) {
	resolve := func(value any) namedHostValue { return value.(namedHostValue) }
	bound := x.BindGetter(resolve, namedHostValue.Count)
	getter, ok := bound.(x.HostGetter[namedHostCount])
	if !ok {
		t.Fatalf("BindGetter type = %T, want HostGetter[namedHostCount]", bound)
	}
	if got := getter(namedHostValue{count: 7}); got != 7 {
		t.Fatalf("getter result = %d, want 7", got)
	}
}

func TestBindCommandArgPreservesNamedScalar(t *testing.T) {
	var got namedHostCount
	bound := x.BindCommandArg(
		func(value any) namedHostValue { return value.(namedHostValue) },
		func(value namedHostValue, count namedHostCount) { got = value.count + count },
	)
	setter, ok := bound.(x.HostSetter[namedHostCount])
	if !ok {
		t.Fatalf("BindCommandArg type = %T, want HostSetter[namedHostCount]", bound)
	}
	setter(namedHostValue{count: 2}, 5)
	if got != 7 {
		t.Fatalf("setter result = %d, want 7", got)
	}
}

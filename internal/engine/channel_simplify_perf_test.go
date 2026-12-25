package engine

import "testing"

func BenchmarkTryReceiveReady(b *testing.B) {
	ch := make(chan struct{}, 1)
	b.ReportAllocs()
	for b.Loop() {
		ch <- struct{}{}
		if _, ok, ready := tryReceive(ch); !ok || !ready {
			b.Fatal(ok, ready)
		}
	}
}

func BenchmarkTryReceiveEmpty(b *testing.B) {
	ch := make(chan struct{}, 1)
	b.ReportAllocs()
	for b.Loop() {
		if _, ok, ready := tryReceive(ch); ok || ready {
			b.Fatal(ok, ready)
		}
	}
}

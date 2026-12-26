// Package iter is compiled into script bytecode on demand.
package iter

type Seq[V any] func(yield func(V) bool)
type Seq2[K, V any] func(yield func(K, V) bool)

// Private VM intrinsic. A non-nil entry starts or resumes the coroutine.
// A nil entry suspends it until the consumer asks for the next value.
var switchStack func(*any, func()) bool

func Pull[V any](seq Seq[V]) (func() (V, bool), func()) {
	next, stop := pull(false, func(yield func(V, bool) bool) {
		seq(func(v V) bool { return yield(v, true) })
	})
	return func() (V, bool) {
		v, _, ok := next()
		return v, ok
	}, stop
}

func Pull2[K, V any](seq Seq2[K, V]) (func() (K, V, bool), func()) {
	return pull(true, seq)
}

// The first transfer replaces the two-value flag with a VM handle.
func pull[K, V any](task any, seq Seq2[K, V]) (func() (K, V, bool), func()) {
	var key K
	var value V
	const (
		_ = iota // no producer yet
		ready
		running
		stopped
	)
	var phase int
	produce := func() {
		// Only the producer can confirm a successful stack transfer.
		// If next hits the frame limit, stop must see the previous phase.
		phase = running
		seq(func(k K, v V) bool {
			if phase == stopped {
				return false
			}
			key, value = k, v
			if !switchStack(&task, nil) || phase == stopped {
				return false
			}
			phase = running
			return true
		})
	}
	next := func() (k K, v V, ok bool) {
		if phase == stopped {
			return
		}
		if switchStack(&task, produce) && phase != stopped {
			phase = ready
			return key, value, true
		}
		phase = stopped
		return
	}
	stop := func() {
		prior := phase
		phase = stopped
		switch prior {
		case ready:
			switchStack(&task, produce)
		case running:
			// The producer called stop. Return directly to its consumer.
			switchStack(&task, nil)
		}
	}
	return next, stop
}

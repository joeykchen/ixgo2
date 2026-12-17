package extended

import "math/rand"

type randomSource struct {
	next func() int64
	seed func(int64)
}

func (s randomSource) Int63() int64    { return s.next() }
func (s randomSource) Seed(seed int64) { s.seed(seed) }

type randomSource64 struct {
	randomSource
	next64 func() uint64
}

func (s randomSource64) Uint64() uint64 { return s.next64() }

// XgoSource exposes a private native source through the generated methods.
func XgoSource(seed int64) any { return rand.NewSource(seed) }

// XgoRand preserves the optional Source64 fast path of a script source.
func XgoRand(raw any, next func() int64, seed func(int64), next64 func() uint64) any {
	if raw != nil {
		return rand.New(raw.(rand.Source))
	}
	if next == nil {
		return rand.New(nil)
	}
	s := randomSource{next, seed}
	if next64 != nil {
		return rand.New(randomSource64{s, next64})
	}
	return rand.New(s)
}

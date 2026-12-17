package rand

type Source interface {
	Int63() int64
	Seed(int64)
}
type Source64 interface {
	Source
	Uint64() uint64
}

func NewSource(seed int64) Source {
	s := new(source)
	s.XgoAttach(XgoSource(seed))
	return s
}

func New(src Source) *Rand {
	var handle any
	var next func() int64
	var seed func(int64)
	var next64 func() uint64
	if x, ok := src.(*source); ok {
		handle = x.XgoNative()
	} else if src != nil {
		next, seed = src.Int63, src.Seed
		if s, ok := src.(Source64); ok {
			next64 = s.Uint64
		}
	}
	r := new(Rand)
	r.XgoAttach(XgoRand(handle, next, seed, next64))
	return r
}

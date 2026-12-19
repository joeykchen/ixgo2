package memo

import (
	"sync"

	"github.com/joeykchen/ixgo2/internal/vm"
)

const (
	Limit       = 4096
	retainLimit = 256
	// Repeated failed exactness checks cost a lookup for every child.
	SumMissLimit = 8
)

// Keys and values contain only bits. In particular, comparing float words
// distinguishes signed zero and recognizes repeated NaN payloads.
type Key struct {
	Function uint64 // use the whole word so Go can hash the key as one block
	Args     [MaxArgs]vm.Word
}

type Entry struct {
	Values [2]vm.Word
	Cost   uint16
	Output uint16
}

// A suspended call keeps its session until the outermost cached frame
// returns. Reuse empty tables only, never results from another invocation.
type Session struct {
	entries    map[Key]Entry
	State      *Journal
	transforms []Transform
	SumMisses  uint8
}

var tables = sync.Pool{New: func() any { return make(map[Key]Entry) }}

func (s *Session) Len() int       { return len(s.entries) }
func (s *Session) Disabled() bool { return s.SumMisses >= SumMissLimit }
func (s *Session) Pending() bool  { return s.State != nil && s.State.Depth() != 0 }

func (s *Session) Lookup(k *Key) (Entry, bool) {
	e, ok := s.entries[*k]
	return e, ok
}

func (s *Session) Save(k *Key, e Entry) {
	if s.entries == nil {
		s.entries = tables.Get().(map[Key]Entry)
	}
	s.entries[*k] = e
}

// Clear results on a newly installed observer. Unfinished updates still
// have to unwind in order until the outermost frame leaves.
func (s *Session) clear() {
	s.SumMisses = 0
	if s.State != nil {
		s.State.reset()
	}
	if table := s.entries; table != nil {
		s.entries = nil
		if len(table) <= retainLimit {
			clear(table)
			tables.Put(table)
		}
	}
}

func (s *Session) Reset() {
	s.clear()
	s.transforms = s.transforms[:0]
}

func (s *Session) Depth() int { return len(s.transforms) }

func (s *Session) Begin(u *Update) {
	if u.Transforms() {
		s.transforms = append(s.transforms, u.Mode.Identity())
	}
}

func (s *Session) Compose(mode Mode, t Transform) {
	if n := len(s.transforms); n > 0 {
		s.transforms[n-1].Then(mode, t)
	}
}

// Finish unwinds one call and reports whether its result can be saved.
// Even an observed call must finish composing any pending transform.
func (s *Session) Finish(u *Update, cacheable bool) (Transform, bool) {
	var t Transform
	if n := len(s.transforms); u.Transforms() && n > 0 {
		t = s.transforms[n-1]
		s.transforms = s.transforms[:n-1]
		s.Compose(u.Mode, t)
	}
	if !cacheable {
		s.clear()
		return Transform{}, false
	}
	if s.Len() >= Limit {
		// No more insertions. Cached children may still be reused.
		if s.State != nil {
			s.State.Discard()
		}
		return Transform{}, false
	}
	return t, true
}

// Stop probing after repeated misses. A partial sum must never be published.
func (s *Session) Sum(t Transform, x float64, precision uint) (float64, bool) {
	v, ok := t.ExactSum(x, precision)
	if ok {
		s.SumMisses = 0
	} else {
		s.SumMisses++
	}
	return v, ok
}

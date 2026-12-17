package slices

import (
	"cmp"
	"iter"
	"sort"
)

func Clone[S ~[]E, E any](s S) S {
	if s == nil {
		return nil
	}
	out := make(S, len(s))
	copy(out, s)
	return out
}

func Equal[S ~[]E, E comparable](a, b S) bool {
	return EqualFunc(a, b, func(x, y E) bool { return x == y })
}

func EqualFunc[S ~[]E, T ~[]F, E, F any](a S, b T, eq func(E, F) bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i, v := range a {
		if !eq(v, b[i]) {
			return false
		}
	}
	return true
}

func Compare[S ~[]E, E cmp.Ordered](a, b S) int { return CompareFunc(a, b, cmp.Compare[E]) }
func CompareFunc[S ~[]E, T ~[]F, E, F any](a S, b T, compare func(E, F) int) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		if n := compare(a[i], b[i]); n != 0 {
			return n
		}
	}
	return cmp.Compare(len(a), len(b))
}

func Index[S ~[]E, E comparable](s S, v E) int {
	return IndexFunc(s, func(x E) bool { return x == v })
}

func IndexFunc[S ~[]E, E any](s S, f func(E) bool) int {
	for i, x := range s {
		if f(x) {
			return i
		}
	}
	return -1
}

func Contains[S ~[]E, E comparable](s S, v E) bool         { return Index(s, v) >= 0 }
func ContainsFunc[S ~[]E, E any](s S, f func(E) bool) bool { return IndexFunc(s, f) >= 0 }

func Reverse[S ~[]E, E any](s S) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}

func IsSorted[S ~[]E, E cmp.Ordered](s S) bool { return IsSortedFunc(s, cmp.Compare[E]) }
func IsSortedFunc[S ~[]E, E any](s S, compare func(E, E) int) bool {
	return sort.IsSorted(ordering[E]{s, compare})
}

type ordering[E any] struct {
	s       []E
	compare func(E, E) int
}

func (o ordering[E]) Len() int           { return len(o.s) }
func (o ordering[E]) Less(i, j int) bool { return o.compare(o.s[i], o.s[j]) < 0 }
func (o ordering[E]) Swap(i, j int)      { o.s[i], o.s[j] = o.s[j], o.s[i] }

func Sort[S ~[]E, E cmp.Ordered](s S)                           { SortFunc(s, cmp.Compare[E]) }
func SortFunc[S ~[]E, E any](s S, compare func(E, E) int)       { sort.Sort(ordering[E]{s, compare}) }
func SortStableFunc[S ~[]E, E any](s S, compare func(E, E) int) { sort.Stable(ordering[E]{s, compare}) }

func MinFunc[S ~[]E, E any](s S, compare func(E, E) int) E {
	return MaxFunc(s, func(a, b E) int { return compare(b, a) })
}

func MaxFunc[S ~[]E, E any](s S, compare func(E, E) int) E {
	v := s[0]
	for _, x := range s[1:] {
		if compare(x, v) > 0 {
			v = x
		}
	}
	return v
}

func Min[S ~[]E, E cmp.Ordered](s S) E {
	v := s[0]
	for _, x := range s[1:] {
		v = min(v, x)
	}
	return v
}

func Max[S ~[]E, E cmp.Ordered](s S) E {
	v := s[0]
	for _, x := range s[1:] {
		v = max(v, x)
	}
	return v
}

func Insert[S ~[]E, E any](s S, i int, v ...E) S {
	_ = s[i:]
	n := len(s)
	// Append snapshots overlapping inputs before rotating them into place.
	s = append(s, v...)
	if i < n && len(v) > 0 {
		Reverse(s[i:n])
		Reverse(s[n:])
		Reverse(s[i:])
	}
	return s
}

func Clip[S ~[]E, E any](s S) S { return s[:len(s):len(s)] }
func Grow[S ~[]E, E any](s S, n int) S {
	if n < 0 {
		panic("cannot be negative")
	}
	if n <= cap(s)-len(s) {
		return s
	}
	dst := make(S, len(s)+n)
	copy(dst, s[:cap(s)])
	return dst[:len(s)]
}

func Concat[S ~[]E, E any](parts ...S) S {
	var size int
	for _, p := range parts {
		size += len(p)
		if size < 0 {
			panic("slices.Concat: length overflow")
		}
	}
	out := Grow(S(nil), size)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func Repeat[S ~[]E, E any](s S, n int) S {
	if n < 0 || n > 0 && len(s) > int(^uint(0)>>1)/n {
		panic("slices.Repeat: invalid count")
	}
	dst := make(S, len(s)*n)
	for i := copy(dst, s); i < len(dst); {
		i += copy(dst[i:], dst[:i])
	}
	return dst
}

func Replace[S ~[]E, E any](s S, i, j int, v ...E) S {
	_ = s[i:j:len(s)]
	if i == j {
		return Insert(s, i, v...)
	}
	growth := len(v) - (j - i)
	if growth <= 0 {
		copy(s[i:], v)
		return Delete(s, i+len(v), j)
	}
	// Grow detaches on allocation. When growing in place, keep the
	// replacement values safe from a shift of their own backing array.
	if growth <= cap(s)-len(s) {
		v = Clone(v)
	}
	out := Grow(s, growth)[:len(s)+growth]
	copy(out[i+len(v):], s[j:])
	copy(out[i:], v)
	return out
}

func DeleteFunc[S ~[]E, E any](s S, drop func(E) bool) S {
	n := 0
	for i, x := range s {
		if !drop(x) {
			if n != i {
				s[n] = x
			}
			n++
		}
	}
	clear(s[n:])
	return s[:n]
}

func Delete[S ~[]E, E any](s S, i, j int) S {
	_ = s[i:j:len(s)]
	out := append(s[:i], s[j:]...)
	clear(s[len(out):])
	return out
}

func Compact[S ~[]E, E comparable](s S) S {
	return CompactFunc(s, func(a, b E) bool { return a == b })
}

func CompactFunc[S ~[]E, E any](s S, eq func(E, E) bool) S {
	if len(s) == 0 {
		return s
	}
	n := 1
	for i := 1; i < len(s); i++ {
		if !eq(s[i-1], s[i]) {
			s[n] = s[i]
			n++
		}
	}
	clear(s[n:])
	return s[:n]
}

func BinarySearch[S ~[]E, E cmp.Ordered](s S, target E) (int, bool) {
	return BinarySearchFunc(s, target, cmp.Compare[E])
}

func BinarySearchFunc[S ~[]E, E, T any](s S, target T, compare func(E, T) int) (int, bool) {
	lo, hi := 0, len(s)
	for lo < hi {
		m := lo + (hi-lo)/2
		if compare(s[m], target) < 0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo, lo < len(s) && compare(s[lo], target) == 0
}

func Values[S ~[]E, E any](s S) iter.Seq[E] {
	return func(yield func(E) bool) {
		for _, v := range s {
			if !yield(v) {
				return
			}
		}
	}
}

func Chunk[S ~[]E, E any](s S, n int) iter.Seq[S] {
	if n < 1 {
		panic("slices.Chunk: size must be positive")
	}
	return func(yield func(S) bool) {
		for tail := s; len(tail) > 0; {
			k := min(n, len(tail))
			if !yield(tail[:k:k]) {
				return
			}
			tail = tail[k:]
		}
	}
}

func Backward[S ~[]E, E any](s S) iter.Seq2[int, E] {
	return func(yield func(int, E) bool) {
		for i := len(s) - 1; i >= 0; i-- {
			if !yield(i, s[i]) {
				return
			}
		}
	}
}

func All[S ~[]E, E any](s S) iter.Seq2[int, E] {
	return func(yield func(int, E) bool) {
		for i, v := range s {
			if !yield(i, v) {
				return
			}
		}
	}
}

func AppendSeq[S ~[]E, E any](s S, seq iter.Seq[E]) S {
	for v := range seq {
		s = append(s, v)
	}
	return s
}

func Collect[E any](seq iter.Seq[E]) []E { return AppendSeq([]E(nil), seq) }

func Sorted[E cmp.Ordered](seq iter.Seq[E]) []E { return SortedFunc(seq, cmp.Compare[E]) }

func SortedFunc[E any](seq iter.Seq[E], compare func(E, E) int) []E {
	s := Collect(seq)
	SortFunc(s, compare)
	return s
}

func SortedStableFunc[E any](seq iter.Seq[E], compare func(E, E) int) []E {
	s := Collect(seq)
	SortStableFunc(s, compare)
	return s
}

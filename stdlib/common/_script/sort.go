package sort

import (
	"cmp"
	"reflect"
)

type Interface interface {
	Len() int
	Less(i, j int) bool
	Swap(i, j int)
}

type reversed struct{ Interface }

func (r reversed) Less(i, j int) bool  { return r.Interface.Less(j, i) }
func Reverse(data Interface) Interface { return reversed{data} }

func Sort(data Interface)          { order(data.Len(), data.Less, data.Swap, false) }
func Stable(data Interface)        { order(data.Len(), data.Less, data.Swap, true) }
func IsSorted(data Interface) bool { return sorted(data.Len(), data.Less) }

func Slice(x any, less func(i, j int) bool) {
	order(reflect.ValueOf(x).Len(), less, reflect.Swapper(x), false)
}
func SliceStable(x any, less func(i, j int) bool) {
	order(reflect.ValueOf(x).Len(), less, reflect.Swapper(x), true)
}
func SliceIsSorted(x any, less func(i, j int) bool) bool {
	return sorted(reflect.ValueOf(x).Len(), less)
}

func sorted(n int, less func(i, j int) bool) bool {
	for i := n - 1; i > 0; i-- {
		if less(i, i-1) {
			return false
		}
	}
	return true
}

// Heap sorting uses the caller's comparison and swap operations, including
// those of script-only types. Ties in a stable sort follow original positions.
func order(n int, less func(i, j int) bool, swap func(i, j int), stable bool) {
	if stable && n > 1 {
		pos := make([]int, n)
		for i := range pos {
			pos[i] = i
		}
		before, exchange := less, swap
		less = func(i, j int) bool { return before(i, j) || pos[i] < pos[j] && !before(j, i) }
		swap = func(i, j int) {
			exchange(i, j)
			pos[i], pos[j] = pos[j], pos[i]
		}
	}
	sift := func(root, end int) {
		for root < end/2 {
			child := 2*root + 1
			if child+1 < end && less(child, child+1) {
				child++
			}
			if !less(root, child) {
				break
			}
			swap(root, child)
			root = child
		}
	}
	for i := n / 2; i > 0; i-- {
		sift(i-1, n)
	}
	for end := n - 1; end > 0; end-- {
		swap(0, end)
		sift(0, end)
	}
}

type IntSlice []int

func (s IntSlice) Len() int           { return len(s) }
func (s IntSlice) Less(i, j int) bool { return s[i] < s[j] }
func (s IntSlice) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s IntSlice) Sort()              { Ints(s) }
func (s IntSlice) Search(x int) int   { return SearchInts(s, x) }

type StringSlice []string

func (s StringSlice) Len() int            { return len(s) }
func (s StringSlice) Less(i, j int) bool  { return s[i] < s[j] }
func (s StringSlice) Swap(i, j int)       { s[i], s[j] = s[j], s[i] }
func (s StringSlice) Sort()               { Strings(s) }
func (s StringSlice) Search(x string) int { return SearchStrings(s, x) }

type Float64Slice []float64

func (s Float64Slice) Len() int             { return len(s) }
func (s Float64Slice) Less(i, j int) bool   { return cmp.Less(s[i], s[j]) }
func (s Float64Slice) Swap(i, j int)        { s[i], s[j] = s[j], s[i] }
func (s Float64Slice) Sort()                { Float64s(s) }
func (s Float64Slice) Search(x float64) int { return SearchFloat64s(s, x) }

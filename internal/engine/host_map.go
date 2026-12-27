//go:build !ixgo2_noreflect

package engine

import (
	"reflect"
	"unsafe"
)

// One detached table per distinct script map. Rows still point at the
// script's backing arrays, including when the same map is passed twice.
type borrowedMaps struct {
	first borrowedMap
	rest  map[uintptr]borrowedMap
}

type borrowedMap struct {
	src scriptMap
	dst reflect.Value
}

// The first distinct map needs no alias index.
func (b *borrowedMaps) arg(src scriptMap, typ reflect.Type, elem Kind) reflect.Value {
	if src == nil {
		return reflect.Zero(typ)
	}
	if b.first.src == nil {
		b.first = borrowMap(src, typ, elem)
		return b.first.dst
	}
	id := reflect.ValueOf(src).Pointer()
	if reflect.ValueOf(b.first.src).Pointer() == id {
		return b.first.dst
	}
	if old, ok := b.rest[id]; ok {
		return old.dst
	}
	m := borrowMap(src, typ, elem)
	if b.rest == nil {
		b.rest = make(map[uintptr]borrowedMap)
	}
	b.rest[id] = m
	return m.dst
}

func (b *borrowedMaps) commit() {
	if b.first.src == nil {
		return
	}
	b.first.commit()
	for _, m := range b.rest {
		m.commit()
	}
}

func borrowMap(src scriptMap, typ reflect.Type, elem Kind) borrowedMap {
	m := borrowedMap{src, reflect.MakeMapWithSize(typ, len(src))}
	if !m.transferRows(rowsToHost) {
		src.fillSnapshot(m.dst, elem)
	}
	return m
}

func (m borrowedMap) commit() {
	n := m.dst.Len()
	if n > MaxElements {
		panic("map length exceeds limit")
	}
	if m.transferRows(rowsToScript) || m.commitSparseRows(n) {
		return
	}
	// Reuse each lookup for write-back. Keep surviving entries in place:
	// a script range over this map may still be active.
	for k := range m.src {
		if v := m.dst.MapIndex(reflect.ValueOf(k)); v.IsValid() {
			m.src[k] = Slot{X: v.Interface()}
		} else {
			delete(m.src, k)
		}
	}
	// Check size after deleting missing keys to catch equal-size swaps.
	if len(m.src) == n {
		return
	}
	it := m.dst.MapRange()
	for len(m.src) < n && it.Next() {
		k := it.Key().Interface()
		if _, ok := m.src[k]; !ok {
			m.src[k] = Slot{X: it.Value().Interface()}
		}
	}
}

// Reuse two scratch values instead of boxing every key and slice. If more
// than one row changed, fall back before mutating src so bulk edits keep
// the single-pass write-back above. Element edits are already shared.
func (m borrowedMap) commitSparseRows(n int) bool {
	t := m.dst.Type()
	if n <= 2 || n != len(m.src) || t.Elem().Kind() != reflect.Slice {
		return false
	}
	lookup := rowLookups[t.Key().Kind()]
	if lookup == nil {
		return false
	}
	key, row := reflect.New(t.Key()), reflect.New(t.Elem()).Elem()
	ptr, target := key.Interface(), key.Elem()
	var changed, value any
	for it := m.dst.MapRange(); it.Next(); {
		target.SetIterKey(it)
		row.SetIterValue(it)
		old, ok := lookup(m.src, ptr)
		if ok && sameRow(old, row) {
			continue
		}
		if changed != nil {
			return false
		}
		changed, value = target.Interface(), row.Interface()
	}
	if changed == nil {
		return true
	}
	// Same size and a single new key imply exactly one deletion.
	if _, ok := m.src[changed]; !ok {
		for k := range m.src {
			if !m.dst.MapIndex(reflect.ValueOf(k)).IsValid() {
				delete(m.src, k)
				break
			}
		}
	}
	m.src[changed] = Slot{X: value}
	return true
}

func sameRow(x any, row reflect.Value) bool {
	if x == nil {
		return row.IsNil()
	}
	old := reflect.ValueOf(x)
	return old.Len() == row.Len() && old.Cap() == row.Cap() && old.Pointer() == row.Pointer()
}

// Only the lookup needs to know the concrete key. The row comparison
// works across all scalar slice types. A bool map has at most two keys.
var rowLookups = [reflect.String + 1]func(scriptMap, any) (any, bool){
	reflect.Int: lookupRow[int], reflect.Uint: lookupRow[uint],
	reflect.Int8: lookupRow[int8], reflect.Uint8: lookupRow[uint8],
	reflect.Int16: lookupRow[int16], reflect.Uint16: lookupRow[uint16],
	reflect.Int32: lookupRow[int32], reflect.Uint32: lookupRow[uint32],
	reflect.Int64: lookupRow[int64], reflect.Uint64: lookupRow[uint64],
	reflect.Uintptr: lookupRow[uintptr], reflect.String: lookupRow[string],
}

func lookupRow[K comparable](m scriptMap, key any) (any, bool) {
	row, ok := m[*key.(*K)]
	return row.X, ok
}

type rowDirection uint8

const (
	rowsToHost rowDirection = iota
	rowsToScript
)

// Use the same scalar slice layouts as direct sequence operations for
// int and string keys. Other borrowed shapes keep the reflected path.
func (m borrowedMap) transferRows(dir rowDirection) bool {
	dst := m.dst.Interface()
	return transferRowsForKey[int](m.src, dst, dir) || transferRowsForKey[string](m.src, dst, dir)
}

func transferRowsForKey[K comparable](src scriptMap, dst any, dir rowDirection) bool {
	switch rows := dst.(type) {
	case map[K][]int:
		copyRows(src, rows, dir)
	case map[K][]byte:
		copyRows(src, rows, dir)
	case map[K][]string:
		copyRows(src, rows, dir)
	case map[K][]float64:
		copyRows(src, rows, dir)
	case map[K][]rune:
		copyRows(src, rows, dir)
	case map[K][]bool:
		copyRows(src, rows, dir)
	default:
		return false
	}
	return true
}

func copyRows[K comparable, T any](src scriptMap, dst map[K][]T, dir rowDirection) {
	if dir == rowsToHost {
		for k, v := range src {
			dst[k.(K)] = sliceOf[T](v.X)
		}
		return
	}
	// Replacing the whole map would invalidate a suspended script range.
	// Element edits are already shared. Only a new slice header needs a box.
	for k, v := range src {
		row, ok := dst[k.(K)]
		if !ok {
			delete(src, k)
			continue
		}
		old := sliceOf[T](v.X)
		if len(old) != len(row) || cap(old) != cap(row) || unsafe.SliceData(old) != unsafe.SliceData(row) {
			src[k] = Slot{X: row}
		}
	}
	if len(src) == len(dst) {
		return
	}
	for k, row := range dst {
		if _, ok := src[k]; !ok {
			src[k] = Slot{X: row}
		}
	}
}

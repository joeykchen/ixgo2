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
	if m.transferRows(rowsToScript) {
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

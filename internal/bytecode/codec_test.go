package bytecode

import (
	"bytes"
	"encoding/binary"
	"go/token"
	"math"
	"testing"
)

func attempt(fn func()) (err error) {
	defer catch(&err)
	fn()
	return nil
}

func TestIndexedTableLimit(t *testing.T) {
	for _, n := range []int{maxEntries, maxEntries + 1} {
		data := append(binary.AppendUvarint(nil, uint64(n+1)), make([]byte, n)...)
		var table Table[uint16]
		err := attempt(func() {
			r := newReader(data)
			for i := range ReadIndexed(r, &table) {
				ReadUnsigned(r, &table[i])
			}
			r.End()
		})
		if n == maxEntries {
			if err != nil || len(table) != n {
				t.Fatalf("valid table: len %d, %v", len(table), err)
			}
		} else if err != errLimit || table != nil {
			t.Fatal("allocated oversized table")
		}
		var ordinary []uint16
		r := newReader(data)
		for i := range ReadSlice(r, &ordinary) {
			ReadUnsigned(r, &ordinary[i])
		}
		r.End()
		if len(ordinary) != n || len(r.remaining()) != 0 {
			t.Fatal("ordinary slice", len(ordinary))
		}
	}
}

func TestDecodeLimits(t *testing.T) {
	if decodeLimit(1024) != 1<<20+64*1024 || decodeLimit(maxImageBytes) != maxDecodedBytes {
		t.Fatal("unexpected image expansion bound")
	}
	// Reserve logical storage before reading any of the zero masks.
	type wide struct{ Data [2048]byte }
	var rows []wide
	data := append(binary.AppendUvarint(nil, 1025), make([]byte, 1024)...)
	if err := attempt(func() { ReadSlice(newReader(data), &rows) }); err != errLimit || rows != nil {
		t.Fatalf("expanded records %v", err)
	}
	// The image and position records must share the remaining node and byte budgets.
	for _, limit := range []struct {
		bytes uintptr
		nodes int
		ok    bool
	}{{4, 3, true}, {3, 3, false}, {4, 2, false}} {
		r := newReader([]byte{2, 'i', 'x', 1, 3, 1, 2})
		r.bytesLeft, r.nodesLeft = limit.bytes, limit.nodes
		var text string
		var data []byte
		err := attempt(func() { ReadText(r, &text); ReadBool(r, new(bool)); r.Blob(&data) })
		if (err == nil) != limit.ok || !limit.ok && (err != errLimit || data != nil) {
			t.Fatalf("limits %+v: %v", limit, err)
		}
	}
}

// Go's varint writers provide the reference encoding. Mix short and long
// values in a single stream so each read must leave the next one intact.
func TestNumberStream(t *testing.T) {
	values := []int64{0, 1, -1, -64, 63, 64, -65, 127, 128, 16383, 16384, math.MinInt64, math.MaxInt64}
	var data []byte
	for _, n := range values {
		data = binary.AppendUvarint(data, uint64(n))
		data = binary.AppendVarint(data, n)
	}
	r := newReader(data)
	for _, want := range values {
		if u, n := r.number(), r.signedNumber(); u != uint64(want) || n != want {
			t.Fatalf("decoded %d, %d for %d", u, n, want)
		}
	}
	if len(r.remaining()) != 0 {
		t.Fatalf("%d bytes remain", len(r.remaining()))
	}
}

func TestInvalidEncoding(t *testing.T) {
	for _, test := range []struct {
		name string
		data []byte
		read func(*Reader)
	}{
		{"unsigned", binary.AppendUvarint(nil, 256), func(c *Reader) { ReadUnsigned(c, new(uint8)) }},
		{"signed", binary.AppendVarint(nil, -129), func(c *Reader) { ReadSigned(c, new(int8)) }},
		{"mask", []byte{4}, func(c *Reader) { c.Record(3) }},
		{"pointer", []byte{2}, func(c *Reader) { ReadPointer(c, new(*int)) }},
		{"bool", []byte{2}, func(c *Reader) { ReadBool(c, new(bool)) }},
		{"text", []byte{2, 'x'}, func(c *Reader) { ReadText(c, new(string)) }},
		{"instruction", []byte{2, 0}, func(c *Reader) { ReadInstructions(c, new([]instruction[uint16]), nil, 0) }},
		{"positions", []byte{2, 1}, func(c *Reader) { c.Positions(new([]token.Pos), nil, 0) }},
		{"truncated delta", []byte{2, 128}, func(c *Reader) { c.Positions(new([]token.Pos), nil, 0) }},
		{"positions overflow", binary.AppendVarint(binary.AppendVarint([]byte{3}, math.MaxInt), 1), func(c *Reader) { c.Positions(new([]token.Pos), nil, 0) }},
		{"varint", []byte{128}, func(c *Reader) { ReadSigned(c, new(int)) }},
	} {
		if err := attempt(func() { test.read(newReader(test.data)) }); err != errData {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}

func TestImageDepth(t *testing.T) {
	r := newReader([]byte{0, 0})
	for range maxDepth {
		r.Begin()
	}
	// A scalar at the limit is valid. An empty record has no child
	// visits, so it must be rejected as soon as it opens another level.
	ReadSigned(r, new(int))
	if err := attempt(func() { r.Record(0); r.End() }); err != errLimit {
		t.Fatalf("empty record at depth %d: %v", maxDepth+1, err)
	}
}

func TestOrdinarySliceStorage(t *testing.T) {
	type ids []uint16
	data := []byte{0, 1, 2, 42}
	w := newWriter()
	w.bytesLeft = 2
	for _, x := range []ids{nil, {}, {42}} {
		for i := range WriteSlice(w, &x) {
			WriteUnsigned(w, &x[i])
		}
		w.End()
	}
	if !bytes.Equal(w.data, data) || w.bytesLeft != 0 {
		t.Fatalf("encoded %x with %d bytes left", w.data, w.bytesLeft)
	}
	if err := attempt(func() { WriteSlice(w, &ids{7}) }); err != errLimit || !bytes.Equal(w.data, append(data, 2)) {
		t.Fatalf("over budget: wrote %x, got %v", w.data, err)
	}

	r := newReader(data)
	read := func(x ids) ids {
		for i := range ReadSlice(r, &x) {
			ReadUnsigned(r, &x[i])
		}
		r.End()
		return x
	}
	absent, empty := read(nil), read(nil)
	if absent != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("nil and empty slices: %#v, %#v", absent, empty)
	}
	old := ids{7}
	if got := read(old[:0]); len(got) != 1 || got[0] != 42 || old[0] != 7 {
		t.Fatalf("decoded %v with original storage %v", got, old)
	}
}

func TestIndexedReuse(t *testing.T) {
	table := make(Table[uint16], 0, 4)
	first := &table[:1][0]
	data := []byte{3, 1, 2}
	r := newReader(data)
	for i := range ReadIndexed(r, &table) {
		ReadUnsigned(r, &table[i])
	}
	r.End()
	if len(table) != 2 || &table[0] != first || table[0] != 1 || table[1] != 2 {
		t.Fatal(table)
	}
	clear(table)
	table = table[:0]
	r = newReader(data)
	r.bytesLeft = 3
	if err := attempt(func() { ReadIndexed(r, &table) }); err != errLimit {
		t.Fatal("reused table escaped the memory budget", err)
	}
}

func TestBlockBudget(t *testing.T) {
	var block Block[uint16]
	var row []uint16
	r := newReader([]byte{2, 1, 1, 'a', 2, 2})
	r.bytesLeft = 4
	for i := range ReadBlock(r, &row, &block, 2) {
		ReadUnsigned(r, &row[i])
	}
	r.End()
	if len(block) != 1 || row[0] != 1 || cap(row) != 1 {
		t.Fatal("missing bounded window", row, block)
	}
	// The intervening field consumes one of the two remaining bytes.
	ReadText(r, new(string))
	if err := attempt(func() { ReadBlock(r, &row, &block, 1) }); err != errLimit || len(block) != 1 {
		t.Fatalf("unused window bypassed the byte budget: %v", err)
	}
}

func TestPackedBudget(t *testing.T) {
	code := []instruction[uint16]{{Op: 1}}
	positions := []token.Pos{4, 2}
	w := newWriter()
	w.nodesLeft = 5
	WriteInstructions(w, &code)
	w.Positions(&positions)
	r := newReader(w.data)
	r.nodesLeft = 5
	ReadInstructions(r, new([]instruction[uint16]), nil, 0)
	r.Positions(new([]token.Pos), nil, 0)
	if w.nodesLeft != 0 || r.nodesLeft != 0 || w.depth != 0 || r.depth != 0 {
		t.Fatalf("packed traversal: writer %+v, reader %+v", w.budget, r.budget)
	}

	r = newReader(w.data)
	w = newWriter()
	r.nodesLeft, w.nodesLeft = 1, 1
	if err := attempt(func() { ReadInstructions(r, new([]instruction[uint16]), nil, 0) }); err != errLimit {
		t.Fatalf("read beyond node budget: %v", err)
	}
	if err := attempt(func() { WriteInstructions(w, &code) }); err != errLimit {
		t.Fatalf("write beyond node budget: %v", err)
	}
}

func TestRepeatedText(t *testing.T) {
	type signature string
	name, sig := "Step", signature("func(int) int")
	const pairs = 16
	w := newWriter()
	for range pairs {
		WriteText(w, &name)
		WriteText(w, &sig)
	}
	var got string
	var typ signature
	n := testing.AllocsPerRun(10, func() {
		r := newReader(w.data)
		r.bytesLeft = uintptr(pairs * (len(name) + len(sig)))
		for range pairs {
			ReadText(r, &got)
			ReadText(r, &typ)
		}
		if r.bytesLeft != 0 || len(r.remaining()) != 0 {
			t.Fatal("repeated text did not consume its full budget")
		}
	})
	clear(w.data)
	if got != name || typ != sig || n > 2 {
		t.Fatalf("decoded %q %q with %g allocations", got, typ, n)
	}
}

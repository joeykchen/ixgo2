package bytecode

import (
	"bytes"
	"go/constant"
	"go/token"
	"math"
	"reflect"
	"strconv"
	"testing"
)

func TestImageWireLayout(t *testing.T) {
	// Real generated record traversal with the same mask, signedness and
	// string/slice encodings as the original position table.
	img := &FileIndex{Base: 5, Files: []SourceFile{{Name: "a", Base: 1, Size: 3}}}
	w := newWriter()
	EncodeFileIndex(w, img)
	if want := []byte{3, 10, 2, 7, 1, 'a', 2, 6}; !bytes.Equal(w.data, want) {
		t.Fatalf("file table %x, want %x", w.data, want)
	}
	data, err := Marshal(FileIndex{Base: 1}, img, EncodeFileIndex)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte{'I', 'X', 'G', '1', '0', strconv.IntSize}) {
		t.Fatalf("version %x", data[:len(Signature)])
	}
	var got FileIndex
	if _, err := Unmarshal(data, &got, DecodeFileIndex); err != nil || !reflect.DeepEqual(*img, got) {
		t.Fatalf("round trip: %#v, %v", got, err)
	}
	for _, i := range []int{0, 3, 4, 5, HeaderSize - 1, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[i] ^= 1
		if _, err := Unmarshal(bad, new(FileIndex), DecodeFileIndex); err == nil {
			t.Errorf("accepted changed byte %d", i)
		}
	}
}

func TestImageBinaryLayout(t *testing.T) {
	code := []instruction[uint16]{{Op: 518, D: 0x0304, A: 0x0506, B: 0x0708}}
	w := newWriter()
	WriteInstructions(w, &code)
	if !bytes.Equal(w.data, []byte{2, 6, 2, 4, 3, 6, 5, 8, 7}) {
		t.Fatalf("instruction block %x", w.data)
	}
	positions := []token.Pos{100, 0, 1, 1, math.MaxInt, 4}
	w.Positions(&positions)
	src := []byte{0, 1, 2}
	w.Blob(&src)
	w.Blob(&[]byte{})
	w.Blob(new([]byte))
	r := newReader(w.data)
	var got []instruction[uint16]
	var pos []token.Pos
	var data, empty, missing []byte
	ReadInstructions(r, &got, nil, 0)
	r.Positions(&pos, nil, 0)
	r.Blob(&data)
	r.Blob(&empty)
	r.Blob(&missing)
	clear(w.data)
	if len(r.remaining()) != 0 || !reflect.DeepEqual(got, code) || !reflect.DeepEqual(pos, positions) || !bytes.Equal(data, src) || empty == nil || missing != nil {
		t.Fatal("packed data did not round trip independently")
	}
}

func TestEncodingLimits(t *testing.T) {
	for _, fn := range []func(*Writer){
		func(c *Writer) { WriteInstructions(c, new(make([]instruction[uint16], maxEntries+1))) },
		func(c *Writer) { c.Positions(new(make([]token.Pos, maxEntries+1))) },
		func(c *Writer) { WriteIndexed(c, new(make(Table[uint16], maxEntries+1))) },
		func(c *Writer) {
			for range maxDepth + 1 {
				c.Begin()
			}
		},
		func(c *Writer) { c.bytesLeft = 1; WritePointer(c, new(new(uint64))) },
	} {
		if err := attempt(func() { fn(newWriter()) }); err != errLimit {
			t.Fatalf("encoding: %v", err)
		}
	}
	w := newWriter()
	w.nodesLeft = 0
	if err := attempt(func() { WriteText(w, new(string)) }); err != errLimit {
		t.Fatalf("node budget: %v", err)
	}
	w = newWriter()
	w.data = make([]byte, 1)
	if err := attempt(func() { w.grow(maxImageBytes) }); err != errLimit {
		t.Fatalf("payload budget: %v", err)
	}
}

func TestConstant(t *testing.T) {
	value := constant.BinaryOp(constant.MakeInt64(2), token.ADD, constant.MakeImag(constant.MakeFloat64(0.5)))
	if v, err := EncodeConstant(value).Decode("z"); err != nil || v.ExactString() != value.ExactString() {
		t.Fatalf("constant %v, %v", v, err)
	}
	for _, v := range []Constant{nil, {{constant.Bool, "no"}}, {{constant.Int, "1.0"}}, {{constant.String, "no"}}, {{constant.Float, "1/0"}}, {{constant.Bool, "true"}, {constant.Float, "1"}}} {
		if _, err := v.Decode("x"); err == nil {
			t.Fatalf("accepted %v", v)
		}
	}
}

func BenchmarkWriterRecordGrowth(b *testing.B) {
	for _, n := range []int{64, 512, 4096, 32768} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w := newWriter()
				w.data = make([]byte, HeaderSize, 512)
				for i := 0; i < n; i++ {
					w.number(uint64(i))
				}
			}
		})
	}
}

func TestWriterGrowthPreservesRecords(t *testing.T) {
	w := newWriter()
	w.data = make([]byte, HeaderSize, 512)
	for i := range 8192 {
		w.number(uint64(i))
	}
	if len(w.data) <= 512 || cap(w.data) < len(w.data) {
		t.Fatalf("invalid growth: len=%d cap=%d", len(w.data), cap(w.data))
	}
	r := newReader(w.data[HeaderSize:])
	for i := range 8192 {
		if got := r.number(); got != uint64(i) {
			t.Fatalf("record %d = %d", i, got)
		}
	}
	if len(r.remaining()) != 0 {
		t.Fatalf("trailing data: %d", len(r.remaining()))
	}
}

func TestImageEntryTables(t *testing.T) {
	callbacks := map[string]int{"func()": 1, "func(int)": 2}
	if ids, err := CallbackIDs(Entries(callbacks)); err != nil || !reflect.DeepEqual(ids, callbacks) {
		t.Fatal(ids, err)
	}
	for _, rows := range [][]Entry[int]{
		{{"", 1}}, {{"f", 0}}, {{"f", -1}}, {{"f", 1}, {"f", 2}},
	} {
		if _, err := CallbackIDs(rows); err == nil {
			t.Errorf("accepted callback table %v", rows)
		}
	}
	files := map[string]string{"x/y": "z", "empty": ""}
	if got, err := EmbeddedFiles(Entries(files)); err != nil || !reflect.DeepEqual(got, files) {
		t.Fatal(got, err)
	}
	for _, rows := range [][]Entry[string]{
		{{Key: "."}}, {{Key: "../x"}}, {{Key: "y"}, {Key: "x"}}, {{Key: "x"}, {Key: "x"}},
	} {
		if _, err := EmbeddedFiles(rows); err == nil {
			t.Errorf("accepted file table %v", rows)
		}
	}
}

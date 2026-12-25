// Package bytecode encodes trusted register program images.
package bytecode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"go/token"
	"strconv"
)

// The writer and reader share one schema. Bump Version for incompatible
// changes to record layouts or wire instructions and rebuild cached images.
const (
	Version    = 2
	Signature  = "IXG2" + string(rune(Version)) + string(rune(strconv.IntSize))
	HeaderSize = len(Signature) + sha256.Size
)

type Encoder interface{ Encode(*Writer) }
type Decoder interface{ Decode(*Reader) }

// Marshal writes the header, source positions and program in one buffer.
func Marshal(idx FileIndex, img Encoder) (data []byte, err error) {
	defer catch(&err)
	w := newWriter()
	w.data = make([]byte, HeaderSize, 512)
	idx.Encode(w)
	img.Encode(w)
	if len(w.data) > maxImageBytes {
		return nil, errLimit
	}
	// Only now do we know the exact budget a reader will get.
	if maxDecodedBytes-w.bytesLeft > decodeLimit(len(w.data)) {
		return nil, errLimit
	}
	copy(w.data, Signature)
	sum := sha256.Sum256(w.data[HeaderSize:])
	copy(w.data[len(Signature):], sum[:])
	return w.data, nil
}

// Unmarshal reads into an empty image, detaching it from data. The
// checksum detects damaged cache entries. Only load trusted bytecode.
func Unmarshal(data []byte, img Decoder) (files *token.FileSet, err error) {
	defer catch(&err)
	if len(data) > maxImageBytes {
		return nil, errLimit
	}
	if len(data) <= HeaderSize {
		return nil, errors.New("ixgo2: incomplete bytecode header")
	}
	if !bytes.HasPrefix(data, []byte(Signature)) {
		return nil, errors.New("ixgo2: incompatible bytecode header")
	}
	r := newReader(data[HeaderSize:])
	sum := sha256.Sum256(r.data)
	if !bytes.Equal(data[len(Signature):HeaderSize], sum[:]) {
		return nil, errors.New("ixgo2: bytecode checksum mismatch")
	}
	var idx FileIndex
	idx.Decode(r)
	img.Decode(r)
	if len(r.data) != 0 {
		return nil, errors.New("ixgo2: trailing bytecode")
	}
	return idx.restore()
}

// Package bytecode encodes trusted register program images.
package bytecode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/token"
	"strconv"
)

// The writer and reader share one schema. Bump Version for incompatible
// changes to record layouts or wire instructions and rebuild cached images.
const Version = 1

// Each part of the signature occupies one byte even for versions above 127.
var signature = [...]byte{'I', 'X', 'G', Version, strconv.IntSize}

const HeaderSize = len(signature) + sha256.Size

// ImageID identifies the declared image. Decoding still verifies the body.
func ImageID(data []byte) string {
	if len(data) < HeaderSize {
		return ""
	}
	return hex.EncodeToString(data[:HeaderSize])
}

// Marshal writes the header, source positions and program in one buffer.
func Marshal[T any](idx FileIndex, img *T, encode func(*Writer, *T)) (data []byte, err error) {
	defer catch(&err)
	w := newWriter()
	w.data = make([]byte, HeaderSize, 512)
	EncodeFileIndex(w, &idx)
	encode(w, img)
	if len(w.data) > maxImageBytes {
		return nil, errLimit
	}
	// Only now do we know the exact budget a reader will get.
	if maxDecodedBytes-w.bytesLeft > decodeLimit(len(w.data)) {
		return nil, errLimit
	}
	WriteHeader(w.data)
	return w.data, nil
}

// WriteHeader fills the space reserved at the start of a complete image.
func WriteHeader(data []byte) {
	copy(data, signature[:])
	sum := sha256.Sum256(data[HeaderSize:])
	copy(data[len(signature):HeaderSize], sum[:])
}

// Unmarshal reads into an empty image, detaching it from data. The
// checksum detects damaged cache entries. Only load trusted bytecode.
func Unmarshal[T any](data []byte, img *T, decode func(*Reader, *T)) (files *token.FileSet, err error) {
	defer catch(&err)
	if len(data) > maxImageBytes {
		return nil, errLimit
	}
	if len(data) <= HeaderSize {
		return nil, errors.New("ixgo2: incomplete bytecode header")
	}
	if !bytes.Equal(data[:len(signature)], signature[:]) {
		return nil, errors.New("ixgo2: incompatible bytecode header. Rebuild and republish from source with a matching compiler")
	}
	r := newReader(data[HeaderSize:])
	sum := sha256.Sum256(r.data)
	if !bytes.Equal(data[len(signature):HeaderSize], sum[:]) {
		return nil, errors.New("ixgo2: bytecode checksum mismatch")
	}
	var idx FileIndex
	DecodeFileIndex(r, &idx)
	decode(r, img)
	if len(r.remaining()) != 0 {
		return nil, errors.New("ixgo2: trailing bytecode")
	}
	return idx.restore()
}

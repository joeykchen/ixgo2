// Package bytecode encodes trusted register program images.
package bytecode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/token"
	"strconv"
)

// The writer and reader share one schema. Bump Version for incompatible
// changes to record layouts or wire instructions and rebuild cached images.
const (
	Version    = 10
	magic      = "IXG"
	Signature  = magic + string('0'+Version/10) + string('0'+Version%10) + string(rune(strconv.IntSize))
	HeaderSize = len(Signature) + sha256.Size
)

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
	copy(w.data, Signature)
	sum := sha256.Sum256(w.data[HeaderSize:])
	copy(w.data[len(Signature):], sum[:])
	return w.data, nil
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
	if HeaderVersion(data) == 0 {
		return nil, incompatibleHeader(data)
	}
	r := newReader(data[HeaderSize:])
	sum := sha256.Sum256(r.data)
	if !bytes.Equal(data[len(Signature):HeaderSize], sum[:]) {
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

// HeaderVersion identifies the current signature including the word size.
// It returns zero for an unknown signature without checking the body.
func HeaderVersion(data []byte) int {
	if len(data) >= len(Signature) && string(data[:len(Signature)]) == Signature {
		return Version
	}
	return 0
}

func incompatibleHeader(data []byte) error {
	const message = "ixgo2: incompatible bytecode header"
	// Read a previous version only to diagnose stale images. The native
	// word size following the version is never an ASCII digit.
	if string(data[:len(magic)]) == magic {
		digits := data[len(magic) : len(Signature)-1]
		if digits[1] < '0' || digits[1] > '9' {
			digits = digits[:1]
		}
		if got, err := strconv.Atoi(string(digits)); err == nil && got >= 0 && got != Version {
			return fmt.Errorf("%s (got IXG%d, expected IXG%d). Rebuild and republish from source with a matching compiler", message, got, Version)
		}
	}
	return errors.New(message)
}

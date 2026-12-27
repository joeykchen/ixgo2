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
	Version = 7
	// ClassVersion adds immutable class metadata to the image record. Ordinary
	// programs continue to use Version so their bytes remain stable.
	ClassVersion = 8
	magic        = "IXG" + string('0'+Version)
	Signature    = magic + string(rune(strconv.IntSize))
	HeaderSize   = len(Signature) + sha256.Size
)

// Marshal writes the header, source positions and program in one buffer.
func Marshal[T any](idx FileIndex, img *T, encode func(*Writer, *T)) (data []byte, err error) {
	return marshal(Version, idx, img, encode)
}

// MarshalVersion writes the requested compatible image schema. Version 8 is
// reserved for class-aware images and has the same header width as v7.
func MarshalVersion[T any](version int, idx FileIndex, img *T, encode func(*Writer, *T)) (data []byte, err error) {
	if version != Version && version != ClassVersion {
		return nil, fmt.Errorf("ixgo2: unsupported bytecode version %d", version)
	}
	return marshal(version, idx, img, encode)
}

func marshal[T any](version int, idx FileIndex, img *T, encode func(*Writer, *T)) (data []byte, err error) {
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
	copy(w.data, signature(version))
	sum := sha256.Sum256(w.data[HeaderSize:])
	copy(w.data[len(Signature):], sum[:])
	return w.data, nil
}

// Unmarshal reads into an empty image, detaching it from data. The
// checksum detects damaged cache entries. Only load trusted bytecode.
func Unmarshal[T any](data []byte, img *T, decode func(*Reader, *T)) (files *token.FileSet, err error) {
	return unmarshal(data, img, decode, Version)
}

// UnmarshalVersioned accepts the stable base image and the class-aware image.
// Callers that need strict v7 behavior should use Unmarshal.
func UnmarshalVersioned[T any](data []byte, img *T, decode func(*Reader, *T)) (files *token.FileSet, err error) {
	return unmarshal(data, img, decode, Version, ClassVersion)
}

func unmarshal[T any](data []byte, img *T, decode func(*Reader, *T), versions ...int) (files *token.FileSet, err error) {
	defer catch(&err)
	if len(data) > maxImageBytes {
		return nil, errLimit
	}
	if len(data) <= HeaderSize {
		return nil, errors.New("ixgo2: incomplete bytecode header")
	}
	version := 0
	for _, candidate := range versions {
		if bytes.HasPrefix(data, []byte(signature(candidate))) {
			version = candidate
			break
		}
	}
	if version == 0 {
		const message = "ixgo2: incompatible bytecode header"
		// Older formats used different fields after the four-byte magic.
		got := string(data[:len(magic)])
		if got != magic && got[:3] == magic[:3] && '0' <= got[3] && got[3] <= '9' {
			return nil, fmt.Errorf("%s (got %s, expected %s). Rebuild and republish from source with a matching compiler", message, got, magic)
		}
		return nil, errors.New(message)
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

func signature(version int) string {
	return "IXG" + string(rune('0'+version)) + string(rune(strconv.IntSize))
}

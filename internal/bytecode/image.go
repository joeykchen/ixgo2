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
	ClassVersion   = 8
	magic          = "IXG"
	wordSize       = string(rune(strconv.IntSize))
	Signature      = magic + string('0'+Version) + wordSize
	classSignature = magic + string('0'+ClassVersion) + wordSize
	HeaderSize     = len(Signature) + sha256.Size
)

// Marshal writes the header, source positions and program in one buffer.
func Marshal[T any](idx FileIndex, img *T, encode func(*Writer, *T)) (data []byte, err error) {
	return MarshalVersion(Version, idx, img, encode)
}

// MarshalVersion writes the requested compatible image schema. Version 8 is
// reserved for class-aware images and has the same header width as v7.
func MarshalVersion[T any](version int, idx FileIndex, img *T, encode func(*Writer, *T)) (data []byte, err error) {
	sig := signature(version)
	if sig == "" {
		return nil, fmt.Errorf("ixgo2: unsupported bytecode version %d", version)
	}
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
	copy(w.data, sig)
	sum := sha256.Sum256(w.data[HeaderSize:])
	copy(w.data[len(Signature):], sum[:])
	return w.data, nil
}

// Unmarshal reads into an empty image, detaching it from data. The
// checksum detects damaged cache entries. Only load trusted bytecode.
func Unmarshal[T any](data []byte, img *T, decode func(*Reader, *T)) (files *token.FileSet, err error) {
	return UnmarshalVersioned(data, img, decode, nil)
}

// HeaderVersion identifies a supported signature including the word size.
// It returns zero for an unknown signature and does not check the body.
func HeaderVersion(data []byte) int {
	if len(data) >= len(Signature) {
		v := int(data[len(magic)]) - '0'
		if string(data[:len(Signature)]) == signature(v) {
			return v
		}
	}
	return 0
}

// UnmarshalVersioned checks the decoded record against the writer's version
// rule. A nil rule accepts only the base format, before decoding any fields.
func UnmarshalVersioned[T any](data []byte, img *T, decode func(*Reader, *T), versionOf func(*T) int) (files *token.FileSet, err error) {
	defer catch(&err)
	if len(data) > maxImageBytes {
		return nil, errLimit
	}
	if len(data) <= HeaderSize {
		return nil, errors.New("ixgo2: incomplete bytecode header")
	}
	version := HeaderVersion(data)
	if version == 0 || versionOf == nil && version != Version {
		return nil, incompatibleHeader(data, Version)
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
	if versionOf != nil {
		if want := versionOf(img); version != want {
			return nil, incompatibleHeader(data, want)
		}
	}
	return idx.restore()
}

func incompatibleHeader(data []byte, want int) error {
	const message = "ixgo2: incompatible bytecode header"
	// Older formats used different fields after the four-byte magic.
	got := int(data[len(magic)]) - '0'
	if string(data[:len(magic)]) == magic && got != want && 0 <= got && got <= 9 {
		return fmt.Errorf("%s (got IXG%d, expected IXG%d). Rebuild and republish from source with a matching compiler", message, got, want)
	}
	return errors.New(message)
}

func signature(version int) string {
	switch version {
	case Version:
		return Signature
	case ClassVersion:
		return classSignature
	}
	return ""
}

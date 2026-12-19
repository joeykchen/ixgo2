package stdlib_test

import (
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestMathIntegerBounds(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "math"
	func run() bool {
		var lo int64=math.MinInt64
		var hi int64=math.MaxInt64
		var max uint64=math.MaxUint64
		return lo==minHost && hi==maxHost && max==uintHost &&
			math.MinInt==lo && math.MaxInt==hi && math.MaxUint==max &&
			math.MinInt8==-1<<7 && math.MaxInt8==1<<7-1 && math.MaxUint8==1<<8-1 &&
			math.MinInt16==-1<<15 && math.MaxInt16==1<<15-1 && math.MaxUint16==1<<16-1 &&
			math.MinInt32==-1<<31 && math.MaxInt32==1<<31-1 && math.MaxUint32==1<<32-1 &&
			math.MaxUint64+1==1<<64 && math.MinInt64==-1<<63 && math.MaxInt64==1<<63-1
	}
	`, x.Bindings{"minHost": int64(math.MinInt64), "maxHost": int64(math.MaxInt64), "uintHost": uint64(math.MaxUint64)})
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("integer limit lost precision")
	}
	if _, err := compiler.Compile("bounds.go", `package main;import "math";var signed int64=math.MaxUint64`, nil); err == nil {
		t.Fatal("accepted overflowing int64")
	}
}

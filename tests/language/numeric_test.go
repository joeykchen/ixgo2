package language_test

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestIntegerWidths(t *testing.T) {
	checkWidth(t, "int", x.Int)
	checkWidth(t, "int8", x.Int8)
	checkWidth(t, "int16", x.Int16)
	checkWidth(t, "int32", x.Rune)
	checkWidth(t, "uint", x.Uint)
	checkWidth(t, "uint8", x.Byte)
	checkWidth(t, "uint16", x.Uint16)
	checkWidth(t, "uint32", x.Uint32)
	checkWidth(t, "uintptr", x.Uintptr)
	if strconv.IntSize == 64 {
		checkWidth(t, "int64", x.Int64)
		checkWidth(t, "uint64", x.Uint64)
	}
}

func checkWidth[T int | int8 | int16 | int32 | int64 | uint | uint8 | uint16 | uint32 | uint64 | uintptr](t *testing.T, name string, box func(T) x.Value) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		src := `type N ` + name + `
  func calc(a,b N, shift uint) (N,N,N,N,N,N,N,N,N,N,N,N,bool,bool,bool,bool,float64) {
   c := a
   c >>= shift
   return a+b, a-b, a*b, a/b, a%b, a&b, a|b, a&^b, ^a, -a, a<<shift, c, a<b, a<=b, a>b, a>=b, float64(a)
  }`
		f := ixgotest.Func(t, ixgotest.Compile(t, src, nil), "calc")
		high := T(1) << (reflect.TypeFor[T]().Bits() - 1)
		for _, ab := range [][2]T{{^T(0), 3}, {1, high}, {high, ^T(0)}, {high, high}} {
			a, b := ab[0], ab[1]
			for _, shift := range []uint{1, 7, 63, ^uint(0)} {
				want := []any{a + b, a - b, a * b, a / b, a % b, a & b, a | b, a &^ b, ^a, -a, a << shift, a >> shift, a < b, a <= b, a > b, a >= b, float64(a)}
				got := ixgotest.Call(t, f, box(a), box(b), x.Uint(shift)).Interface()
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("a=%v b=%v shift=%d: got %#v, want %#v", a, b, shift, got, want)
				}
			}
		}
	})
}

func TestWideUnsigned(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("64-bit integers require a 64-bit register")
	}
	f := ixgotest.Func(t, ixgotest.Compile(t, `
 type Count uint64
 const maximum Count=18446744073709551615
 func check(v Count, f float64) bool {
  if v<2 || v<=1 || !(v>=maximum) || !(v>0) {return false}
  if v>>63!=1 || v/3!=maximum/3 || v%7!=maximum%7 {return false}
  if uint64(f)!=1<<63 || int64(v)!= -1 || int8(v)!= -1 || uint16(v)!=65535 {return false}
  v++
  if v!=0 {return false}
  for i:=range maximum {
   if i==3 {return true}
  }
  return false
 }`, nil), "check")
	if !ixgotest.Call(t, f, x.Uint64(^uint64(0)), x.Float(1<<63)).Bool() {
		t.Fatal("full-width uint64 operation lost the high bit")
	}
}

func TestIntegerFaults(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `
 func eval(n uint, d uint, shift int8) uint {return n / d >> shift}
 `, nil), "eval")
	for _, args := range [][]x.Value{{x.Uint(8), x.Uint(0), x.Int8(1)}, {x.Uint(8), x.Uint(2), x.Int8(-1)}} {
		if _, err := f.Call(args...); err == nil {
			t.Fatalf("invalid operation succeeded for %v", args)
		}
		if got := ixgotest.Call(t, f, x.Uint(8), x.Uint(2), x.Int8(1)).Uint(); got != 2 {
			t.Fatalf("restart got %v", got)
		}
	}
}

func TestFloat32(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `
 type Single float32
 func calc(a,b Single)(Single,Single,Single,Single,float64,bool){
  var x float32
  x++
  x+=16777216
  return a+b,-a,a*b,a/b,float64(x),a>b
 }`, nil), "calc")
	for _, ab := range [][2]float32{{5, 6.5}, {16777216, 1}, {1e-30, 1e-10}, {1e38, 1e38}} {
		a, b := ab[0], ab[1]
		got := ixgotest.Call(t, f, x.Float32(a), x.Float32(b)).Interface()
		want := []any{a + b, -a, a * b, a / b, float64(16777216), a > b}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("a=%v b=%v: got %#v, want %#v", a, b, got, want)
		}
	}
	if strconv.IntSize == 64 {
		f := ixgotest.Func(t, ixgotest.Compile(t, `func convert(x uint64, y float64)(float32,float32){ return float32(x),float32(y) }`, nil), "convert")
		n := uint64(1<<60 + 1<<36 + 1)
		got := ixgotest.Call(t, f, x.Uint64(n), x.Float(float64(n))).Interface()
		want := []any{float32(n), float32(float64(n))}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	}
}

func TestConstantShiftCounts(t *testing.T) {
	p := ixgotest.Compile(t, `
	func run() bool {
		const max = ^uint(0)
		x := 1
		if x<<1. != 2 || x<<(1+0i) != 2 || x<<0i != 1 { return false }
		x <<= 2.
		x >>= (1+0i)
		if x != 2 || x<<max != 0 || -x>>max != -1 { return false }
		x <<= max
		return x == 0
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

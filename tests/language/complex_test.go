package language_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestComplexArithmetic(t *testing.T) {
	checkComplex(t, "complex64", x.Complex64)
	checkComplex(t, "complex128", x.Complex128)
}

func checkComplex[T complex64 | complex128](t *testing.T, name string, box func(T) x.Value) {
	t.Run(name, func(t *testing.T) {
		f := ixgotest.Func(t, ixgotest.Compile(t, `
   type Z `+name+`
   func calc(a,b Z)(Z,Z,Z,Z,Z,Z,bool,bool){
    c:=a
    c++
    c*=b
    return a+b,a-b,a*b,a/b,-a,c,a==b,a!=b
   }`, nil), "calc")
		for _, pair := range [][2]T{{1 + 2i, 3 + 4i}, {16777216 + 16777216i, 1 + 1i}, {1.25 - 0.5i, 1.25 - 0.5i}, {1e20 - 1e20i, 1e-10 + 2e-10i}} {
			a, b := pair[0], pair[1]
			c := a
			c++
			c *= b
			want := []any{a + b, a - b, a * b, a / b, -a, c, a == b, a != b}
			got := ixgotest.Call(t, f, box(a), box(b)).Interface()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("a=%v b=%v: got %#v, want %#v", a, b, got, want)
			}
		}
	})
}

func TestComplexLiteralImage(t *testing.T) {
	const src = `func run() (complex128, complex64) {
        return -0.00000001 + 4294967296.25i, -1.5 - 2.75i
    }`
	p := ixgotest.Compile(t, src, nil)
	want := []any{complex128(-0.00000001 + 4294967296.25i), complex64(-1.5 - 2.75i)}
	for range 2 {
		p = ixgotest.Rebind(t, p, nil)
		if got := ixgotest.Run(t, p, "run").Interface(); !reflect.DeepEqual(got, want) {
			t.Fatalf("reloaded literals = %v, want %v", got, want)
		}
	}
}

func TestComplexBuiltins(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
  var count int
  func complexArgs()(float64,float64){count++;return 5,7}
  func run()(complex128,complex64,float64,float32,int){
   z:=complex(complexArgs())
   w:=complex(float32(real(z)),1)
   return z,w,imag(z),imag(w),count
  }
  func round(z complex128) complex128 {return complex128(complex64(z))}
  func construct(a,b float64) complex128{return complex(a,b)}
 `, nil))
	f := ixgotest.Bind(t, inst, "run")
	f.Budget = 1
	got, err := f.Call()
	for errors.Is(err, x.ErrBudget) {
		got, err = f.Resume()
	}
	want := []any{complex128(5 + 7i), complex64(5 + 1i), float64(7), float32(1), 1}
	if err != nil || !reflect.DeepEqual(got.Interface(), want) {
		t.Fatalf("got %#v (%v), want %#v", got.Interface(), err, want)
	}
	z := complex(16777217.0, 1.0/3.0)
	if got := ixgotest.Invoke(t, inst, "round", x.Complex128(z)).Complex128(); got != complex128(complex64(z)) {
		t.Fatalf("incorrect conversion %v", got)
	}
	c := ixgotest.Invoke(t, inst, "construct", x.Float(math.Inf(1)), x.Float(math.Copysign(0, -1))).Complex128()
	if !math.IsInf(real(c), 1) || !math.Signbit(imag(c)) {
		t.Fatalf("lost infinity or signed zero in %v", c)
	}
}

func TestComplexInterface(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
  func unpack(v any)(complex64,bool,complex128,bool) {
   a,ok:=v.(complex64)
   b,yes:=v.(complex128)
   return a,ok,b,yes
  }
  func pack(a complex64,b complex128)(any,any,bool) {
   return a+1i,any(b-2i),any(a)==any(b)
  }`, nil))
	unpack := ixgotest.Bind(t, inst, "unpack")
	for _, v := range []any{complex64(2 + 3i), complex128(2 + 3i), nil, float64(3)} {
		a, ok := v.(complex64)
		b, yes := v.(complex128)
		got := ixgotest.Call(t, unpack, x.Any(v)).Interface()
		if !reflect.DeepEqual(got, []any{a, ok, b, yes}) {
			t.Fatalf("unpack %T: %#v", v, got)
		}
	}
	got := ixgotest.Invoke(t, inst, "pack", x.Complex64(2+3i), x.Complex128(2+3i)).Interface()
	if !reflect.DeepEqual(got, []any{complex64(2 + 4i), complex128(2 + 1i), false}) {
		t.Fatalf("packed %#v", got)
	}
}

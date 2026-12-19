package language_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestTextSliceConversions(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
 type Octet byte
 type Point rune
 type Buffer []Octet
 type Points []Point
 func roundTrip(s string) (string, string, int, int, bool) {
  b, r := Buffer(s), Points(s)
  return string(b), string(r), len(b), len(r), b!=nil && r!=nil
 }
 func literals() bool {
  bytes:=[]Octet("hello")
  runes:=[]Point("世界")
  s,t:=string(bytes),string(runes)
  bytes[0],runes[1]='H','上'
  return s=="hello" && t=="世界" && string(bytes)=="Hello" && string(runes)=="世上"
 }
 `, nil))
	fn := ixgotest.Bind(t, inst, "roundTrip")
	for _, s := range []string{"", "hello", "零\x00🌃", "\xffA\xe2\x82"} {
		got := ixgotest.Call(t, fn, x.String(s)).Interface()
		want := []any{s, string([]rune(s)), len(s), len([]rune(s)), true}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v, want %#v", s, got, want)
		}
	}
	if !ixgotest.Invoke(t, inst, "literals").Bool() {
		t.Fatal("slice conversion aliased original string")
	}
	if _, err := compiler.Compile("bad.go", `package p; type Octet byte; func f(b []Octet) []byte { return b }`, nil); err == nil {
		t.Fatal("accepted implicit conversion from []Octet to []byte")
	}
}

func TestStringRange(t *testing.T) {
	fn := ixgotest.Func(t, ixgotest.Compile(t, `
 func scan(s string) ([]int, []rune, []byte, int) {
  var indices []int
  var chars []rune
  var first []byte
  for i,c:=range s {
   indices=append(indices,i)
   chars=append(chars,c)
   first=append(first,s[i])
   if i==0 {continue}
  }
  count:=0
  for range s { count++ }
  return indices,chars,first,count
 }`, nil), "scan")
	for _, s := range []string{"", "x", "界\xff🍵\xe2\x82"} {
		var indices []int
		var chars []rune
		var first []byte
		for i, c := range s {
			indices = append(indices, i)
			chars = append(chars, c)
			first = append(first, s[i])
		}
		got := ixgotest.Call(t, fn, x.String(s)).Interface()
		want := []any{indices, chars, first, len(chars)}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %#v, want %#v", s, got, want)
		}
	}
}

func TestTextSliceElements(t *testing.T) {
	fn := ixgotest.Func(t, ixgotest.Compile(t, `
 type Octet uint8
 type Point int32
 func check(n int) (byte, rune, string, string, bool) {
  var b []Octet
  var r []Point
  empty:=b==nil && nil==r && string(b)=="" && string(r)==""
  b=append(b,Octet(n))
  b[0]++
  r=make([]Point,1,3)
  r[0]='界'
  r=append(r,-1)
  r=append(r,0x110000)
  s:=""
  for _,c:=range r {s+=string(c)}
  y:=rune(2147483647)
  y++
  return byte(b[0]),y,string(r),s,empty && cap(r)==3 && b[0]==0 && byte(^b[0])==255
 }`, nil), "check")
	got := ixgotest.Call(t, fn, x.Int(511)).Interface()
	want := []any{byte(0), rune(-2147483648), "界��", "界��", true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestKeyedSliceLiteral(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `
 type Octet byte
 func values() (string, []rune) {
  a:=[]Octet{2:'z',0:'x','y'}
  return string(a),[]rune{3:'界',0:'开'}
 }`, nil), "values")
	got := ixgotest.Call(t, f).Interface()
	want := []any{"xyz", []rune{'开', 0, 0, '界'}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectSetters(t *testing.T) {
	for name, src := range map[string]string{
		"scalars": `type ID uint8
 type Row struct{ A int8; B ID; C float32; D complex64; E bool; F string }
 func run()bool{
  var r Row
  v:=reflect.ValueOf(&r).Elem()
  v.Field(0).SetInt(255)
  v.Field(1).SetUint(298)
  v.Field(2).SetFloat(16777217)
  v.Field(3).SetComplex(16777217+16777217i)
  v.Field(4).SetBool(true)
  v.Field(5).SetString("ok")
  return r.A==-1 && r.B==42 && r.C==16777216 && r.D==16777216+16777216i && r.E && r.F=="ok"
 }`,
		"bytes": `type Byte uint8
 type Data []Byte
 func run()bool{
  var s Data
  a:=[]byte{1,2}
  v:=reflect.ValueOf(&s).Elem()
  v.SetBytes(a)
  v.Index(1).SetUint(42)
  if a[1]!=42 || s[1]!=42{return false}
  v.SetBytes(nil)
  return s==nil
 }`,
		"zero interface": `func run()bool{
  var a any=42
  reflect.ValueOf(&a).Elem().SetZero()
  return a==nil
 }`,
		"zero": `type Row struct{ Name string; A [2]int; P *int }
 func run()bool{
  r:=Row{"live",[2]int{1,2},new(int)}
  a,p:=r.A[:],&r.Name
  reflect.ValueOf(&r).Elem().SetZero()
  return *p=="" && a[0]==0 && a[1]==0 && r.P==nil
 }`,
		"slice": `type Row struct{ N int }
 func run()bool{
  s:=[]Row{{1},{2},{3}}
  v:=reflect.ValueOf(&s).Elem()
  v.SetLen(1)
  v.SetCap(2)
  if len(s)!=1 || cap(s)!=2 {return false}
  p:=&s[0].N
  v.Grow(1)
  if p!=&s[0].N {return false}
  v.Grow(3)
  if len(s)!=1 || cap(s)<4 {return false}
  v.SetLen(4)
  s[0].N=42
  s[2].N=2
  return *p==1 && s[1].N==2 && s[3].N==0
 }`,
		"scalar slice": `type ID int
 func run()bool{
  var s []ID
  v:=reflect.ValueOf(&s).Elem()
  v.Grow(3)
  if len(s)!=0 || cap(s)<3 {return false}
  v.SetLen(3)
  v.Index(2).SetInt(42)
  v.SetLen(1)
  v.Grow(8)
  v.SetLen(3)
  if s[2]!=42 {return false}
  v.SetZero()
  return s==nil
 }`,
		"invalid": `type Row struct{ N int; b bool }
 func rejects(f func())(ok bool){defer func(){ok=recover()!=nil}(); f(); return}
 func run()bool{
  r:=Row{1,true}
  v:=reflect.ValueOf(&r).Elem()
  a:=[]int{1}
  s:=reflect.ValueOf(&a).Elem()
  return rejects(func(){v.Field(0).SetUint(1)}) &&
    rejects(func(){v.Field(1).SetBool(false)}) &&
    rejects(func(){reflect.ValueOf(1).SetZero()}) &&
    rejects(func(){s.SetCap(0)}) && rejects(func(){s.SetLen(2)}) &&
    rejects(func(){s.Grow(-1)}) && rejects(func(){s.Grow(1<<30)}) &&
    rejects(func(){s.SetBytes(nil)}) &&
    r.N==1 && r.b && len(a)==1 && cap(a)==1
 }`,
	} {
		t.Run(name, func(t *testing.T) {
			p := ixgotest.Compile(t, "import \"reflect\"\n"+src, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

func TestReflectSetHost(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 func run(x any) {
  v:=reflect.ValueOf(x).Elem()
  v.Field(0).SetFloat(42)
  v.Field(1).SetBool(true)
  v.Field(2).SetString("ok")
  v.Field(3).SetComplex(2+3i)
  v.Field(4).SetUint(257)
  b:=v.Field(5)
  b.SetBytes([]byte{1,2})
  b.Grow(4)
  b.SetLen(3)
  b.SetCap(3)
  b.Index(0).SetZero()
 }`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		var r struct {
			F float32
			B bool
			S string
			C complex64
			U uint8
			D []byte
		}
		ixgotest.Run(t, prog, "run", x.Any(&r))
		if r.F != 42 || !r.B || r.S != "ok" || r.C != 2+3i || r.U != 1 || len(r.D) != 3 || cap(r.D) != 3 || r.D[0] != 0 || r.D[1] != 2 {
			t.Fatalf("host write: %+v", r)
		}
	}
}

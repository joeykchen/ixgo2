package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestMapHash(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"seed", `func run() bool {
   var h maphash.Hash
   s:=h.Seed()
   if s!=h.Seed() || s==(maphash.Seed{}) || h.Size()!=8||h.BlockSize()!=128{return false}
   h.WriteString("abc")
   h.Reset()
   if h.Sum64()!=maphash.Bytes(s,nil)||h.Seed()!=s{return false}
   h.WriteByte(7)
   h.SetSeed(s)
   return h.Sum64()==maphash.String(s,"")
  }`},
		{"copy", `func run() bool {
   var h maphash.Hash
   n,err:=h.Write([]byte("a"))
   k:=h
   m,e:=h.WriteString("b")
   if n!=1||m!=1||e!=nil||err!=nil||k.WriteByte('b')!=nil{return false}
   s:=h.Seed()
   if h.Sum64()!=k.Sum64()||k.Sum64()!=maphash.String(s,"ab"){return false}
   h.WriteByte('c')
   sum:=h.Sum([]byte{7})
   return len(sum)==9&&sum[0]==7&&sum[1]==byte(h.Sum64())&&h.Sum64()==maphash.Bytes(s,[]byte("abc"))&&k.Sum64()==maphash.String(s,"ab")
  }`},
		{"comparable", `type key struct {Name string; A [2]int; Z float64}
   func run()bool {
    var h maphash.Hash
    s:=h.Seed()
    z:=0.0
    a:=key{"k",[2]int{1,2},z}
    b:=a;b.Z=-z
    var x maphash.Hasher[key]=maphash.ComparableHasher[key]{}
    x.Hash(&h,a)
    v:=h.Sum64()
    h.Reset()
    maphash.WriteComparable(&h,b)
    return x.Equal(a,b)&&v==h.Sum64()&&v==maphash.Comparable(s,b)
   }`},
		{"interface", `func run()bool {
   var h maphash.Hash
   seed:=h.Seed()
   var x any
   maphash.WriteComparable(&h,x)
   if h.Sum64()!=maphash.Comparable(seed,x){return false}
   h.Reset()
   value:=42
   a,b:=&value,&value
   maphash.WriteComparable(&h,a)
   return h.Sum64()==maphash.Comparable(seed,b)
  }`},
		{"panic", `func bad(f func())(failed bool){defer func(){failed=recover()!=nil}();f();return}
    func run()bool{
     var z maphash.Seed
     var h maphash.Hash
     return bad(func(){h.SetSeed(z)})&&bad(func(){maphash.String(z,"bad")})&&
      bad(func(){maphash.Comparable[any](h.Seed(),[]int{1})})&&
      bad(func(){maphash.WriteComparable[any](&h,[]int{1})})
    }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "hash/maphash";`+tc.body, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

func TestMapHashRejected(t *testing.T) {
	for _, expr := range []string{`maphash.Comparable(maphash.MakeSeed(),[]byte{})`, `maphash.Hash{}==maphash.Hash{}`, `maphash.MakeSeed().v`, `maphash.ComparableHasher[int]{}==maphash.ComparableHasher[int]{}`} {
		if _, err := compiler.Compile("bad.go", `package main;import "hash/maphash";var _=`+expr, nil); err == nil {
			t.Errorf("accepted %s", expr)
		}
	}
}

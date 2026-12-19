package stdlib_test

import (
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRandV2Seeded(t *testing.T) {
	p := ixgotest.Compile(t, `import "math/rand/v2"
  func run() (uint64,uint32,uint,int64,int32,int,float64,float32) {
   r:=rand.New(rand.NewPCG(42,7))
   return r.Uint64(), r.Uint32(), r.Uint(), r.Int64(), r.Int32(), r.Int(), r.Float64(), r.Float32()
  }`, nil)
	ref := rand.New(rand.NewPCG(42, 7))
	want := []any{ref.Uint64(), ref.Uint32(), ref.Uint(), ref.Int64(), ref.Int32(), ref.Int(), ref.Float64(), ref.Float32()}
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		got := ixgotest.Run(t, q, "run").Interface()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	}
}

func checkRandom(t *testing.T, body string, want any) {
	t.Helper()
	p := ixgotest.Compile(t, `import "math/rand/v2";`+body, nil)
	ixgotest.CheckRoundTrip(t, p, want)
}

func TestRandV2Bounded(t *testing.T) {
	ref := rand.New(rand.NewPCG(1, 2))
	var checksum uint64
	for range 32 {
		for _, n := range []uint64{1, 8, 19, 12345, 1<<63 + 1, ^uint64(0)} {
			checksum = checksum*257 + ref.Uint64N(n)
		}
	}
	checkRandom(t, `func run()uint64{
   r:=rand.New(rand.NewPCG(1,2))
   var sum uint64
   for range 32{
    for _,n:=range []uint64{1,8,19,12345,1<<63+1,^uint64(0)}{
     sum=sum*257+r.Uint64N(n)
    }
   }
   return sum
  }`, checksum)
}

func TestRandV2Source(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"state", `func run()bool{
    var p rand.PCG
    if p!=*rand.NewPCG(0,0){return false}
    p.Seed(4,5)
    q:=p
    return p.Uint64()==q.Uint64()&&p.Uint64()==q.Uint64()&&p==q
   }`},
		{"named", `type count uint8
   func run()bool{
    var n count=rand.N(count(5))
    return n<5&&rand.N(uintptr(7))<7&&rand.N(uint64(1)<<63+1)<1<<63+1
   }`},
		{"invalid", `func bad(f func())(s any){defer func(){s=recover()}();f();return}
   func run()bool{
    return bad(func(){rand.N(-1)})=="invalid argument to N" &&
      bad(func(){rand.IntN(0)})=="invalid argument to IntN"
   }`},
		{"retry", `type source int
   func (s *source)Uint64()uint64{*s++;if *s<4{return 0};return ^uint64(0)}
   func run()bool{var s source;return rand.New(&s).IntN(10)==9&&s==4}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkRandom(t, tc.body, true)
		})
	}
}

func TestRandV2Cancel(t *testing.T) {
	p := ixgotest.Compile(t, `import "math/rand/v2"
  type zero struct{}
  func(zero)Uint64()uint64{return 0}
  func run()int{return rand.New(zero{}).IntN(10)}`, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, q, "run")
		f.Budget = 100
		if _, err := f.Call(); err != x.ErrBudget {
			t.Fatal(err)
		}
		if _, err := f.Resume(); err != x.ErrBudget {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
}

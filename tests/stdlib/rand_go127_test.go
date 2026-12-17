//go:build go1.27

package stdlib_test

import (
	"math/rand/v2"
	"testing"
)

func TestRandV2GenericMethod(t *testing.T) {
	const src = `
  type small int8
  func run()uint64{
   r:=rand.New(rand.NewPCG(1,2))
   f:=r.N[small]
   var n small=f(124)
   return uint64(n)+uint64(r.N(uint32(32)))+r.N(uint64(1)<<63+1)
  }`
	r := rand.New(rand.NewPCG(1, 2))
	want := uint64(r.N(int8(124))) + uint64(r.N(uint32(32))) + r.N(uint64(1)<<63+1)
	checkRandom(t, src, want)
}

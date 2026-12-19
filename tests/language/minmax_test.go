package language_test

import (
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestOrderedBuiltins(t *testing.T) {
	p := ixgotest.Compile(t, `import "math"
	type U uint64
	func pair()(int,int){return 7,-4}
	func run()bool{
	    a,b:=U(0),^U(0)
	    neg:=math.Copysign(0,-1)
	    nan:=math.NaN()
	    return min(pair())==-4 && max(4,1,min(pair()))==4 &&
	        max(a,U(2),b)==b && min(b,a)==a &&
	        math.Signbit(min(0.,neg)) && !math.Signbit(max(neg,0.)) &&
	        math.IsNaN(min(nan,math.Inf(-1))) && math.IsNaN(max(math.Inf(1),nan))
	}
	func edges(a,b float32)(float32,float32){return min(b,a),max(a,b)}
	`, nil)
	i := ixgotest.New(t, p)
	if !ixgotest.Invoke(t, i, "run").Bool() {
		t.Fatal("incorrect min/max semantics")
	}
	minus := float32(math.Copysign(0, -1))
	for _, args := range [][2]float32{{0, minus}, {minus, 0}, {1, float32(math.NaN())}} {
		got := ixgotest.Invoke(t, i, "edges", x.Float32(args[0]), x.Float32(args[1])).Interface().([]any)
		for j, want := range []float32{min(args[1], args[0]), max(args[0], args[1])} {
			if math.Float32bits(got[j].(float32)) != math.Float32bits(want) {
				t.Fatalf("got %v, want %v", got[j], want)
			}
		}
	}
}

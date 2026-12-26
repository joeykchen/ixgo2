package language_test

import (
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The fixed records workload can reuse equality across the whole loop.
// Write through a slice on one side and through the array on the other.
const changingRecords = `
type Row struct { A,B,C,D,E,F,G,H float64 }
func matches(n, at int, delta float64) int {
	var a,b [16]Row
	view:=a[:]
	count:=0
	for i:=0;i<n;i++ {
		view[at].H=float64(i)
		b[at].H=float64(i)+float64(i&1)*delta
		if a==b { count++ }
	}
	return count
}
func run() bool {
	z:=0.0
	return matches(9,15,0)==9 && matches(9,0,1)==5 &&
		matches(8,15,1)==4 && matches(9,15,z/z)==0
}`

func TestChangingRecordComparisons(t *testing.T) {
	p := ixgotest.Compile(t, changingRecords, nil)
	ixgotest.CheckScheduled(t, p, true)
	ixgotest.CheckScheduled(t, ixgotest.RoundTrip(t, p), true)
}

func BenchmarkChangingRecordComparisons(b *testing.B) {
	p := ixgotest.Compile(b, changingRecords, nil)
	for _, tc := range []struct {
		name  string
		at    int
		delta float64
		want  int
	}{
		{"Equal", 15, 0, 1024},
		{"First", 0, 1, 512},
		{"Last", 15, 1, 512},
		{"NaN", 15, math.NaN(), 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f := ixgotest.Func(b, p, "matches")
			b.ReportAllocs()
			for b.Loop() {
				got, err := f.Call(x.Int(1024), x.Int(tc.at), x.Float(tc.delta))
				if err != nil || got.Int() != tc.want {
					b.Fatal(got, err)
				}
			}
		})
	}
}

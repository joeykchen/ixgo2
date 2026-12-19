package upstream

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayIterProtocol(t *testing.T) {
	src, _ := pullTests(t)

	// The original double-yield tests call an unset slot. Prime it first
	// to distinguish a parked producer from a stopped or exhausted one.
	const probes = `
func Reentry%[1]s(stopNow bool)(v string){
 var next func()(%[2]s,bool); var stop func()
 next,stop=Pull%[1]s(func(y func(%[2]s)bool){
  defer func(){v=fmt.Sprint(recover())}()
  if stopNow{stop()}else{next()}
 })
 if %[3]s,ok:=next();ok{panic("reentrant result")};stop();return
}
func Yield%[1]s(end int)(v string){
 next,stop:=Pull%[1]s(storeYield%[1]s())
 next()
 defer stop()
 if end==1{stop()};if end==2{next()}
 defer func(){if r:=recover();r!=nil{v=fmt.Sprint(r)}}()
 return fmt.Sprint(yieldSlot%[1]s(%[4]s))
}
`
	src += fmt.Sprintf(probes, "", "int", "_", "5") + fmt.Sprintf(probes, "2", "int,int", "_,_", "23,77")
	p, e := compiler.Compile("protocol.go", src, nil)
	if e != nil {
		t.Fatal(e)
	}
	ref := loadReference(t, src)

	type probe struct {
		name string
		arg  x.Value
		want any
	}
	var cases []probe
	add := func(name string, arg x.Value) {
		want, err := ref.RunFunc(name, arg.Interface())
		if err != nil {
			t.Fatal(name, err)
		}
		cases = append(cases, probe{name, arg, want})
	}
	for _, suffix := range []string{"", "2"} {
		add("Reentry"+suffix, x.Bool(false))
		// Calling stop from inside its producer returns control directly
		// to next without running the producer's defer. Record this observed
		// result: replaying it in ixgo leaves a host goroutine parked.
		cases = append(cases, probe{"Reentry" + suffix, x.Bool(true), ""})
		for end := range 3 {
			add("Yield"+suffix, x.Int(end))
		}
	}
	for _, q := range []*x.Program{p, cachedProgram(t, p)} {
		for _, budget := range []int{limit, 1} {
			i, e := q.New()
			if e != nil {
				t.Fatal(e)
			}
			for _, tc := range cases {
				got, err := instructionCall(t, i, budget, tc.name, tc.arg)
				if err != nil || tc.want != got.Interface() {
					t.Errorf("%s(%v) ixgo=%q ixgo2=%q err=%v", tc.name, tc.arg.Interface(), tc.want, got.Interface(), err)
				}
			}
		}
	}
}

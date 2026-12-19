package host_test

import (
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostSharedMaps(t *testing.T) {
	var saved map[string]int
	host := x.Bindings{
		"remember": func(m map[string]int) int {
			saved = m
			if m == nil {
				return -1
			}
			delete(m, "y")
			m["x"]++
			return len(m)
		},
		"wipe": func(m map[string]int) { clear(m) },
	}
	p := ixgotest.Compile(t, `
        import "reflect"
        type M map[string]int
        var m M
        func init(){m=M{"x":1,"y":2}}
        func run()bool{
            var nilMap map[string]int
            if remember(nil)!=-1||remember(nilMap)!=-1||!reflect.ValueOf(nilMap).IsNil(){return false}
            a:=m
            var z any=a
            f:=remember
            if f(z.(M))!=1||m["x"]!=2||a["x"]!=2||a["y"]!=0{return false}
            if v,ok:=a["y"];ok||v!=0{return false}
            if r:=reflect.ValueOf(m);r.IsNil()||r.Len()!=1{return false}
            a["x"]+=5
            return true
        }
        func read()int{
            m["z"]=m["extra"]+2
            delete(m,"x")
            return len(m)
        }
        func expose()map[string]int{return m}
        func reset(){clear(m)}
        func wipeWhileVisiting()int{
            m:=make(map[string]int,8)
            m["a"],m["b"],m["c"]=1,2,3
            n:=0
            for k,v:=range m {if len(k)==1&&v>0{n++};wipe(m)}
            return n
        }
        func delayed()int{defer remember(m);m["x"]=23;return m["x"]}
    `, host)
	raw := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(raw, host)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		i := ixgotest.New(t, prog)
		if !ixgotest.Invoke(t, i, "run").Bool() || saved["x"] != 7 {
			t.Fatal(saved)
		}
		saved["extra"] = 42
		if ixgotest.Invoke(t, i, "read").Int() != 2 || saved["z"] != 44 {
			t.Fatal(saved)
		}
		snap := ixgotest.Invoke(t, i, "expose").Interface().(map[string]int)
		ixgotest.Invoke(t, i, "reset")
		if len(saved) != 0 || snap["z"] != 44 {
			t.Fatal(saved, snap)
		}
		if ixgotest.Invoke(t, i, "wipeWhileVisiting").Int() != 1 {
			t.Fatal("stale iterator")
		}
		if ixgotest.Invoke(t, i, "delayed").Int() != 23 || saved["x"] != 24 {
			t.Fatal(saved)
		}
	}
	host["remember"] = func(m map[int]string) int { return len(m) }
	if _, err := (x.LoadOptions{}).LoadBytecode(raw, host); err == nil {
		t.Fatal("accepted an incompatible map binding")
	}
}
func TestHostScalarMapKinds(t *testing.T) {
	hosts := x.Bindings{
		"f": func(m map[bool]float64) { m[true] = m[false] + 2 },
		"g": func(m map[int]bool) { m[9] = true },
		"h": func(m map[float64]string) int { m[math.NaN()] = "nan"; return len(m) },
	}
	p := ixgotest.Compile(t, `
      func run()bool{
        a:=map[bool]float64{false:0.5}; f(a)
        b:=map[int]bool{};g(b)
        c:=map[float64]string{1:"yes"}
        if h(c)!=2||a[true]!=2.5||!b[9]{return false}
        for k,v:=range c {if k!=k&&v=="nan"{return true}}
        return false
      }
    `, hosts)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("wrong map values")
	}
}

package language_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestTypeSwitch(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"narrowing", `
			type T struct{ n int }
			func classify(x any)int {
				switch v:=x.(type) {
				default: return int(v.(float64))
				case nil: if v==nil{return 1}
				case bool, string:
					if s,ok:=v.(string);ok{return len(s)}
					if v.(bool){return 2}
				case T: v.n++;return v.n
				case *T: if v==nil{return 5}
				}
				return -1
			}
			func run()int {
				var v any=T{3}
				var p *T
				return classify(nil)*100000+classify(true)*10000+classify("abc")*1000+
					classify(v)*100+classify(p)*10+classify(6.5)+v.(T).n-3
			}
		`, 123456},
		{"interfaces", `
			type Num int
			func(v Num) Value()int{return int(v)}
			type HasValue interface{Value()int}
			func lookup(x any)int{
				switch v:=x.(type) {
				case HasValue: return v.Value()
				case Num: return -1
				case any: return v.(int)*10
				}
				return 100
			}
			func run()int{return lookup(nil)+lookup(2)+lookup(Num(3))}
		`, 123},
		{"interfaceGuard", `
			type V interface{ Value()int }
			type A int
			type B int
			func(a A) Value() int{return int(a)}
			func(b B) Value() int{return int(b)}
			func lookup(x V)int{
				switch v:=x.(type) {
				case A,nil:
					if v==nil{return 100}
					return v.Value()*10
				default: return v.Value()
				}
			}
			func run()int{return lookup(nil)+lookup(A(2))+lookup(B(3))}
		`, 123},
		{"captures", `
			func run()int{
				var a,b func()int
				for n:=1;n<=2;n++{
					switch v:=any(n).(type){
					case int:
						f:=func()int{return v}
						if n==1{a=f}else{b=f}
						v+=10
					}
				}
				return 100*a()+b()
			}
		`, 1112},
		{"bare", `
			func is[T any](x any)bool{
				switch x.(type){case T:return true}
				return false
			}
			func run()int{
				if is[string](1)||!is[int](1){return 0}
				switch any(1).(type){}
				return 1
			}
		`, 1},
		{"fallthrough", `
			var calls int
			func probe(n int)int{calls++;return n}
			func run()int{
				x:=1
				switch n:=probe(1);n{
				case 0:panic(0)
				case probe(1):x=2;fallthrough
				default:x+=3;fallthrough
				case probe(2):x*=3
				}
				return calls*100+x
			}
		`, 215},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			if got := ixgotest.Run(t, p, "run").Int(); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}

func TestTypeSwitchResume(t *testing.T) {
	p := ixgotest.Compile(t, `
		var calls int
		func probe(i int)any{calls++;pause();return i}
		func run()int {
			result:=0
		Loop:
			for i:=range 5 {
			Case:
				switch k:=i; v:=probe(k).(type) {
				case int:
					if v==1{continue}
					if v==2{break Case}
					if v==4{break Loop}
					result+=v
				default:panic("int")
				}
				result+=10
			}
			return calls*100+result
		}
	`, x.Bindings{"pause": x.Yield{}})
	for _, budget := range []int{1, 7, x.DefaultBudget} {
		f := ixgotest.Func(t, p, "run")
		f.Budget = budget
		v, err := f.Call()
		pauses := 0
		for n := 0; n < 1000 && (err == x.ErrBudget || err == x.ErrYield); n++ {
			if err == x.ErrYield {
				pauses++
			}
			v, err = f.Resume()
		}
		if err != nil || v.Int() != 533 || pauses != 5 {
			t.Fatalf("budget %d got %v %v pauses=%d", budget, v.Interface(), err, pauses)
		}
	}
}

// A multi-type clause emits one assertion per type, all at the case token.
// Failed assertions are observable but must not alter the branch taken.
func TestTypeSwitchReportsSource(t *testing.T) {
	const src = `package main
func Run(x any) int {
  switch x.(type) {
  case int, bool: return 1
  case string: return 2
  case any: return 3
  default: return 4
  }
}`
	p, err := compiler.Compile("switch.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	var faults []string
	i.SetPanic(func(info *x.PanicInfo) {
		if !info.CommaOK || info.Unhandled {
			t.Fatal(info)
		}
		faults = append(faults, fmt.Sprint(info.Position, " ", info.Value))
		info.Value = "ignored"
	})
	v, err := ixgotest.Bind(t, i, "Run").Call(x.Any(nil))
	want := []string{
		"switch.go:4:3 interface conversion: interface {} is nil, not int",
		"switch.go:4:3 interface conversion: interface {} is nil, not bool",
		"switch.go:5:3 interface conversion: interface {} is nil, not string",
		"switch.go:6:3 interface conversion: interface is nil, not interface {}",
	}
	if err != nil || v.Int() != 4 || !slices.Equal(faults, want) {
		t.Fatalf("result=%v err=%v faults=%v", v, err, faults)
	}
}

package language_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestVariadicMultiResult(t *testing.T) {
	p := ixgotest.Compile(t, `
	var calls int
	func g()(int,int){ calls++;return 5,7 }
	func f1v(x int,v ...int)bool { return x==5 && len(v)==1 && v[0]==7 }
	func f2v(x,y int,v ...int)bool { return x==5 && y==7 && v==nil }
	func all(v ...int)bool {return len(v)==2 && v[0]==5 && v[1]==7}
	type Scale int
	func (s Scale) calc(x any,v ...int) int { return int(s)*x.(int)+v[0] }
	func run()bool {
		s:=Scale(3)
		return f1v(g()) && f2v(g()) && all(g()) && s.calc(g())==22 && calls==4
	}
	`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("multi-result argument was not split at the fixed prefix")
	}
}

func TestVariadicSpreadAndEvaluation(t *testing.T) {
	p := ixgotest.Compile(t, `
	var n int
	func next()int{ n++; return n }
	func edit(xs ...int) int {
		if xs==nil {return -1}
		if len(xs)==0 {return 0}
		xs[0]++
		return cap(xs)*10+xs[0]
	}
	func forward(xs ...int)int{return edit(xs...)}
	func run()(int,int,int,int,int,int) {
		a:=make([]int,1,3)
		a[0]=1
		b:=forward(a...)
		return edit(),edit(nil...),edit([]int{}...),b,a[0],edit(next(),next(),next())
	}
	`, nil)
	got := ixgotest.Run(t, p, "run").Interface()
	if want := []any{-1, -1, 0, 32, 2, 32}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestVariadicDeferResume(t *testing.T) {
	p := ixgotest.Compile(t, `
	func pair()(int,int){return 2,3}
	func run()(out int){
		write:=func(prefix int,v ...int){pause();out=out*100+prefix*10+v[0]}
		s:=[]int{1}
		defer write(4,s...)
		defer write(pair())
		defer write(5,s[0])
		s[0]=9
		return
	}
	`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Func(t, p, "run")
	f.Budget = 1
	val, err := f.Call()
	yields := 0
	for steps := 0; steps < 500 && (err == x.ErrBudget || err == x.ErrYield); steps++ {
		if err == x.ErrYield {
			yields++
		}
		val, err = f.Resume()
	}
	if err != nil || yields != 3 || val.Int() != 512349 {
		t.Fatalf("got %v, %v, %d yields", val.Interface(), err, yields)
	}
}

func TestVariadicHostAndScriptKinds(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	func words(v ...string) []string{return v}
	func octets(v ...byte) []byte{return v}
	func chars(v ...rune) []rune{return v}
	func numbers(v ...float64) []float64{return v}
	func run()([]string,[]byte,[]rune,[]float64) {
		return words("hi","世界"),octets(0,255),chars('🌿','雨'),numbers(1.5,3)
	}
	`, nil))
	results := ixgotest.Invoke(t, inst, "run").Results()
	for i, c := range []struct {
		name string
		a, b x.Value
		want any
	}{
		{"words", x.String("hi"), x.String("世界"), []string{"hi", "世界"}},
		{"octets", x.Byte(0), x.Byte(255), []byte{0, 255}},
		{"chars", x.Rune('🌿'), x.Rune('雨'), []rune{'🌿', '雨'}},
		{"numbers", x.Float(1.5), x.Float(3), []float64{1.5, 3}},
	} {
		f := ixgotest.Bind(t, inst, c.name)
		for _, val := range []x.Value{results[i], ixgotest.Call(t, f, c.a, c.b), ixgotest.Call(t, f, results[i])} {
			if got := val.Interface(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s got %#v want %#v", c.name, got, c.want)
			}
		}
		if !reflect.ValueOf(ixgotest.Call(t, f).Interface()).IsNil() {
			t.Errorf("%s did not receive a nil slice", c.name)
		}
	}
}

func TestVariadicFunctionValues(t *testing.T) {
	p := ixgotest.Compile(t, `
	func makeFn(offset int)func(int,...int)int{
		return func(x int, v ...int)int{
			if v==nil{return -1}
			if len(v)==0{return 0}
			v[0]+=offset+x
			return v[0]
		}
	}
	func invoke(fn func(int,...int) int) int {return fn(1,4)}
	func ordinary()func(int,[]int)int{return func(x int,v []int)int{return x+v[0]}}
	func fixed(fn func(int,[]int)int)int{return fn(1,[]int{2})}
	`, nil)
	inst := ixgotest.New(t, p)
	value := ixgotest.Invoke(t, inst, "makeFn", x.Int(10))
	fn := value.Func()
	if ixgotest.Invoke(t, inst, "invoke", value).Int() != 15 || ixgotest.Call(t, fn, x.Int(1), x.Int(4)).Int() != 15 {
		t.Fatal("variadic closure call")
	}
	buf := []int{4}
	if ixgotest.Call(t, fn, x.Int(1), x.Ints(buf)).Int() != 15 || buf[0] != 15 {
		t.Fatal("spread lost backing storage")
	}
	if ixgotest.Call(t, fn, x.Int(1)).Int() != -1 || ixgotest.Call(t, fn, x.Int(1), x.Ints([]int{})).Int() != 0 {
		t.Fatal("empty and nil tails conflated")
	}
	for _, args := range [][]x.Value{nil, {x.String("bad")}, {x.Int(1), x.Byte(4)}, {x.Int(1), x.Int(4), x.Ints(buf)}} {
		if _, err := fn.Call(args...); err == nil {
			t.Errorf("accepted invalid arguments %v", args)
		}
	}
	if _, err := ixgotest.Bind(t, inst, "invoke").Call(ixgotest.Invoke(t, inst, "ordinary")); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("ordinary for variadic: %v", err)
	}
	if _, err := ixgotest.Bind(t, inst, "fixed").Call(value); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("variadic for ordinary: %v", err)
	}
	if _, err := ixgotest.Func(t, p, "invoke").Call(value); err == nil {
		t.Fatal("accepted foreign closure")
	}
}

package language_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestArrayValues(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Pair [2]int
	var g Pair
	func edit(a Pair) Pair { a[1]++; return a }
	func run() bool {
		a := Pair{1, 3}
		g = a
		b := edit(a)
		a[0] = 8
		c := a
		nudge := func() { a[1] += 9 }
		nudge()
		if a != [2]int{8,12} || c != [2]int{8,3} {return false}
		if g != (Pair{1,3}) || b != (Pair{1,4}) {return false}
		g, g[0] = b, 7
		switch g {
		case [2]int{7,4}:
			return b == [2]int{1,4}
		}
		return false
	}
	`, nil))
	fn := ixgotest.Bind(t, inst, "run")
	fn.Budget = 1
	v, err := fn.Call()
	for errors.Is(err, x.ErrBudget) {
		v, err = fn.Resume()
	}
	if err != nil || !v.Bool() {
		t.Fatalf("got %v, %v", v, err)
	}
}

func TestArrayShapeAndBoundary(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	var global [4]int
	func makeArray() [4]int { return [...]int{1:10, 3:20} }
	func other() [3]int { var result [3]int; return result }
	func zero() [0]int { return [0]int{} }
	func set(a [4]int) [4]int { a[1]++; return a }
	func fail() { panic(makeArray()) }
	`, nil))
	g, ok := inst.Global("global")
	if !ok || g.Interface() != [4]int{} {
		t.Fatalf("zero global = %v", g.Interface())
	}
	a := ixgotest.Invoke(t, inst, "makeArray")
	if a.Type() != "[4]int" || a.Interface() != [4]int{0, 10, 0, 20} {
		t.Fatalf("got %s %v", a.Type(), a.Interface())
	}
	set := ixgotest.Bind(t, inst, "set")
	result := ixgotest.Call(t, set, a)
	if result.Interface() != [4]int{0, 11, 0, 20} || a.Interface() != [4]int{0, 10, 0, 20} {
		t.Fatal("array argument was aliased")
	}
	if v := ixgotest.Invoke(t, inst, "zero"); v.Interface() != [0]int{} {
		t.Fatalf("zero length = %v", v.Interface())
	}
	other := ixgotest.Invoke(t, inst, "other")
	if _, err := set.Call(other); err == nil {
		t.Fatal("argument length was ignored")
	}
	if err := inst.SetGlobal("global", other); err == nil {
		t.Fatal("global length was ignored")
	}
	if _, err := ixgotest.Bind(t, inst, "fail").Call(); err == nil || !strings.Contains(err.Error(), "[0 10 0 20]") {
		t.Fatalf("unexpected panic %v", err)
	}
}

func TestArrayRangeAndStructCopy(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Vec [3]int
	type Record struct { V Vec; Other []string }
	var g Record
	func (r *Record) push() { r.V[2]++ }
	func run() (Vec,Vec,int,int) {
		var local Record
		local.V[1]=2
		g.V[0]++
		before := g
		g.push()
		a := Vec{1,2,3}
		sum := 0
		for i, v := range a {
			if i==0 {a[1]=8}
			sum+=v
		}
		live := 0
		for i, v:=range &a {
			if i==0 {a[1]=9}
			live+=v
		}
		g.V[1] += local.V[1]
		return before.V,g.V,sum,live
	}
	`, nil))
	got := ixgotest.Invoke(t, inst, "run").Interface()
	want := []any{[3]int{1, 0, 0}, [3]int{1, 2, 1}, 6, 13}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestStringSliceInitialization(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	var order []string
	var second = step(first+1,"second")
	var first = step(1,"first")
	func step(i int, name string) int { order = append(order,name); return i }
	func result() ([]string,[2]int) {return order, [2]int{first,second}}
	func update(s []string) []string {
		if s==nil {return nil}
		s[0]="first"
		return append(s,"second")
	}
	`, nil))
	want := []any{[]string{"first", "second"}, [2]int{1, 2}}
	if got := ixgotest.Invoke(t, inst, "result").Interface(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	update := ixgotest.Bind(t, inst, "update")
	if v := ixgotest.Call(t, update, x.Strings(nil)); v.Strings() != nil || v.Interface().([]string) != nil {
		t.Fatal("lost nil slice")
	}
	input := []string{"original"}
	result := ixgotest.Call(t, update, x.Strings(input))
	if input[0] != "first" || !reflect.DeepEqual(result.Strings(), want[0]) {
		t.Fatalf("slice alias %v, result %v", input, result.Strings())
	}
}

func TestStringArrayValues(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Word = string
	var g [3]Word
	func makeArray() [3]string { return [...]Word{0:"a", 2:"b"} }
	func edit(a [3]string) [3]string {
		a[1], a[2] = a[2], "end"
		a[0] += "!"
		return a
	}
	func other() [3]int { var a [3]int; return a }
	func run() bool {
		var a [3]string
		if a != g { return false }
		a = makeArray()
		var i any = a
		if _, ok := i.([3]int); ok { return false }
		missing, ok := i.([1]string)
		if ok || missing != [1]string{} {return false}
		g = i.([3]string)
		a[0] = "other"
		switch g {
		case [3]string{"a", "", "b"}:
			return edit(g) == [3]string{"a!", "b", "end"}
		}
		return false
	}
	func caught()(v [3]string) {
		defer func(){ v = recover().([3]string) }()
		panic(makeArray())
	}
	`, nil))
	if g, ok := inst.Global("g"); !ok || g.Type() != "[3]string" || g.Interface() != [3]string{} {
		t.Fatalf("zero global: %v, %t", g, ok)
	}
	if !ixgotest.Invoke(t, inst, "run").Bool() {
		t.Fatal("array value or comparison mismatch")
	}
	v := ixgotest.Invoke(t, inst, "caught")
	edit := ixgotest.Bind(t, inst, "edit")
	if got := ixgotest.Call(t, edit, v); got.Interface() != [3]string{"a!", "b", "end"} || v.Interface() != [3]string{"a", "", "b"} {
		t.Fatalf("before: %v, after: %v", v, got)
	}
	if _, err := edit.Call(ixgotest.Invoke(t, inst, "other")); err == nil {
		t.Fatal("array element type ignored")
	}
}

func TestStringArrayViews(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Pair [2]string
	type Holder struct { A Pair }
	var g Holder
	func run(s []string) bool {
		if (*[0]string)([]string(nil)) != nil || (*[0]string)([]string{}) == nil {return false}
		g.A = Pair(s)
		gCopy := g
		p := (*Pair)(s)
		if &s[0] != &p[0] || p != (*Pair)(s) {return false}
		p[0] += "!"
		if g.A[0] != "a" {return false}
		view := g.A[:1:1]
		elem := &g.A[0]
		g = Holder{*p}
		if view[0] != "a!" || cap(view) != 1 || *elem != view[0] {return false}
		*elem = "c"
		if g.A[0] != "c" || s[0] != "a!" || gCopy.A[0] != "a" {return false}
		first, second := "", ""
		for i, x := range g.A {
			g.A[1] = "d"
			first += x
			if i == 0 && x != "c" { return false }
		}
		var v any
		for _, v = range &g.A {
			g.A[1] = "e"
			second += v.(string)
		}
		return first=="cb" && second=="ce" && view[0]=="c"
	}
	`, nil))
	f := ixgotest.Bind(t, inst, "run")
	f.Budget = 1
	s := []string{"a", "b"}
	v, err := f.Call(x.Strings(s))
	for errors.Is(err, x.ErrBudget) {
		v, err = f.Resume()
	}
	if err != nil || !v.Bool() || s[0] != "a!" {
		t.Fatalf("run = %v, %v; input %v", v, err, s)
	}
}

func TestByteArrays(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Octet = uint8
	var original [3]byte
	func init() {
		s := []byte("abcdef")
		original = [3]Octet(s)
		p := (*[3]byte)(s)
		if &p[0] != &s[0] || p != (*[3]Octet)(s) { panic("pointer identity") }
		p[0]++
		if string(s) != "bbcdef" || string(original[:]) != "abc" { panic("copy and alias") }
		if (*[0]byte)([]byte(nil)) != nil || (*[0]byte)([]byte{}) == nil { panic("empty slice") }
	}
	func edit(a [3]byte) [3]uint8 {
		view := a[:2:2]
		p := &a[0]
		a = [...]byte{255, 2:'x'}
		*p++
		view[1] = 'y'
		if *p != 0 || a != [3]byte{0,'y','x'} { panic("detached pointer") }
		var v any
		var sum byte
		for _, v = range &a { sum += v.(byte) }
		if sum != 'y'+'x' { panic("range") }
		var boxed any = a
		return boxed.([3]byte)
	}
	func short()(msg string) {
		defer func(){ msg = recover().(error).Error() }()
		_ = (*[9]byte)(make([]byte, 8, 10))
		return
	}
	`, nil))
	original, ok := inst.Global("original")
	if !ok || original.Type() != "[3]byte" || original.Interface() != [3]byte{'a', 'b', 'c'} {
		t.Fatalf("original %v", original)
	}
	if got := ixgotest.Invoke(t, inst, "edit", original); got.Interface() != [3]byte{0, 'y', 'x'} {
		t.Fatalf("edited %v", got)
	}
	if got := ixgotest.Invoke(t, inst, "short").Text(); got != "runtime error: cannot convert slice with length 8 to array or pointer to array with length 9" {
		t.Fatalf("bounds %s", got)
	}
}

func TestPointerArrays(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "reflect"
	var private [2]*int
	type T struct{n int}
	type Node struct{children [2]*Node}
	func run()bool{
		a,b:=1,2
		zero:=[0]*int{}
		if zero!=([0]*int{})||zero[:]==nil{return false}
		v:=[2]*int{&a,nil}
		old:=v
		q:=v[:]
		q[1]=&b
		if old[1]!=nil||v[1]!=&b{return false}
		snap:=v
		*snap[0]=7
		v[0]=nil
		if q[0]!=nil||a!=7||snap[0]!=&a{return false}
		if any(v)!=any([2]*int{nil,&b}){return false}
		alias:=(*[2]*int)(q)
		alias[1]=&a
		copy:=([2]*int)(q)
		q[1]=nil
		if copy[1]!=&a||v[1]!=nil||alias[1]!=nil{return false}
		x:=T{1}
		u:=[2]*int{&x.n,&x.n}
		if u[0]!=u[1]||u!=([2]*int{&x.n,&x.n}){return false}
		p:=reflect.ValueOf(&u).Elem().Index(0)
		if p.Interface().(*int)!=&x.n{return false}
		p.Set(reflect.ValueOf(&b))
		if u[0]!=&b||u[1]!=&x.n{return false}
		n:=new(Node)
		n.children[0]=n
		return n.children[0].children[0]==n
	}
	func expose()[2]*int{return private}
	`, nil)
	for _, budget := range []int{x.DefaultBudget, 1} {
		i := ixgotest.New(t, p)
		if _, ok := i.Global("private"); ok {
			t.Fatal("exposed pointer array")
		}
		if _, err := i.Bind("expose"); err == nil {
			t.Fatal("allowed pointer array signature")
		}
		f := ixgotest.Bind(t, i, "run")
		f.Budget = budget
		v, err := f.Call()
		for n := 0; n < 1000 && err == x.ErrBudget; n++ {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatalf("budget %d: %v, %v", budget, v.Interface(), err)
		}
	}
}

package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReferenceSlices(t *testing.T) {
	const src = `
        import "fmt"
        type M map[int]int
        type S struct{ a,b int }
        func literals() bool {
            a:=[]*M{{1:1}, &M{2:2}}
            b:=[]M{{1:1}, M{2:2}}
            want:="map[1:1] map[2:2]"
            if fmt.Sprint(*a[0],*a[1])!=want || fmt.Sprint(b[0],b[1])!=want{return false}
            c:=append([]M(nil),b...)
            c[1][2]++
            return b[1][2]==3
        }
        func alias() bool {
            s:=S{1,2}
            a:=[]*int{&s.a,&s.b,nil}
            pp:=&a[0]
            *a[1]+=3
            *pp=&s.b
            return a[0]==a[1] && a[2]==nil && *a[0]==5 && s.a==1
        }
        func collect(v ...*S)[]*S{return v}
        func views() bool {
            a:=make([]*S,1,3)
            a=append(a,&S{a:1})
            b:=collect(&S{a:2},a[1])
            if copy(a,b)!=2{return false}
            a=append(a,&S{a:3})
            view:=a[1:]
            clear(view[:1])
            total:=0
            for _,p:=range a {if p!=nil{total+=p.a}}
            return total==5 && a[1]==nil && b[1].a==1 && collect()==nil
        }
        func identity() bool {
            var a any=[]*M(nil)
            if a==nil || a.([]*M)!=nil{return false}
            if _,ok:=a.([]M);ok{return false}
            if _,ok:=a.([]*S);ok{return false}
            return true
        }
    `
	inst := ixgotest.New(t, ixgotest.Compile(t, src, nil))
	for _, name := range []string{"literals", "alias", "views", "identity"} {
		f := ixgotest.Bind(t, inst, name)
		for _, budget := range []int{1, 7, x.DefaultBudget} {
			f.Budget = budget
			got, err := f.Call()
			for n := 0; n < 1000 && err == x.ErrBudget; n++ {
				got, err = f.Resume()
			}
			if err != nil || !got.Bool() {
				t.Fatalf("%s budget=%d: got %v, %v", name, budget, got, err)
			}
		}
	}
}

func TestReferenceSliceBoundary(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `var s []*int;func provide() []*int{return s};func consume([]map[int]int){}`, nil))
	if _, ok := inst.Global("s"); ok {
		t.Fatal("exposed private backing slice")
	}
	for _, name := range []string{"provide", "consume"} {
		if _, err := inst.Bind(name); err == nil {
			t.Fatal("bound", name)
		}
	}
	if _, err := compiler.Compile("s.go", `package main;import "fmt";func f(){fmt.Println([]*int{})}`, x.Bindings{"fmt.Println": func(...any) (int, error) { return 0, nil }}); err == nil {
		t.Fatal("passed internal slots to formatter")
	}
}

func TestNestedSliceHeaders(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Tree []Tree
	type Store struct{Cells []struct{Grid [][]int}}
	func id[T any](v T)T{return v}
	func rows(args ...[]int)[][]int{return args}
	func run()bool{
		var s Store
		s.Cells=append(s.Cells,struct{Grid [][]int}{rows(nil,[]int{},make([]int,1,4))})
		grid:=s.Cells[0].Grid
		if grid[0]!=nil || grid[1]==nil || rows()!=nil{return false}
		cp:=append([][]int(nil),grid...)
		cp[2][0]=41
		cp[2]=append(cp[2],7)
		if len(grid[2])!=1 || grid[2][:2][1]!=7 {return false}
		row:=&grid[0]
		*row=cp[2]
		copy(grid[1:],grid)
		clear(cp)
		(*row)[0]++
		m:=make(map[int][][]int)
		m[1]=grid
		a:=id(make(chan [][]int,1))
		a<-m[1]
		if (<-a)[1][0]!=42 || grid[2]==nil || cp[2]!=nil{return false}
		tree:=Tree{nil,{}}
		tree[0]=tree
		tree[0][1]=Tree{nil}
		return len(tree[1])==1
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestChannelSlices(t *testing.T) {
	p := ixgotest.Compile(t, `
	func run()bool{
		ch:=make(chan int,1)
		m:=map[string][]chan int{"active":{nil,ch}}
		for _,list:=range m {list[1]<-42}
		v:=any(m["active"])
		if _,ok:=v.([]chan string);ok{return false}
		return v.([]chan int)[0]==nil && <-ch==42
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

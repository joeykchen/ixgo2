package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestLocalArrayPrefix(t *testing.T) {
	p := ixgotest.Compile(t, `
    func prefix(n,m int)[]int{var a [6]int;return a[0:n:m]}
    func exact(n int)[]int{var a [6]int;return a[:n]}
    func zero()bool{var a [0]int;return a[:]!=nil}
    func order()bool{
        n:=0
        next:=func()int{n++;return n}
        var a [6]int
        s:=a[:next():next()]
        return len(s)==1 && cap(s)==2 && n==2
    }
    func repeated()bool{
        var a [6]int
        for i:=0;i<3;i++{s:=a[:];if s[0]!=i{return false};s[0]++}
        var b [6]int
        h:=func()[]int{return b[:]}
        h()[0]=9
        return h()[0]==9
    }
 `, nil)
	i := ixgotest.New(t, p)
	prefix := ixgotest.Bind(t, i, "prefix")
	a := ixgotest.Call(t, prefix, x.Int(2), x.Int(4)).Ints()
	a[0] = 9
	b := ixgotest.Call(t, prefix, x.Int(2), x.Int(4)).Ints()
	if len(b) != 2 || cap(b) != 4 || b[0] != 0 {
		t.Fatal("allocation", b, cap(b))
	}
	if got := cap(ixgotest.Invoke(t, i, "exact", x.Int(1)).Ints()); got != 6 {
		t.Fatal("capacity", got)
	}
	for _, name := range []string{"zero", "order", "repeated"} {
		if !ixgotest.Invoke(t, i, name).Bool() {
			t.Fatal(name)
		}
	}
	for _, pair := range [][2]int{{7, 7}, {2, 7}, {3, 2}, {-1, 3}, {0, -1}} {
		if _, err := prefix.Call(x.Int(pair[0]), x.Int(pair[1])); err == nil {
			t.Fatal("accepted invalid bounds", pair)
		}
	}
}

func TestLocalArrayPrefixDiagnostics(t *testing.T) {
	const bounds = "runtime error: slice bounds out of range [:-1]"
	const length = "runtime error: makeslice: len out of range"
	const capacity = "runtime error: makeslice: cap out of range"
	for _, tc := range []struct{ body, want string }{
		{"var a [3]int;_=a[:n]", length},
		{"var a [3]int;_=a[0:uint64(n)]", length},
		{"var a [3]int;_=a[:0:n]", capacity},
		{"var a [3]int;_=a[:0:uint64(n)]", capacity},
		{"_=global[:n]", bounds},
		{"_=param[:n]", length},
		{"type Named [3]int;var a Named;_=a[:n]", bounds},
		{"var a=[3]int{1};_=a[:n]", length},
		{"a:=[3]int{1,2,3};_=a[:n]", length},
		{"a:=new([3]int);_=a[:n]", length},
		{"a:=&[3]int{1};_=a[:n]", length},
		{"p:=&global;_=p[:n]", bounds},
		{"var a [3]int;_=a[:];_=a[:n]", length},
		{"var a [3]int;p:=&a;_=p[:n]", length},
		{"var a [3]int;a[0]=1;_=a[:n]", length},
		{"var a [3]int;_=a[1:n]", length},
		{"var a [3]int;func(){_=a[:n]}()", bounds},
		{"var a [3]int;for i:=0;i<1;i++{_=a[:n]}", length},
	} {
		p := ixgotest.Compile(t, `var global [3]int
        func run(n int)(msg string){
            defer func(){msg=recover().(error).Error()}()
            test([3]int{},n)
            return
        }
        func test(param [3]int,n int){`+tc.body+`}`, nil)
		f := ixgotest.Func(t, p, "run")
		f.Budget = 1
		v, err := f.Call(x.Int(-1))
		for j := 0; j < 1024 && err == x.ErrBudget; j++ {
			v, err = f.Resume()
		}
		if err != nil || v.Text() != tc.want {
			t.Fatalf("%s: got %v, %v, want %q", tc.body, v, err, tc.want)
		}
	}
}

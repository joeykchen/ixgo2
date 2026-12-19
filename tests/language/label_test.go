package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestLabeledBranches(t *testing.T) {
	const seq = `var closed int
	func seq(y func(int) bool){
		defer func(){closed++}()
		for i:=1;i<=3;i++ {if !y(i){return}}
	}
	`
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"for", `func f()int{
			s:=0
			outer: for i:=0;i<6;i++{
				for j:=0;j<3;j++{
					if i==4 {break outer}
					if j==1 {continue outer}
					s+=i
				}
			}
			return s
		}`, 6},
		{"switch", `func f()int{
			s:=0
			outer: for i:=range 4 {
				choose: switch i {
				case 0: for {break choose}
				case 1: continue outer
				default: s+=i
				}
				s+=10
			}
			return s
		}`, 35},
		{"slice", `func f()int{
			s:=0
			outer: for _,v:= range []int{1,2,3,4}{
				switch v {case 2: continue outer;case 4:break outer}
				s=s*10+v
			}
			return s
		}`, 13},
		{"select", `func f()int{
			s:=0
			outer: for i:=range 4{
				choose: select{
				default:
					if i==1{continue outer}
					for {break choose}
				}
				s=s*10+i
			}
			return s
		}`, 23},
		{"channel", `func f()int{
			c:=make(chan int,3)
			c<-1;c<-2;c<-3;close(c)
			s:=0
			outer: for i:=range c{
				if i==1{continue outer}; s+=i
				for {break outer}
			}
			return s
		}`, 2},
		{"goto", `func f()int{
			n,s:=0,0
			goto test
			loop:n++;s+=n
			test:if n<4 {goto loop}
			return s
		}`, 10},
		{"scopes", `func f()(out int){
			g:=func()int{goto done;done:return 2}
			n:=0
			again:n++
			defer func(v int){out=10*out+v}(n)
			if n<3 {goto again}
			goto done
			done:return g()
		}`, 2321},
		{"iteratorLocal", seq + `func f()int{
			n:=0
			outer: for i:=range seq{
				step:n++
				if n==1 {goto step}
				if i==1 {continue outer}
				for {break outer}
			}
			return n*100+closed
		}`, 301},
		{"iteratorNested", seq + `func f()int{
			n:=0
			outer:for i:=range 3{
				for x:=range seq{
					for y:=range seq{
						n+=x*y
						if i==0{continue outer}
						break outer
					}
				}
			}
			return n*100+closed
		}`, 204},
		{"iteratorJump", seq + `func f()int{
			s:=0
			again:for v:=range seq{
				s+=v
				if s<3 {goto again}
				goto done
			}
			done:return s*100+closed
		}`, 303},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{1, x.DefaultBudget} {
				f := ixgotest.Func(t, p, "f")
				f.Budget = budget
				v, err := f.Call()
				for n := 0; n < 2000 && err == x.ErrBudget; n++ {
					v, err = f.Resume()
				}
				if err != nil || v.Int() != tc.want {
					t.Fatalf("budget %d: got %v, %v; want %d", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}

func TestIllegalLabels(t *testing.T) {
	for _, body := range []string{
		"goto gone",
		"goto done; x:=1; done: _=x",
		"goto block; if true{block:}",
		"label: switch {default: continue label}",
		"label: for {func(){break label}()}",
	} {
		if _, err := compiler.Compile("labels.go", "package task;func f(){"+body+"}", nil); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestLabeledMapRange(t *testing.T) {
	p := ixgotest.Compile(t, `func run()int{
		n:=0
		outer: for _,v:=range map[int]int{1:3,2:4}{
			for { n+=v;continue outer }
		}
		return n
	}`, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 7 {
		t.Fatal(got)
	}
}

func TestGeneratedIteratorLabels(t *testing.T) {
	src, err := (xgofront.Config{}).AST(map[string][]byte{"main.xgo": []byte(`package main
func each(yield func(int) bool) {yield(2)}
func run() int {
    n:=0
    for x:=range each {
        goto local
        n=99
    local:
        n+=x
        for y:=range each {
            n+=y
            goto outer
        }
        n=99
    outer:
        n++
        goto done
    }
    n=99
done:
    return n
}
`)})
	if err != nil {
		t.Fatal(err)
	}
	p, err := compiler.CompileAST(src.Fset, src.File, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{1, x.DefaultBudget} {
		fn := ixgotest.Func(t, p, "run")
		fn.Budget = budget
		v, err := fn.Call()
		for i := 0; i < 1024 && err == x.ErrBudget; i++ {
			v, err = fn.Resume()
		}
		if err != nil || v.Int() != 5 {
			t.Fatalf("budget %d: %v, %v", budget, v, err)
		}
	}
}

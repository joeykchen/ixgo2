package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestGlobalAddr(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 var Counter=40
 var B bool
 var Ratio=0.25
 var S="old"
 var List=[]string{"a"}
 var Nil []int
 var N int16=3
 var Z complex128=1+2i
 var F float32=0.25
 var Dummy func()
 var Index=map[*int16]int{&N:7}
 func Add(p *int)int{if p!=&Counter{panic("ptr")};*p++;Counter++;return Counter}
 func Act(p *int16){
   if p!=&N||Index[p]!=7||*p!=10||S!="hello"||len(List)!=2||List[1]!="b"||Nil!=nil||Z!=4+3i||F!=0.5||Ratio!=0.5||!B{panic("mismatch")}
   *p++;N++;S+="!";List=append(List,S);Nil=[]int{1}; Z+=1; F+=1; Ratio+=1; B=false
 }
 `)
	i := ixgotest.New(t, p)
	get := func(name string) any {
		a, ok := i.GlobalAddr(name)
		if !ok {
			t.Fatal(name)
		}
		return a
	}
	a := get("Counter").(*int)
	if *a != 40 {
		t.Fatal(*a)
	}
	*a = 39
	if n := ixgotest.Invoke(t, i, "Add", x.Pointer(a)); n.Int() != 41 || *a != 41 {
		t.Fatal(n, *a)
	}
	if err := i.SetGlobal("Counter", x.Int(77)); err != nil || *a != 77 {
		t.Fatal(err, *a)
	}
	if other, _ := ixgotest.New(t, p).GlobalAddr("Counter"); other == a || *other.(*int) != 40 {
		t.Fatal(other)
	}
	b := get("B").(*bool)
	*b = true
	r := get("Ratio").(*float64)
	*r = .5
	s := get("S").(*string)
	*s = "hello"
	l := get("List").(*[]string)
	*l = append(*l, "b")
	nils := get("Nil").(*[]int)
	n := get("N").(*int16)
	*n = 10
	z := get("Z").(*complex128)
	*z = 4 + 3i
	f := get("F").(*float32)
	*f = .5
	ixgotest.Invoke(t, i, "Act", x.Pointer(n))
	if *b || *r != 1.5 || *n != 12 || *s != "hello!" || len(*l) != 3 || (*l)[2] != *s || len(*nils) != 1 || *z != 5+3i || *f != 1.5 {
		t.Fatal(*b, *r, *n, *s, *l, *nils, *z, *f)
	}
	if err := i.SetGlobal("S", x.String("updated")); err != nil || *s != "updated" {
		t.Fatal(err, *s)
	}
	if get("N") != n || get("List") != l || get("S") != s || get("Counter") != a {
		t.Fatal("unstable")
	}
	for _, key := range []string{"Missing", "Act", "Index", "Dummy"} {
		if a, ok := i.GlobalAddr(key); ok || a != nil {
			t.Fatal(key, a)
		}
	}
	if a, ok := ixgotest.New(t, ixgotest.Compile(t, "var V int", nil)).GlobalAddr("V"); ok || a != nil {
		t.Fatal("without exposure", a)
	}
}

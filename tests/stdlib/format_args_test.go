package stdlib_test

import (
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	"testing"
)

func TestFormatSpreadAndIndexes(t *testing.T) {
	p := ixgotest.Compile(t, `
 import ("fmt";"bytes")
 type Point struct{X,Y int}
 type Label int
 var calls int
 func (l Label) String()string{calls++;return "ok"}
 func (l Label) GoString()string{return "Label!"}
 func run()string{
   var w bytes.Buffer
   args:=[]any{Label(12),Point{1,2},4}
   format:="%[1]T %[1]d %[3]*[1]v %[1]q %#[1]v %+[2]v %#[2]v"
   fmt.Fprintf(&w,format,args...)
   if args[0]!=Label(12)||calls!=2{panic("mutated tail or repeated call")}
   fmt.Fprint(&w," ",args[0]," ",args[1])
   return w.String()
 }`, nil)
	testFormat(t, p, `main.Label 12   ok "ok" Label! {X:1 Y:2} main.Point{X:1, Y:2} ok {1 2}`)
}

func TestFormatPrivateContainers(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "fmt"
 type K struct{N int}
 func run()string{
  return fmt.Sprint(map[K]int{K{1}:2},map[string][]*int{"x":{nil}},[]*int{nil},[]any{K{3}})
 }`, nil)
	testFormat(t, p, "map[{1}:2] map[x:[<nil>]] [<nil>] [{3}]")
}

func TestFormatIndexedMethodsResume(t *testing.T) {
	ixgotest.CheckBoundString(t, `
 import "fmt"
 type Count int
 var n int
 func (c Count)String()string{n++;return "hello"}
 func run()string{
   a:=[]any{Count(45),6,3}
   format:="%[2]*.[3]*[1]s/%[1]x/%[1]d/%[1]T"
   got:=fmt.Sprintf(format,a...)
   return got+fmt.Sprint("/",n)
 }`, nil, "   hel/68656c6c6f/45/main.Count/2")
}

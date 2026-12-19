package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestOnce(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"wait", `
 func run()bool{
  var n int
  var wg sync.WaitGroup
  begin,release:=make(chan bool),make(chan bool)
  f:=sync.OnceValues(func()(int,string){n++;close(begin);<-release;return 42,"ready"})
  good:=make(chan bool,11)
  start:=func(){wg.Go(func(){a,b:=f();good<-a==42&&b=="ready"})}
  start();<-begin
  for range 10{start()}
  close(release);wg.Wait()
  for range 11{if !<-good{return false}}
  return n==1
 }`},
		{"panic", `
 func caught(f func())(v any){defer func(){v=recover()}();f();return}
 func run()bool{
  var n int
  o:=sync.Once{}
  fail:=func(){n++;panic("first")}
  if caught(func(){o.Do(fail)})!="first"{return false}
  o.Do(fail)
  if n!=1{return false}
  f:=sync.OnceFunc(fail)
  for range 3{if caught(f)!="first"{return false}}
  g:=sync.OnceValue(func()int{fail();return 0})
  for range 3{if caught(func(){g()})!="first"{return false}}
  return n==3
 }`},
		{"independent", `
 type S struct{N int}
 func factory(n int)func()*S{return sync.OnceValue(func()*S{return &S{n}})}
 func run()bool{
   a,b:=factory(1),factory(2)
   a().N++
   return a()==a()&&a()!=b()&&a().N==2&&b().N==2
 }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "sync";`+tc.src, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

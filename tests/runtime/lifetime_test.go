package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

// Enable finalization throughout a package even though these functions
// deliberately keep every observed address reachable. The last use of an
// identifier can occur inside a loop, a deferred call or a captured cell.
func TestPointerLastUse(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
 func keep(p *int)*int{return p}
 func deferred()(p *int){
  p=new(int)
  defer func(q *int){*q+=2}(p)
  return
 }
 func jump(p *int) {
 again:
  *p++
  if *p<3 {goto again}
 }
 func run()int{
  p:=deferred()
  runtime.SetFinalizer(p,nil)
  jump(p)
  q:=keep(p)
  cb:=func()int{return *q}
  for i:=0;i<3;i++ { *p+=i }
  p=nil
  if cb()!=6 {panic("captured")}
  q,r:=new(int),q
  *q=7
  return cb()*10+*r
 }`, nil)
	ixgotest.CheckScheduled(t, p, 76)
}

package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestScriptDates(t *testing.T) {
	ixgotest.CheckBoundString(t, `import "time"
 func run()string{
  t,err:=time.Parse(time.DateOnly,"2020-01-03")
  if err!=nil||t.Day()!=3||t.Year()!=2020{return "parse"}
  if _,e:=time.Parse(time.DateOnly,"2020-02-31");e==nil{return "invalid"}
  x:=time.Unix(-1,0).UTC()
  if x.Year()!=1969||x.Unix()!=-1{return "timestamp"}
  return x.Format(time.RFC3339)
 }`, nil, "1969-12-31T23:59:59Z")
}

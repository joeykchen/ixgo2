package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReadMemStats(t *testing.T) {
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, `
	import "runtime"
	type Wrapper struct{Age int; Data runtime.MemStats}
	func snapshot()bool{
		var s Wrapper
		s.Age=17
		before:=&s.Data.Alloc
		history:=s.Data.PauseNs[:]
		classes:=s.Data.BySize[:]
		read:=runtime.ReadMemStats
		read(&s.Data)
		id:=s.Data.NumGC
		start:=s.Data.TotalAlloc
		runtime.GC()
		read(&s.Data)
		if s.Age!=17 || *before==0 || *before!=s.Data.HeapAlloc || start>s.Data.TotalAlloc {return false}
		if s.Data.NumGC<=id || s.Data.Mallocs<s.Data.Frees || s.Data.GCCPUFraction<0{return false}
		i:=(s.Data.NumGC-1)%256
		return history[i]==s.Data.PauseNs[i] && len(classes)==len(s.Data.BySize) && classes[1].Size>0 && classes[1]==s.Data.BySize[1]
	}
	func nilPointer()(failed bool){
		defer func(){failed=recover()!=nil}()
		runtime.ReadMemStats(nil)
		return
	}`, nil), "snapshot", "nilPointer")
}

func TestChannelSliceHeaders(t *testing.T) {
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, `
	type Bytes []byte
	func id[T any](x T)T{return x}
	func assign()bool{
		ch:=id(make(chan []int,2))
		a:=[]int{1,2}
		ch<-a
		b,ok:=<-ch
		b[0]=5
		if !ok||a[0]!=5{return false}
		b=nil
		ch<-a[:1]
		ch<-nil
		close(ch)
		v:=0
		for x:=range ch{
			if x==nil{v++}else{v+=x[0]}
			x=nil
		}
		c,ok:=<-ch
		return v==6&&!ok&&c==nil&&a[0]==5
	}
	func suspend()bool{
		ch:=make(chan Bytes)
		data:=Bytes{1,2,3}
		go func(){ch<-data}()
		select{
		case got:=<-ch:
			got[1]=7
			return len(got)==3&&data[1]==7
		}
	}
	func capture()bool{
		q:=make(chan []byte,2)
		data:=[]byte{4}
		push:=func(){q<-data}
		push();push()
		return (<-q)[0]==4&&(<-q)[0]==4&&data[0]==4
	}`, nil), "assign", "suspend", "capture")
	i := ixgotest.New(t, ixgotest.Compile(t, "var ch chan []byte;func hidden() chan []byte{return ch}", nil))
	if _, ok := i.Global("ch"); ok {
		t.Fatal("exposed a script-only channel")
	}
	if _, err := i.Bind("hidden"); err == nil {
		t.Fatal("bound a script-only channel")
	}
}

func TestByteSliceLimit(t *testing.T) {
	p := ixgotest.Compile(t, `func size(n int)int{
		a:=make([]byte,n,n+4)
		a=append(a,1)
		a=append(a,[]byte{2,3}...)
		a=append(a,"x"...)
		return len(a)
	}`, nil)
	f := ixgotest.Func(t, p, "size")
	if v, err := f.Call(x.Int(10 << 20)); err != nil || v.Int() != (10<<20)+4 {
		t.Fatal(v, err)
	}
	if _, err := f.Call(x.Int(1 << 26)); err == nil {
		t.Fatal("unbounded byte allocation")
	}
}

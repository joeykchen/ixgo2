//go:build !ixgo2_noreflect

package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReentrantAggregateBorrow(t *testing.T) {
	ixgotest.CheckBoundString(t, `
	type Row struct{N int}
	func run() string {
		rows:=[]Row{{38}}
		m:=map[string][]Row{"old":rows}
		touch(m,func(){
			if rows[0].N!=39 || m["new"][0].N!=39{panic("stale script")}
			delete(m,"old")
			m["new"][0].N+=2
		})
		if rows[0].N!=42 || len(m)!=1 || m["new"][0].N!=42{return "lost updates"}
		return "ok"
	}`, x.Bindings{
		"touch": func(v any, callback func()) {
			m := v.(map[string][]struct{ N int })
			row := &m["old"][0]
			row.N++
			m["new"] = m["old"]
			callback()
			if row.N != 41 || len(m) != 1 || &m["new"][0] != row {
				panic("stale host")
			}
			row.N++
		},
	}, "ok")
}

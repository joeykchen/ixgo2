package upstream

import (
	"reflect"
	"testing"
)

type Stub struct {
	Add, Sub func(int, int) int
}

func newExternalStub() *Stub {
	add := func(a, b int) int { return a + b }
	sub := reflect.MakeFunc(reflect.TypeOf(add), func(args []reflect.Value) []reflect.Value {
		return []reflect.Value{reflect.ValueOf(int(args[0].Int() - args[1].Int()))}
	})
	return &Stub{Add: add, Sub: sub.Interface().(func(int, int) int)}
}

func TestReplayExternFunc(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Path == "interp_test.go" && s.Test == "TestExternFunc" {
			got := replay(s, report)
			if got.Status != "match" || len(got.Calls) != 1 || got.Calls[0].Name != "main" {
				t.Fatalf("%+v", got)
			}
			return
		}
	}
	t.Fatal("missing TestExternFunc")
}

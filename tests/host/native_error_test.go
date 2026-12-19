package host_test

import (
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestNativeParsingAndErrors(t *testing.T) {
	nonzero := errors.New("nonzero")
	p := ixgotest.Compile(t, `
	func parse(s string)(int,error){
		n,err:=atoi(s)
		if err!=nil{return 0,wrap(s,err)}
		var args []any
		if n!=0{args=[]any{n}}
		return n,wrap(args...)
	}
	`, x.Bindings{
		"atoi": strconv.Atoi,
		"wrap": func(args ...any) error {
			if args == nil {
				return nil
			}
			if len(args) == 1 {
				return fmt.Errorf("number %d: %w", args[0], nonzero)
			}
			return fmt.Errorf("parse %s: %w", args[0], args[1].(error))
		},
	})
	fn := ixgotest.Func(t, p, "parse")
	for _, tc := range []struct {
		input string
		n     int
		err   error
	}{{"0", 0, nil}, {"42", 42, nonzero}, {"bad", 0, strconv.ErrSyntax}, {"0", 0, nil}} {
		v := ixgotest.Call(t, fn, x.String(tc.input)).Results()
		got, _ := v[1].Interface().(error)
		if v[0].Int() != tc.n || !errors.Is(got, tc.err) {
			t.Fatalf("%q: %v", tc.input, v)
		}
	}
}

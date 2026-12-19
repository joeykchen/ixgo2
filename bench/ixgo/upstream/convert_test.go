package upstream

import ixgo2 "github.com/joeykchen/ixgo2/runtime"

// The upstream host uses anonymous records with private fields. Exercise
// the same native functions in both interpreters.
type pairPoint = struct{ x, y int }

func plusPoint(n int, p pairPoint) int   { return n + p.x + p.y }
func timesPoint(n int, p *pairPoint) int { return n * (p.x + p.y) }
func pointFromCall(c ixgo2.FunctionCall) pairPoint {
	return pairPoint{c.Field(1, 0).Int(), c.Field(1, 1).Int()}
}
func bindConverted(hosts ixgo2.Bindings) {
	hosts["mytest1"] = ixgo2.DirectFunc(func(c ixgo2.FunctionCall) ixgo2.Value {
		return ixgo2.Int(plusPoint(c.Arg(0).Int(), pointFromCall(c)))
	})
	hosts["mytest2"] = ixgo2.DirectFunc(func(c ixgo2.FunctionCall) ixgo2.Value {
		p := pointFromCall(c)
		return ixgo2.Int(timesPoint(c.Arg(0).Int(), &p))
	})
}

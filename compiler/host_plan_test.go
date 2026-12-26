//go:build !ixgo2_noreflect

package compiler

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestReflectedHostPlan(t *testing.T) {
	const code = `package main
func run(x float64)float64{return mix(x,2,3,4)+mix(x,5,6,7)}`
	type mix = func(float64, float64, float64, float64) float64
	var raw mix = func(a, b, c, d float64) float64 { return a*b + c*d }
	h := engine.Bindings{"mix": raw}
	p, err := Compile("mix.go", code, h)
	if err != nil {
		t.Fatal(err)
	}
	plan := namedPlan(t, p.ExplainPlan(), "run")
	if plan.DirectHosts != 2 || plan.ReflectedHosts != 2 || strings.Count(plan.ReflectedSites, "(mix)") != 2 {
		t.Fatal(plan)
	}
	static := engine.HostFunc[mix](func(engine.CallFrame) {})
	q := relinkHostProgram(t, p, engine.Bindings{"mix": static})
	got := namedPlan(t, q.ExplainPlan(), "run")
	if got.DirectHosts != 2 || got.ReflectedHosts != 0 || got.ReflectedSites != "" {
		t.Fatal(got)
	}
	again := namedPlan(t, relinkHostProgram(t, q, h).ExplainPlan(), "run")
	if again != plan {
		t.Fatal(again, plan)
	}
}

//go:build !race

package main

import "testing"

func TestGeneratedCostHelperAllocations(t *testing.T) {
	run := costRunner(t, "GeneratedPure", "ViaHelper")
	if allocs := testing.AllocsPerRun(100, run); allocs != 0 {
		t.Fatalf("64 calls via helper allocated %v times, want 0", allocs)
	}
}

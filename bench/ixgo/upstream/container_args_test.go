package upstream

import (
	"slices"
	"testing"
)

func TestReplayContainerInputs(t *testing.T) {
	data := scanCorpus(t)
	for _, tc := range []struct {
		path, test, fn, status string
		size                   int
		contains               []string
	}{
		{"execution_test.go", "TestAppendLengthOverflowDiagnostic", "Run", "panic_match", 3, []string{"<nil>:<nil>"}},
		{"interp_memo_test.go", "TestGCGlobalChannelReceive", "receive", "match", 8, []string{"chan0=[] closed=false", "int:42", "chan0=[] closed=true", "int:0"}},
		{"instruction_test.go", "TestDescriptionSideEffectMetadata", "send", "panic_match", 3, []string{"chan0=[42 1] closed=false", "chan0=[] closed=true"}},
		{"instruction_test.go", "TestDescriptionBoundsMetadata", "all", "match", 8, []string{"arg0=[]int:[]int{0, 1, 2}", "[]int:[]int{0, 1, 2}"}},
	} {
		t.Run(tc.test, func(t *testing.T) {
			src := mainScript(t, data, tc.path, tc.test)
			r := replay(src, data)
			for _, c := range r.Calls {
				if c.Name != tc.fn {
					continue
				}
				if c.Status != tc.status || len(c.Reference.Values) != tc.size {
					t.Fatalf("%+v", c)
				}
				for _, want := range tc.contains {
					if !slices.Contains(c.Reference.Values, want) {
						t.Fatalf("want %q in %+v", want, c)
					}
				}
				return
			}
			t.Fatalf("missing %s in %+v", tc.fn, r)
		})
	}
}

func TestContainerProbeShapes(t *testing.T) {
	// Unsupported element types must not be sampled as scalar containers.
	if got := entries(`package main
 func a(chan *int){}
 func b([]*int){}
 func c([2]*int){}
 func d(chan []int){}
 `); len(got) != 0 {
		t.Fatalf("unexpected probes: %v", got)
	}
	for _, tc := range []struct {
		args    string
		want    []string
		literal bool
	}{
		{"c [2]int", []string{"[2]int"}, true},
		{"s []struct{}, xs []int, b []byte, c chan int", []string{"[]struct{}", "[]int", "[]uint8", "chan int"}, false},
	} {
		got := entries("package main;func take(" + tc.args + "){}")
		if len(got) != 1 || got[0].name != "take" || !slices.Equal(got[0].params, tc.want) || (got[0].literal != nil) != tc.literal {
			t.Errorf("probes for %s: %v", tc.args, got)
		}
	}
}

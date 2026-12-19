package upstream

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

// Keep the original source byte-for-byte. A newline before a closing brace
// would hide the branch parsing difference. Only the exact v1.8.0
// diagnostics count as known frontend rejections.
func TestXGoFrontendVersions(t *testing.T) {
	inputs := [4]int{0, 1, 5, 2}
	cases := map[string]struct {
		legacy string
		values [4]int
	}{
		"range_int":   {"main.xgo:2:50: undefined: continue", [4]int{0, 0, 8, 1}},
		"label_break": {"main.xgo:2:71: undefined: break\nmain.xgo:2:27: label outer defined and not used", [4]int{0, 1, 1, 1}},
		"goto":        {"main.xgo:2:30: undefined: goto\nmain.xgo:2:45: label done defined and not used", [4]int{0, 2, 6, 3}},
		"generics":    {"main.xgo:2:8: expected '(', found '[' (and 3 more errors)", [4]int{0, 1, 5, 2}},
	}
	raw, err := os.ReadFile("../../parity/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples [][3]string
	if err := json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	for _, sample := range samples {
		name := sample[0]
		tc, ok := cases[name]
		if !ok {
			continue
		}
		delete(cases, name)
		t.Run(name, func(t *testing.T) {
			src := "package main\n" + sample[2]
			goProg, err := compiler.Compile("main.go", src, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkFrontendFrames(t, goProg, inputs, tc.values)
			ref, refErr := loadReferenceFiles(ixgo.NewContext(ixgo.SupportMultipleInterp), "main", map[string]string{"main.xgo": src})
			if refErr == nil {
				defer ref.UnsafeRelease()
			}
			p, err := (xgo.Host{}).Compile(map[string][]byte{"main.xgo": []byte(src)})
			if refErr != nil || err != nil {
				prefix := "XGo compile: "
				if name == "generics" {
					prefix = "XGo parse: /project/"
				}
				if refErr == nil || err == nil || refErr.Error() != tc.legacy || err.Error() != prefix+tc.legacy {
					t.Fatalf("ixgo: %v, ixgo2: %v", refErr, err)
				}
				t.Log("matched XGo v1.8.0 rejection:", refErr)
				return
			}
			if err := ref.RunInit(); err != nil {
				t.Fatal(err)
			}
			checkFrontendFrames(t, p, inputs, tc.values)
			for j, n := range inputs {
				want := tc.values[j]
				if got, err := ref.RunFunc("Frame", n); err != nil || got != want {
					t.Fatalf("ixgo Frame(%d) = %v, %v, want int(%d)", n, got, err, want)
				}
			}
			t.Log("executed Frame:", tc.values)
		})
	}
	if len(cases) != 0 {
		t.Fatalf("missing fixtures: %v", cases)
	}
}

func checkFrontendFrames(t *testing.T, p *ixgo2.Program, inputs, values [4]int) {
	t.Helper()
	for k, program := range []*ixgo2.Program{p, cachedProgram(t, p)} {
		i, err := program.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("Frame")
		if err != nil {
			t.Fatal(err)
		}
		for j, n := range inputs {
			got, err := invoke(f, 1, ixgo2.Int(n))
			if err != nil || got.Interface() != values[j] {
				t.Fatalf("ixgo2 loaded=%v Frame(%d) = %v, %v, want int(%d)", k == 1, n, got, err, values[j])
			}
		}
	}
}

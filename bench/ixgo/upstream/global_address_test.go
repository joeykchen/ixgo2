package upstream

import "testing"

func TestReplayGlobalAddress(t *testing.T) {
	for file, test := range map[string]string{
		"context_test.go":  "TestInterpPublicAPI",
		"bytecode_test.go": "TestBytecodePublicSymbols",
	} {
		t.Run(test, func(t *testing.T) {
			src := symbolSource(t, file, test)
			ref := loadReference(t, src)
			_, i := compileSymbols(t, "main.go", src)
			for _, name := range []string{"V", "Add", "missing"} {
				want, ok := ref.GetVarAddr(name)
				ptr, got := i.GlobalAddr(name)
				if got != ok || !ok && (want != nil || ptr != nil) {
					t.Fatal(name, got, ok)
				}
				if !ok {
					continue
				}
				a, b := ptr.(*int), want.(*int)
				if *a != *b {
					t.Fatal(name, *a, *b)
				}
				*a++
				*b++
				check, _ := i.Global(name)
				if check.Int() != *b {
					t.Fatal(name, check, *b)
				}
				if alias, _ := i.GlobalAddr("main." + name); alias != ptr {
					t.Fatal("alias does not share storage")
				}
			}
		})
	}
}

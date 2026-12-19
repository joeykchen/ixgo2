package xgofront_test

import (
	"bytes"
	"testing"

	"github.com/goplus/gogen"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestPackageViews(t *testing.T) {
	files := map[string][]byte{"Flow.gox": []byte("echo 42\n")}
	cfg := xgofront.Config{}
	want, err := cfg.Generate(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, treeFirst := range []bool{false, true} {
		p, err := cfg.Parse(files)
		if err != nil {
			t.Fatal(err)
		}
		check := func() {
			got, err := p.ToSource()
			if err != nil || !bytes.Equal(append([]byte(gogen.GeneratedHeader), got...), want) {
				t.Fatalf("%s: %v", got, err)
			}
		}
		if !treeFirst {
			check()
		}
		src, err := p.AST()
		if err != nil {
			t.Fatal(err)
		}
		check()
		again, err := p.AST()
		if err != nil || again != src {
			t.Fatal("unexpected second tree", err)
		}
		runAST(t, src, nil, "42\n")
	}
}

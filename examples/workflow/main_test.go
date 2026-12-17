package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbedded(t *testing.T) {
	var out bytes.Buffer
	if err := run(nil, &out); err != nil || out.String() != "42\n" {
		t.Fatalf("output %q, error %v", out.String(), err)
	}
}

func TestDirectory(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"main.flow":  "var total int\ntotal = 10\n",
		"Report.job": "emit triple(plusOne(total))\n",
		"math.xgo":   "package main\nfunc plusOne(n int) int { return n+1 }\n",
		"note.txt":   "not source",
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := run([]string{dir}, &out); err != nil || out.String() != "33\n" {
		t.Fatalf("output %q, error %v", out.String(), err)
	}
	if err := run([]string{t.TempDir()}, &out); err == nil || !strings.Contains(err.Error(), "main.flow") {
		t.Fatalf("missing main.flow: %v", err)
	}
}

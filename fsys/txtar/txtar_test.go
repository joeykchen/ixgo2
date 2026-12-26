package txtar

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSourceFiles(t *testing.T) {
	for _, tc := range []struct {
		data            string
		names, contents []string
		implicit        bool
	}{
		{"\u00a0\n", nil, nil, false},
		{"\nprint 1", []string{"main.spx"}, []string{"\nprint 1\n"}, true},
		{"\n-- foo.go --\r\nline\r\n-- 蓝/1.gox --", []string{"foo.go", "蓝/1.gox"}, []string{"line\r\n", ""}, false},
		{"echo 3\n-- x/x --\nhi\n-- foo.go --\n\n", []string{"main.spx", "x/x", "foo.go"}, []string{"echo 3\n", "hi\n", "\n"}, true},
	} {
		s, err := SplitFiles([]byte(tc.data), "main.spx")
		if err != nil || s.ProgName != "main.spx" || s.NoHeader != tc.implicit || !slices.Equal(s.Files, tc.names) || s.Data("missing") != nil {
			t.Fatal(tc, s, err)
		}
		tree, err := s.FS()
		if err != nil {
			t.Fatal(err)
		}
		if err := fstest.TestFS(tree, tc.names...); err != nil {
			t.Fatal(err)
		}
		for j, name := range tc.names {
			data, err := fs.ReadFile(tree, name)
			if err != nil || string(data) != tc.contents[j] || string(s.Data(name)) != tc.contents[j] {
				t.Fatal(tc, name, data, err)
			}
		}
	}
}

func TestArchiveLimits(t *testing.T) {
	var b strings.Builder
	b.WriteString("source\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "-- %d --\n", i)
		s, err := SplitFiles([]byte(b.String()), "prog.go")
		if i < 20 {
			if err != nil || len(s.Files) != i+1 {
				t.Fatal(i, s, err)
			}
		} else if err == nil || err.Error() != "too many files in txtar archive (21 exceeds limit of 20)" {
			t.Fatal(err)
		}
	}
	for _, name := range []string{strings.Repeat("名", 66) + "go", strings.Repeat("d/", 9) + "file", "foo..bar", "x\x7f"} {
		if _, err := SplitFiles([]byte("-- "+name+" --\n"), ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a//b", "a/./b", "a/../b", "dir/", "/a", ".", "../x", "a\\b", "a\tb", "x\x00x", "x\x1fy", strings.Repeat("名", 67), strings.Repeat("d/", 10) + "file"} {
		if _, err := SplitFiles([]byte("-- "+name+" --\n"), ""); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestDuplicateFileNames(t *testing.T) {
	for _, data := range []string{
		"-- file.go --\none\n-- file.go --\ntwo\n",
		"header\n-- prog.go --\nbody\n",
	} {
		if _, err := SplitFiles([]byte(data), "prog.go"); err == nil || !strings.Contains(err.Error(), "duplicate file name") {
			t.Fatalf("duplicate archive accepted: %v", err)
		}
	}
}

func TestPathDiagnostics(t *testing.T) {
	suffix := strings.Repeat("dir/", 9) + "name.go"
	for _, tc := range []struct{ prefix, format string }{
		{"../", "file name %q too deep"},
		{"./", "invalid file name %q"},
		{"/", "invalid file name %q"},
	} {
		name := tc.prefix + suffix
		_, err := SplitFiles([]byte("-- "+name+" --\n"), "main.go")
		if err == nil || err.Error() != fmt.Sprintf(tc.format, name) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestFileTreeConflicts(t *testing.T) {
	for _, src := range []string{"source", "-- f --\n-- f/x --\n", "-- f/x --\n-- f --\n"} {
		s, err := SplitFiles([]byte(src), "../input")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.FS(); err == nil {
			t.Fatalf("accepted as FS: %q", src)
		}
	}
}

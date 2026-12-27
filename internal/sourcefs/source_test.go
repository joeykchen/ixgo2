package sourcefs

import (
	"slices"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
)

func TestSourceFileNames(t *testing.T) {
	for _, tc := range []struct {
		name       string
		goFile     bool
		testGoFile bool
	}{
		{"main.go", true, false},
		{"main_test.go", true, true},
		{"main.spx", false, false},
	} {
		if got := isGoFile(tc.name); got != tc.goFile {
			t.Errorf("isGoFile(%q) = %v, want %v", tc.name, got, tc.goFile)
		}
		if got := isTestGoFile(tc.name); got != tc.testGoFile {
			t.Errorf("isTestGoFile(%q) = %v, want %v", tc.name, got, tc.testGoFile)
		}
	}
}

func TestPackageFile(t *testing.T) {
	accept := packageFile(func(name string) bool { return name == "asset.txt" }, false)
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"main.go", true},
		{"main_test.go", false},
		{"asset.txt", true},
		{"other.txt", false},
	} {
		if got := accept(tc.name); got != tc.want {
			t.Errorf("packageFile(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestContainsAny(t *testing.T) {
	needles := [][]byte{[]byte("quoted"), []byte("raw")}
	if !containsAny([]byte("raw source"), needles...) {
		t.Fatal("containsAny missed a matching needle")
	}
	if containsAny([]byte("source"), needles...) {
		t.Fatal("containsAny accepted a missing needle")
	}
}

func TestReadPackage(t *testing.T) {
	dir := fstest.MapFS{
		"main.go":      {Data: []byte("package pkg")},
		"skip.go":      {Data: []byte("//go:build cgo\n\npackage pkg")},
		"more_test.go": {Data: []byte("package pkg_test")},
		"other.txt":    {Data: []byte("ignored")},
	}
	ctx, err := NewContext(buildcfg.Target{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := ReadPackage[string](ctx, dir, nil, false)
	if err != nil || len(files) != 1 || files["main.go"] != "package pkg" {
		t.Fatalf("Go package = %#v, %v", files, err)
	}
	tests, err := ReadPackage[[]byte](ctx, dir, nil, true)
	if err != nil || len(tests) != 2 || string(tests["main.go"]) != files["main.go"] || string(tests["more_test.go"]) != "package pkg_test" {
		t.Fatalf("test package = %#v, %v", tests, err)
	}
}

func TestReadModuleModes(t *testing.T) {
	root := fstest.MapFS{"go.mod": {Data: []byte("module example.test\ngo 1.26\nreplace example.test/old => ./new\n")}}
	for _, tc := range []struct {
		versioned bool
		path      string
		goVersion string
	}{
		{false, "example.test", ""},
		{true, "example.test", "go1.26"},
	} {
		m, err := ReadModule(root, tc.versioned)
		if err != nil || m.Path != tc.path || m.GoVersion != tc.goVersion {
			t.Fatalf("ReadModule(%v) = %#v, %v", tc.versioned, m, err)
		}
	}
}

func TestCrossCompileTags(t *testing.T) {
	got := crossCompileTags([]string{"goexperiment.rangefunc", "amd64.v1"}, "arm64.v8.0")
	want := []string{"goexperiment.rangefunc", "arm64.v8.0"}
	if !slices.Equal(got, want) {
		t.Fatalf("crossCompileTags = %v, want %v", got, want)
	}
}

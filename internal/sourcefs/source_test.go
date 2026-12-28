package sourcefs

import (
	"go/build"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
)

func TestReadModuleModes(t *testing.T) {
	root := fstest.MapFS{"go.mod": {Data: []byte("module example.test\ngo 1.26\nreplace example.test/old => ./new\n")}}
	for _, tt := range []struct {
		versioned bool
		want      string
	}{
		{false, ""},
		{true, "go1.26"},
	} {
		m, err := ReadModule(root, tt.versioned)
		if err != nil || m.Path != "example.test" || m.GoVersion != tt.want {
			t.Errorf("ReadModule(%v) = %+v, %v, want example.test with version %q", tt.versioned, m, err, tt.want)
		}
	}
}

func TestCrossCompileTags(t *testing.T) {
	arch, feature := "amd64", "amd64.v1"
	if build.Default.GOARCH == arch {
		arch, feature = "arm64", "arm64.v8.0"
	}
	var want []string
	for _, tag := range build.Default.ToolTags {
		if strings.HasPrefix(tag, "goexperiment.") {
			want = append(want, tag)
		}
	}
	want = append(want, feature)
	ctx, err := NewContext(buildcfg.Target{GOOS: "linux", GOARCH: arch}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ctx.ToolTags, want) {
		t.Errorf("linux/%s tool tags = %v, want %v", arch, ctx.ToolTags, want)
	}
}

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

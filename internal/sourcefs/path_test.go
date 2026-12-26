package sourcefs

import (
	"testing"
	"testing/fstest"
)

func TestLocalImportPath(t *testing.T) {
	for _, tc := range []struct {
		module, name, rel string
		local, wantErr    bool
	}{
		{"", "example/pkg", "", false, false},
		{"example", "other/pkg", "", false, false},
		{"example", "example/pkg", "pkg", true, false},
		{"example", "example", "", true, true},
		{"example", "example/../pkg", "", true, true},
	} {
		rel, local, err := localImportPath(tc.module, tc.name)
		if rel != tc.rel || local != tc.local || tc.wantErr != (err != nil) {
			t.Fatalf("localImportPath(%q, %q) = %q, %v, %v", tc.module, tc.name, rel, local, err)
		}
	}
}

func TestLocalDirPropagatesPathErrors(t *testing.T) {
	root := fstest.MapFS{}
	for _, name := range []string{"example", "example/../pkg"} {
		if _, err := LocalDir(root, "example", name); err == nil {
			t.Errorf("LocalDir(%q) accepted invalid local import", name)
		}
	}
}

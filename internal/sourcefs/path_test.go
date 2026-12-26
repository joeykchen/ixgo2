package sourcefs

import (
	"testing"
	"testing/fstest"
)

func TestLocalDir(t *testing.T) {
	root := fstest.MapFS{"pkg/main.go": {Data: []byte("package pkg")}}
	for _, tc := range []struct {
		module, name   string
		local, wantErr bool
	}{
		{"", "example/pkg", false, false},
		{"example", "example2/pkg", false, false},
		{"example", "example/pkg", true, false},
		{"example", "example", false, true},
		{"example", "example/.", false, true},
		{"example", "example/../pkg", false, true},
		{"example", "example/pkg\\file", false, true},
	} {
		dir, err := LocalDir(root, tc.module, tc.name)
		if (dir != nil) != tc.local || (err != nil) != tc.wantErr {
			t.Errorf("LocalDir(%q, %q) = %v, %v", tc.module, tc.name, dir, err)
		}
	}
}

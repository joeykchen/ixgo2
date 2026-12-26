package xgofront_test

import (
	"go/types"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestConfigCloneOwnsPackageMaps(t *testing.T) {
	original := xgofront.Config{
		Builtins:     map[string]*types.Signature{"Print": nil},
		Declarations: map[string]string{"pkg": "package pkg"},
		SourceDirs:   map[string]fs.FS{"pkg": fstest.MapFS{}},
	}
	clone := original.Clone()
	clone.Builtins["Print"] = nil
	clone.Builtins["New"] = nil
	clone.Declarations["pkg"] = "changed"
	clone.SourceDirs["new"] = fstest.MapFS{}

	if len(original.Builtins) != 1 || original.Declarations["pkg"] != "package pkg" {
		t.Fatalf("clone changed original package maps: %#v %#v", original.Builtins, original.Declarations)
	}
	if original.SourceDirs["new"] != nil {
		t.Fatalf("clone changed original source directories: %#v", original.SourceDirs)
	}
}

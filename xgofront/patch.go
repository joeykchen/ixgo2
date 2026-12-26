package xgofront

import (
	"fmt"
	"go/types"
)

// WithPatch exposes the exported declarations of patch at path without
// modifying the importer's package. A patch declaration wins on collision.
// XGo writes references using the defining package's path. Type-check the
// patch at path to merge its imports, or at a distinct path to keep them
// separate. Supply the same package layout to the execution environment.
func WithPatch(base types.Importer, path string, patch *types.Package) (types.Importer, error) {
	if base == nil || patch == nil || !patch.Complete() || patch.Path() == "" || path == "" {
		return nil, fmt.Errorf("XGo patch: expected an importer, target path and complete patch")
	}
	original, err := base.Import(path)
	if err != nil {
		return nil, err
	}
	if original == nil || !original.Complete() {
		return nil, fmt.Errorf("XGo patch: incomplete package %q", path)
	}
	view := types.NewPackage(path, original.Name())
	insertExported(view, patch)
	insertExported(view, original)
	view.MarkComplete()
	return importFunc(func(name string) (*types.Package, error) {
		switch name {
		case path:
			return view, nil
		case patch.Path():
			return patch, nil
		}
		return base.Import(name)
	}), nil
}

func insertExported(dst, src *types.Package) {
	for _, name := range src.Scope().Names() {
		obj := src.Scope().Lookup(name)
		if obj.Exported() {
			dst.Scope().Insert(obj)
		}
	}
}

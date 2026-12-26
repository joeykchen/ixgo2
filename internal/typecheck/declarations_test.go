package typecheck

import (
	"go/token"
	"testing"
)

func TestDeclarationsIgnoreFunctionBodies(t *testing.T) {
	files := token.NewFileSet()
	pkg, file, err := Declarations(files, "native", "package native\nfunc Exported() { missing() }")
	if err != nil || pkg == nil || file == nil {
		t.Fatalf("declaration check = %v, package=%v, file=%v", err, pkg, file)
	}
	if files.File(file.Pos(0)) != file {
		t.Fatal("declaration file was not retained")
	}
}

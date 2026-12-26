package main

import (
	"fmt"
	"go/token"
	"go/types"
	"io"
	"path/filepath"
)

type skipReport struct {
	out       io.Writer
	positions *token.FileSet
}

func (r *skipReport) report(path, receiver string, obj types.Object, err error) {
	if r == nil {
		return
	}
	if receiver != "" {
		path += "." + receiver
	}
	location := ""
	if pos := r.positions.PositionFor(obj.Pos(), false); pos.IsValid() && pos.Filename != "" {
		location = fmt.Sprintf(" (%s:%d)", filepath.Base(pos.Filename), pos.Line)
	}
	fmt.Fprintf(r.out, "skip %s.%s%s: %v\n", path, obj.Name(), location, err)
}

package xgo

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"runtime"
	"runtime/debug"

	"github.com/joeykchen/ixgo2/fsys"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/runtime/bundle"
)

// Outputs selects the files produced by Write. Image is required.
// Omit Manifest to build a bare image, or Plan to skip the diagnostic plan.
// Tags and Tools describe the player build and any additional tools.
type Outputs struct {
	Image, Manifest, Plan string
	Tags                  []string
	Tools                 map[string]string
}

// Keep publication entry points off Builder. A preview reflecting on a
// generic builder can otherwise retain the entire image writer.

// Write compiles the project once and checks it against the player's host.
// It validates the selected inputs, resource digests and output paths before
// writing any files. The result is the sidecar SHA-256, or "" for a bare image.
func Write[T any](b *Builder[T], dir fs.FS, player bundle.Loader[T], out Outputs, opts ...Option) (string, error) {
	if dir == nil || out.Image == "" {
		return "", fs.ErrInvalid
	}
	dir, err := fsys.GuardOutputs(dir, out.Image, out.Plan, out.Manifest)
	if err != nil {
		return "", err
	}
	pub, err := Publish(b, dir, player.Host, opts...)
	if err != nil {
		return "", err
	}
	var data []byte
	if out.Manifest != "" {
		data, err = pub.sidecar(dir, player.Spec, player.Host, out)
		if err != nil {
			return "", err
		}
	}
	if out.Plan != "" {
		if err := fsys.WritePlan(out.Plan, out.Image, pub.Linked, player.Spec.Name); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(out.Image, pub.Data, 0644); err != nil || data == nil {
		return "", err
	}
	if err := os.WriteFile(out.Manifest, data, 0644); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (pub Publication) sidecar(dir fs.FS, spec bundle.Spec, host ixgo2.Host, out Outputs) ([]byte, error) {
	info, _ := debug.ReadBuildInfo()
	ix := bundle.ModuleVersion(info, "github.com/joeykchen/ixgo2")
	m := bundle.Release{
		Image: pub.Manifest, Host: spec.Name,
		SourceSHA256: pub.SourceSHA256, APISHA256: pub.APISHA256,
		Tools: map[string]string{
			"go": runtime.Version(), "xgo": bundle.ModuleVersion(info, "github.com/goplus/xgo"),
			"ixgo2": ix, "ixgo2gen": ix,
		},
		Tags:       append([]string{}, out.Tags...),
		Extensions: map[string]string{}, Assets: map[string]string{},
	}
	maps.Copy(m.Tools, out.Tools)
	for _, path := range host.ExtensionPaths() {
		m.Extensions[path] = bundle.ModuleVersion(info, path)
	}
	if spec.Resources != nil {
		files, err := spec.Resources.Digests(dir)
		if err != nil {
			return nil, err
		}
		m.Assets = files
	}
	if err := spec.Validate(m, host); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

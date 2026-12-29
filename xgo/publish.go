package xgo

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"

	"github.com/joeykchen/ixgo2/fsys"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/runtime/bundle"
)

// Publication links the exact image produced from the selected entry files.
// The SHA-256 digests cover those files and the API archive before source
// hooks run. Dependencies and native implementations are outside their scope.
type Publication struct {
	ixgo2.Publication
	SourceSHA256 string
	APISHA256    string
}

// Publish selects files for the player's target, compiles them as in
// Builder.Open and checks the final image against the player. It does not
// call Wrap, run initializers or write any files. A failed build or link
// returns an empty publication. Keep Publish and Write off the method set
// so source-only previews can drop the bytecode writer.
func Publish[T any](b *Builder[T], dir fs.FS, target ixgo2.Host, opts ...Option) (Publication, error) {
	h, files, err := b.read(dir, target.Target, opts)
	if err != nil {
		return Publication{}, err
	}

	hash := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(hash, "%q %x\n", name, sha256.Sum256(files[name]))
	}
	api := sha256.Sum256(h.Frontend.API)
	code, _, err := b.compile(h, files, false)
	if err != nil {
		return Publication{}, err
	}
	pub, err := ixgo2.Publish(code, target)
	if err != nil {
		return Publication{}, err
	}
	return Publication{
		Publication:  pub,
		SourceSHA256: fmt.Sprintf("%x", hash.Sum(nil)),
		APISHA256:    fmt.Sprintf("%x", api),
	}, nil
}

// Outputs selects the files produced by Write. Image is required.
// Omit Manifest to build a bare image, or Plan to skip the diagnostic plan.
// Tags and Tools describe the player build and any additional tools.
type Outputs struct {
	Image, Manifest, Plan string
	Tags                  []string
	Tools                 map[string]string
}

// ReleaseDir selects the standard image and sidecar read by Loader.Open.
// Pass an existing directory. Use Outputs directly for other layouts.
func ReleaseDir(dir string) Outputs {
	if dir == "" {
		return Outputs{}
	}
	return Outputs{
		Image:    filepath.Join(dir, bundle.BytecodeFile),
		Manifest: filepath.Join(dir, bundle.ManifestFile),
	}
}

// Write compiles the project once and checks it against the player's host.
// It validates the selected inputs, resource digests and output paths before
// writing any files. The result is the sidecar SHA-256, or "" for a bare image.
// Build and playback can use different program types. Neither Wrap runs here.
func Write[T, P any](b *Builder[T], dir fs.FS, player bundle.Loader[P], out Outputs, opts ...Option) (string, error) {
	if dir == nil || out.Image == "" {
		return "", fs.ErrInvalid
	}
	guarded, err := out.guard(dir)
	if err != nil {
		return "", err
	}
	pub, err := Publish(b, guarded, player.Host, opts...)
	if err != nil {
		return "", err
	}
	plan, err := fsys.PlanOutput(out.Plan, pub.Linked, player.Spec.Name)
	if err != nil {
		return "", err
	}
	var pin string
	manifest := fsys.Output{Path: out.Manifest, Mode: 0644, Prepare: func() ([]byte, error) {
		data, err := pub.sidecar(dir, player.Spec, player.Host, out)
		if err != nil {
			return nil, err
		}
		pin = fmt.Sprintf("%x", sha256.Sum256(data))
		return data, nil
	}}
	image := fsys.Output{Path: out.Image, Data: pub.Data, Mode: 0644}
	if err := fsys.WriteOutputs(plan, image, manifest); err != nil {
		return "", err
	}
	return pin, nil
}

func (out Outputs) guard(dir fs.FS) (fs.FS, error) {
	return fsys.GuardOutputs(dir, out.Image, out.Plan, out.Manifest)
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
		// The reservations now have identities. Reject a new output that
		// would change the resource inventory as soon as we wrote it.
		guarded, err := out.guard(dir)
		if err != nil {
			return nil, err
		}
		files, err := spec.Resources.Digests(guarded)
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

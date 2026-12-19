//go:build instruction

package upstream

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"runtime"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Both processes start with a clean registry. The loader receives only
// the two images, even when a previous test registered REPL builtins.
func TestReplayLoadedCrossProcess(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	const key, done = "IXGO2_IMAGE_STAGE", "both loaded Run methods returned 42"
	var data [2][]byte
	names := [2]string{"reference.ixbc", "candidate.ixbc"}
	switch os.Getenv(key) {
	case "write":
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		data = processImages(t, mode, string(src))
		for j, name := range names {
			if err := os.WriteFile(name, data[j], 0600); err != nil {
				t.Fatal(err)
			}
		}
		return
	case "read":
		for j, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			data[j] = b
		}
	default:
		src := symbolSource(t, "bytecode_test.go", "TestBytecodeCrossProcess")
		if runtime.GOOS != "js" {
			dir := t.TempDir()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			for _, step := range []string{"write", "read"} {
				cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.run=^TestReplayLoadedCrossProcess$")
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), key+"="+step, "IXGO_TEST_ROOT=")
				if step == "write" {
					cmd.Stdin = bytes.NewBufferString(src)
				}
				if out, err := cmd.CombinedOutput(); err != nil || step == "read" && !bytes.Contains(out, []byte(done)) {
					t.Fatalf("%s: %v\n%s", step, err, out)
				}
			}
			return
		}
		data = processImages(t, mode, src)
	}
	for _, budget := range []int{limit, 1} {
		program, err := x.LoadBytecode(data[1])
		if err != nil {
			t.Fatal(err)
		}
		pair := loadedPair(t, data[0], mode, program, budget)
		want := pair.run("Run")
		if got := pair.call("Run").Int(); got != 42 || got != want {
			t.Fatal(got, want)
		}
	}
	t.Log(done)
}

func processImages(t *testing.T, mode ixgo.Mode, src string) (data [2][]byte) {
	t.Helper()
	const file = "removed_source.go"
	data[0], _ = exportSource(t, file, src, mode)
	p, err := compiler.Compile(file, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	data[1], err = x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data[0], []byte(src)) || bytes.Contains(data[1], []byte(src)) {
		t.Fatal("source in bytecode")
	}
	return data
}

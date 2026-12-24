package daemoncli

// Attacks of the review of cw3 A2, second look, on the digest of the running program.

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

const ownBinaryHelper = "HFS_OWN_BINARY_HELPER"

// TestOwnBinaryHelper is the program of the next test: it says that it runs, waits for a
// line and then takes its digest.
func TestOwnBinaryHelper(t *testing.T) {
	if os.Getenv(ownBinaryHelper) == "" {
		t.Skip("only as a child")
	}
	_, _ = os.Stdout.WriteString("runs\n")
	_, _ = os.Stdin.Read(make([]byte, 1))
	digest, err := ownBinarySHA256(t.Context())
	if err != nil {
		digest = "none: " + err.Error()
	}
	_, _ = os.Stdout.WriteString("digest " + digest + "\n")
}

// A real process whose file changes before it takes the digest. The digest of the new
// file is never given; on Linux the right one always is.
func TestRunningProgramWhoseFileChanges(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	put := func(path string, raw []byte) {
		syscall.ForkLock.RLock() // no child may inherit the file while it is open for writing
		defer syscall.ForkLock.RUnlock()
		if err := os.WriteFile(path, raw, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(path string){
		"unchanged": func(string) {},
		"replaced":  func(p string) { put(p+".new", []byte("new")); must(os.Rename(p+".new", p)) },
		"deleted":   func(p string) { must(os.Remove(p)) },
		"renamed, another in its place": func(p string) {
			must(os.Rename(p, p+".old"))
			put(p, []byte("new"))
		},
		"directory swapped": func(p string) {
			must(os.Rename(filepath.Dir(p), filepath.Dir(p)+".old"))
			must(os.Mkdir(filepath.Dir(p), 0o700))
			put(p, []byte("new"))
		},
	} {
		path := filepath.Join(t.TempDir(), "bin", "homelabfs")
		must(os.Mkdir(filepath.Dir(path), 0o700))
		put(path, program)
		want := fileSHA256(t, path)
		cmd := exec.Command(path, "-test.run=^TestOwnBinaryHelper$")
		cmd.Env = append(os.Environ(), ownBinaryHelper+"=1")
		in, err := cmd.StdinPipe()
		must(err)
		out, err := cmd.StdoutPipe()
		must(err)
		must(cmd.Start())
		if _, err := io.ReadFull(out, make([]byte, len("runs\n"))); err != nil {
			t.Fatal(err)
		}
		change(path)
		_, _ = in.Write([]byte("\n"))
		said, _ := io.ReadAll(out)
		must(cmd.Wait())
		right := strings.Contains(string(said), "digest "+want+"\n")
		if !right && (runtime.GOOS == "linux" || !strings.Contains(string(said), "digest none: ")) {
			t.Errorf("%s: %q, want %s", name, said, want)
		}
	}
}

// D3: the same path twice is no proof that the file behind it is the running one, as the
// comment of binarySHA256 says. This test holds that limit. The kernel can go on naming a path that leads elsewhere by now: something was mounted over
// its directory, the process has another root directory, or the old file came back
// between the two questions. Then the digest is that of the other file.
func TestSamePathIsNoProofOfTheFile(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "homelabfs")
	if err := os.WriteFile(other, []byte("not the running program"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := binarySHA256(t.Context(), func() (string, error) { return other, nil })
	if err != nil || got != fileSHA256(t, other) {
		t.Errorf("%q, %v: if the file is proven now, correct the comment of binarySHA256", got, err)
	}
}

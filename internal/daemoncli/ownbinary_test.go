package daemoncli

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// fileSHA256 is computed here without the code under test.
func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// checkRootAndBinary compares what the daemon says with what a client sees of the root
// and with the program that runs this test.
func checkRootAndBinary(t *testing.T, n *admin.NFS, client *rpcClient, root []byte) {
	t.Helper()
	body, err := client.call(100003, 3, 1, opaque(nil, root))
	if err != nil || len(body) != 4+84 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("GETATTR: %v %x", err, body)
	}
	const fileid = 4 + 52 // after type, mode, nlink, uid, gid, size, used, rdev and fsid
	if seen := binary.BigEndian.Uint64(body[fileid:]); n.RootFileID == 0 || n.RootFileID != seen {
		t.Errorf("the daemon says that its root is inode %d, a client sees %d", n.RootFileID, seen)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if want := fileSHA256(t, self); n.BinarySHA256 != want {
		t.Errorf("binary %q, want %q", n.BinarySHA256, want)
	}
}

func TestBinarySHA256IsOfTheRunningFile(t *testing.T) {
	dir := t.TempDir()
	program, next := filepath.Join(dir, "program"), filepath.Join(dir, "next")
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(program, "old")
	want := fileSHA256(t, program)
	if got, err := binarySHA256(func() (string, error) { return program, nil }); err != nil || got != want {
		t.Fatalf("%q, %v", got, err)
	}
	// Replaced after the kernel named the path and before the file is open. The kernel
	// then no longer names that path.
	for name, second := range map[string]func() (string, error){
		"no path":      func() (string, error) { return "", errors.New("no such file") },
		"another path": func() (string, error) { return next, nil },
	} {
		write(program, "old")
		write(next, "new")
		asked := false
		got, err := binarySHA256(func() (string, error) {
			if asked {
				return second()
			}
			asked = true
			if err := os.Rename(next, program); err != nil {
				t.Fatal(err)
			}
			return program, nil
		})
		if err == nil || got != "" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if got, err := binarySHA256(func() (string, error) { return filepath.Join(dir, "gone"), nil }); err == nil || got != "" {
		t.Errorf("%q, %v", got, err)
	}
}

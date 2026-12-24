package daemoncli

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"git.buetow.org/homelabfs/internal/admin"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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
func checkRootAndBinary(t *testing.T, c Config, client *rpcClient, root []byte) {
	t.Helper()
	n := readNFS(t, c)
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
	want := fileSHA256(t, self)
	for end := time.Now().Add(20 * time.Second); n.BinarySHA256 == "" && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		n = readNFS(t, c) // it comes after the first answers
	}
	if n.BinarySHA256 != want {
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
	if got, err := binarySHA256(t.Context(), func() (string, error) { return program, nil }); err != nil || got != want {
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
		got, err := binarySHA256(t.Context(), func() (string, error) {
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
	if got, err := binarySHA256(t.Context(), func() (string, error) { return filepath.Join(dir, "gone"), nil }); err == nil || got != "" {
		t.Errorf("%q, %v", got, err)
	}
}

// D2: neither the start nor a signal nor the end waits for the digest, here of a disk that
// hangs, and nfs-status leaves the field out.
func TestServingDoesNotWaitForTheDigest(t *testing.T) {
	withTestLoopback(t)
	hangs, asked := make(chan struct{}), make(chan struct{}, 1)
	t.Cleanup(func() { close(hangs) })
	was := takeOwnBinary
	takeOwnBinary = func(context.Context) (string, error) { asked <- struct{}{}; <-hangs; return "late", nil }
	t.Cleanup(func() { takeOwnBinary = was })
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	_, stop := startNFSServe(t, file) // returns with the ready line
	<-asked
	var out strings.Builder
	if err := Run(t.Context(), []string{"nfs-status", "--config", file}, &out, io.Discard); err != nil || strings.Contains(out.String(), "binary_sha256") || !strings.Contains(out.String(), `"root_file_id":`) {
		t.Fatalf("nfs-status: %v %s", err, out.String())
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "status"})
		if err != nil || r.Status == nil {
			t.Fatal(r, err)
		}
		if r.Status.Volumes[0].State != "SERVING" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("SIGUSR1 waits for the digest")
		}
	}
	begun := time.Now()
	_ = stop() // its error is the volume that was failed for good
	if took := time.Since(begun); took > 5*time.Second {
		t.Errorf("the end took %s", took)
	}
}

func TestOwnBinaryGivesUp(t *testing.T) {
	was := ownBinaryTimeout
	ownBinaryTimeout = 20 * time.Millisecond
	t.Cleanup(func() { ownBinaryTimeout = was })
	hangs := make(chan struct{})
	defer close(hangs)
	var b ownBinary
	var log strings.Builder
	logger := slog.New(slog.NewTextHandler(&log, nil))
	hung := func(context.Context) (string, error) { <-hangs; return "late", nil }
	stop := b.start(t.Context(), hung, logger)
	time.Sleep(200 * time.Millisecond)
	stop()
	if b.SHA256() != "" || !strings.Contains(log.String(), "deadline exceeded") {
		t.Errorf("%q, log %q", b.SHA256(), log.String())
	}
	log.Reset()
	ownBinaryTimeout = time.Minute
	b.start(t.Context(), hung, logger)() // the end of the daemon is no failure
	if b.SHA256() != "" || log.Len() != 0 {
		t.Errorf("%q, log %q", b.SHA256(), log.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := binarySHA256(ctx, os.Executable); err == nil || got != "" {
		t.Errorf("a read went on after its end: %q, %v", got, err)
	}
}

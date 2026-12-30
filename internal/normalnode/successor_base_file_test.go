package normalnode

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"golang.org/x/sys/unix"
)

// Whatever else lies there is refused by name: a base has to be a private file of this user (review of T14, L2).
func TestTheBaseIsAPrivateFile(t *testing.T) {
	x := newInheriting(t, 975)
	var file bytes.Buffer
	if err := x.k.view.WriteBase(&file, x.k.hash); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files, err := NewSuccessorFiles(filepath.Join(dir, "authority"), id(1))
	if err != nil {
		t.Fatal(err)
	}
	path := files.BasePath(x.k.hash)
	refused := func(what string) {
		t.Helper()
		if v, err := files.base(x.k.hash); v != nil || !errors.Is(err, ErrBaseFile) {
			t.Errorf("%s: a view %t, %v", what, v != nil, err)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(path, 0o700))
	refused("a directory")
	must(unix.Mkfifo(path, 0o600))
	refused("a pipe")
	other := filepath.Join(dir, "other")
	must(os.WriteFile(other, file.Bytes(), 0o600))
	must(os.Symlink(other, path))
	refused("a symbolic link")
	f, err := os.Create(path)
	must(err)
	must(f.Truncate(maxBaseBytes + 1))
	must(f.Close())
	refused("too large")
	must(os.WriteFile(path, append(slices.Clone(file.Bytes()), 0), 0o600))
	refused("one byte more")
	must(os.WriteFile(path, bytes.Repeat(file.Bytes(), 2), 0o600))
	refused("twice")
	must(os.WriteFile(path, make([]byte, file.Len()), 0o600))
	refused("zeros, as after a power cut")
	must(os.WriteFile(path, file.Bytes(), 0o600))
	must(os.Chmod(path, 0o666))
	refused("everybody may write it")
	must(os.Link(other, path))
	refused("a second name")
}

// A promise about a third authority that closes this one refuses the checkpoint.
func TestAPromiseOfAThirdAuthorityRefusesTheCheckpoint(t *testing.T) {
	p := newPartnerWorld(t)
	n := &Node{promises: p.promises, repl: &Replication{roles: &roleState{}}}
	a := p.authority
	a.ManifestVersion++
	p.promise(t.Context())
	n.repl.roles.inherited.Store(&succession{hash: ptHash(t, a)})
	if _, err := n.unpromised(t.Context(), a); !errors.Is(err, errPromised) {
		t.Errorf("%v", err)
	}
}

// The daemon looks for a late base at each tick. V1 of the next takeover (successorServer.enters) gets installMu right behind the look at the
// installed authority. What the node then begins with has to stay that of the new authority.
func TestALateBaseBesideTheNextInstall(t *testing.T) {
	x := newInheriting(t, 975)
	var file bytes.Buffer
	if err := x.k.view.WriteBase(&file, x.k.hash); err != nil {
		t.Fatal(err)
	}
	files, err := NewSuccessorFiles(filepath.Join(t.TempDir(), "authority"), id(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.BasePath(x.k.hash), file.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	second, third := x.k.hash, record.Hash{3}
	n := &Node{repl: &Replication{roles: &roleState{}, authority: &record.NormalAuthority{}, hash: second}, takeover: &takeoverStart{successors: files}}
	n.repl.copies.Store(&second)
	if err := n.TakeLateBase(); err != nil || n.repl.roles.succeeds(second) == nil {
		t.Fatalf("the base is not taken: %v", err)
	}
	n.installMu.Lock() // enters
	done := make(chan error, 1)
	go func() { done <- n.TakeLateBase() }()
	time.Sleep(200 * time.Millisecond)
	n.repl.roles.inherited.Store(&succession{hash: third, view: x.k.view})
	n.repl.mu.Lock()
	n.repl.hash = third
	n.repl.mu.Unlock()
	n.installMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n.repl.roles.succeeds(third) == nil {
		t.Error("the node serves the third authority and has lost what that began with")
	}
}

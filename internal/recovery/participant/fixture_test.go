package participant

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

func id(n byte) record.UUID { var u record.UUID; u[0], u[15] = 0xfe, n; return u }

func launch(node, life byte) record.Launch {
	return record.Launch{Node: id(node), Incarnation: id(life)}
}

const (
	nodeA, nodeB, nodeC = 10, 11, 12
	life1, life2        = 0x81, 0x82
)

var cluster = id(1)

// authority is a predecessor over one volume; A and B are its sequencer and
// owner partner, and all three nodes are admitted.
func authority(volume byte) record.NormalAuthority {
	nodes := []record.UUID{id(nodeA), id(nodeB), id(nodeC)}
	return record.NormalAuthority{Cluster: cluster, Registry: id(2), RegistryRevision: 1, RecoveryGeneration: id(3), Closure: id(volume + 1), ManifestVersion: 1,
		Admitted: nodes, Volumes: []record.NormalVolume{{Volume: id(volume), Generation: id(3), Configuration: id(0x21), Epoch: 1, Replicas: nodes}},
		Sequencer: launch(nodeA, life1), OwnerPartner: launch(nodeB, life1), FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
}

func hashOf(t testing.TB, a record.NormalAuthority) record.Hash {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func ref(node byte, seq uint64) record.NormalRef {
	return record.NormalRef{Stream: record.OriginStream{Cluster: cluster, Volume: id(0x20), Generation: id(3), Configuration: id(0x21), Epoch: 1, Origin: id(node), Journal: id(6)},
		Sequence: seq, Creator: launch(node, life1), Kind: record.NormalCloseKind, SHA256: sha256.Sum256([]byte{node, byte(seq)})}
}

func promiseBytes(t testing.TB, pred record.Hash, attempt byte, counter uint64) []byte {
	return promiseAt(t, pred, attempt, counter, counter)
}

func promiseAt(t testing.TB, pred record.Hash, attempt byte, epoch, term uint64) []byte {
	t.Helper()
	b, err := record.EncodeTransitionPromise(record.TransitionPromise{Transition: id(attempt), PredecessorAuthority: pred, RegistryRevision: 1,
		Epoch: epoch, Term: term, Exclusions: []record.NormalRef{ref(nodeA, 1)}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func key(attempt byte, step uint16, node byte) transition.Key {
	return transition.Key{Attempt: id(attempt), Code: step, Instance: id(node)}
}

// rightsAnswer is a C2 answer of C with everything in it that one can have.
func rightsAnswer(t testing.TB) Answer {
	pred, last := hashOf(t, authority(0x20)), ref(nodeC, 7)
	return Answer{Cluster: cluster, Key: key(9, StepRights, nodeC), Launch: launch(nodeC, life1), Request: sha256.Sum256([]byte("request")),
		Results: []Result{{Predecessor: pred, Promise: promiseBytes(t, pred, 9, 2), Outcome: Done, Rights: []Right{{fence.OriginChoice, 41}}, LastState: HasLast, Last: &last}}}
}

var errCut = errors.New("injected")

// faultFS counts the operations that change the disk and hands each to hook,
// whose error it returns in place of the operation.
type faultFS struct {
	*vfs.Simulator
	n    int
	open *Store // of the process that runs
	// badSector is a file whose reads fail.
	badSector string
	hook      func(n int, op, name string) error
}

func newDisk(t testing.TB, seed uint64, mode vfs.LossMode) *faultFS {
	t.Helper()
	names := mode
	if mode == vfs.Tear {
		names = vfs.Lose
	}
	sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: mode, NamespaceLoss: names})
	if err != nil {
		t.Fatal(err)
	}
	return &faultFS{Simulator: sim}
}

func (f *faultFS) step(op, name string) error {
	if f.hook == nil {
		return nil
	}
	f.n++
	return f.hook(f.n, op, name)
}

func (f *faultFS) set(hook func(n int, op, name string) error) { f.n, f.hook = 0, hook }

// crashAt cuts the power before the n-th operation; nothing works after it.
func (f *faultFS) crashAt(at int) (fired *bool) {
	fired = new(bool)
	f.set(func(n int, _, _ string) error {
		if n == at {
			*fired = true
			f.Crash()
		}
		if *fired {
			return errCut
		}
		return nil
	})
	return fired
}

func (f *faultFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag != 0 {
		if err := f.step("open", name); err != nil {
			return nil, err
		}
	}
	file, err := f.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &faultFile{file, f, name}, nil
}

func (f *faultFS) Rename(ctx context.Context, a, b string) error {
	if err := f.step("rename", b); err != nil {
		return err
	}
	return f.Simulator.Rename(ctx, a, b)
}

func (f *faultFS) Unlink(ctx context.Context, a string) error {
	if err := f.step("unlink", a); err != nil {
		return err
	}
	return f.Simulator.Unlink(ctx, a)
}

func (f *faultFS) Mkdir(ctx context.Context, a string, p fs.FileMode) error {
	if err := f.step("mkdir", a); err != nil {
		return err
	}
	return f.Simulator.Mkdir(ctx, a, p)
}

func (f *faultFS) SyncDir(ctx context.Context, a string) error {
	if err := f.step("syncdir", a); err != nil {
		return err
	}
	return f.Simulator.SyncDir(ctx, a)
}

type faultFile struct {
	vfs.File
	fs   *faultFS
	name string
}

func (f *faultFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.name == f.fs.badSector {
		return 0, syscall.EIO
	}
	return f.File.ReadAt(ctx, p, off)
}

// WriteAt of a failing write leaves half of it, as a full disk does.
func (f *faultFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.fs.step("write", f.name); err != nil {
		n, _ := f.File.WriteAt(ctx, p[:len(p)/2], off)
		return n, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f *faultFile) Sync(ctx context.Context) error {
	if err := f.fs.step("sync", f.name); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// openNext opens the store as the next process: the one before has ended.
func openNext(t testing.TB, disk *faultFS, node record.UUID) (*Store, error) {
	t.Helper()
	if disk.open != nil {
		if err := disk.open.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	disk.open, err = OpenStore(t.Context(), disk, cluster, node)
	return disk.open, err
}

func openStore(t testing.TB, disk *faultFS) *Store {
	t.Helper()
	s, err := openNext(t, disk, id(nodeC))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// plant writes a synced file, with the directories above it.
func plant(t testing.TB, disk vfs.FS, name string, data []byte) {
	t.Helper()
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		dir := strings.Join(parts[:i], "/")
		if err := disk.Mkdir(t.Context(), dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
	}
	if err := vfs.PublishFile(t.Context(), disk, name+".plant", name, data, nil); err != nil {
		t.Fatal(err)
	}
}

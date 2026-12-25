package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Independent review of task 9d5, slice 6c2. See REVIEW-9d5-6c.md.

// replicaTree reads A's copies as the streams that they are copies of.
type replicaTree struct{ *vfs.Simulator }

func (r replicaTree) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	return r.Simulator.Open(ctx, strings.Replace(name, "origin-v3", "replica-v3", 1), flag, mode)
}

func (r replicaTree) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	return r.Simulator.OpenDir(ctx, strings.Replace(name, "origin-v3", "replica-v3", 1))
}

// onDisk counts the frames of refs whose exact bytes are in a file of A's copies.
func (w *releaseWorld) onDisk(refs []record.NormalRef) (n int) {
	w.t.Helper()
	for name, data := range diskFiles(w.t, w.disk) {
		if strings.Contains(name, "replica-v3/") && slices.ContainsFunc(refs, func(r record.NormalRef) bool { return r.SHA256 == sha256.Sum256([]byte(data)) }) {
			n++
		}
	}
	return n
}

// Slot 1 is released. Then A is killed, or loses its power, within the write of the
// next frame into its copy, once for each of the disk's ways to lose what was not
// synced. The bytes of slot 1 must be on A's disk, and A must be able to use them.
//
// "power, torn" leaves a few bytes that turn to zeros within the magic. That is not surely
// the beginning of a frame, so U1's cure refuses the copy, as the single server refuses
// such a journal. The bytes of slot 1 stay on the disk.
func TestR9d56c2TornTailAfterARelease(t *testing.T) {
	for _, k := range []struct {
		name   string
		power  bool
		config vfs.Config
	}{{"killed", false, vfs.Config{}}, {"power, all lost", true, vfs.Config{}},
		{"power, the name kept", true, vfs.Config{NamespaceLoss: vfs.Keep}}, {"power, torn", true, vfs.Config{Seed: 3, DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep}}} {
		t.Run(k.name, func(t *testing.T) {
			w := newReleaseWorld(t, 64000)
			w.disk = newStoreDisk(t, k.config)
			w.reopen()
			w.writes(roleC, "one")
			w.net.settle()
			w.feedAll()
			w.releases("the first", false)
			w.writes(roleC, "two")
			w.net.settle()
			half := func(op string) error {
				if op == "write" {
					return errInjected // gcFile leaves the first half
				}
				return nil
			}
			w.disk.step.Store(&half)
			if err := w.feed(roleC, nil); !errors.Is(err, errInjected) {
				t.Fatal(err)
			}
			w.disk.step.Store(nil)
			if k.power {
				w.disk.Crash()
			}
			w.reopen()
			_, refs := w.framesOf(1)
			if n := w.onDisk(refs); n != len(refs) {
				t.Errorf("%d of %d released frames are on A's disk", n, len(refs))
			}
			if k.name == "power, torn" {
				if err := w.rcv.Holds(t.Context(), refs...); !errors.Is(err, receiver.ErrCopyUnusable) || len(w.rcv.SetAside()) != 0 {
					t.Errorf("not refused: %v, set aside %v", err, w.rcv.SetAside())
				}
				if err := w.feed(roleC, nil); !errors.Is(err, segment.ErrCorrupt) {
					t.Errorf("the refused copy: %v", err)
				}
				return
			}
			// What a recovery would read: the scan that takes nothing but the disk.
			local, err := segment.ReadOriginLocal(t.Context(), replicaTree{w.disk.Simulator}, refs[0].Stream, trimLimits)
			if err != nil || len(local.Frames) < len(refs) {
				t.Errorf("a scan of A's copy: %d frames, %v", len(local.Frames), err)
			} else {
				t.Logf("a scan of A's copy: %d frames, torn %v", len(local.Frames), local.Torn != nil)
			}
			if err := w.rcv.Holds(t.Context(), refs...); err != nil {
				t.Errorf("A's receiver does not give them: %v", err)
			}
			if err := w.feed(roleC, nil); err != nil {
				t.Errorf("the copy does not go on: %v", err)
			}
		})
	}
}

// Released frames lie in an instance that the copy has sealed since.
func TestR9d56c2ReleaseAcrossARotation(t *testing.T) {
	w := newReleaseWorld(t, 64100)
	for n := range 43 { // three frames each; an instance takes 128
		w.writes(roleC, fmt.Sprint(n))
	}
	w.net.settle()
	w.feedAll()
	src, err := w.rcv.Copy(originStream(w.authority, w.nodes[roleC].launch.Node, w.nodes[roleC].r.roles.cfg.Journal))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(src.Instances()); n < 2 {
		t.Fatalf("%d instances", n)
	}
	w.releases("all", false)
	w.disk.Crash()
	w.reopen()
	for _, serial := range w.upTo() {
		if _, refs := w.framesOf(serial); len(refs) != 3 || w.rcv.Holds(t.Context(), refs...) != nil {
			t.Errorf("slot %d: %d frames, %v", serial, len(refs), w.rcv.Holds(t.Context(), refs...))
		}
	}
}

// The same authority is installed again after a release: the closure, its table and the
// released slots stay as they are, and the next write goes on from the last slot.
func TestR9d56c2TheSameAuthorityAgain(t *testing.T) {
	w := newReleaseWorld(t, 64200)
	w.writes(roleC, "one")
	w.writes(roleC, "two")
	w.net.settle()
	first := w.talks()
	w.feedAll()
	w.releases("both", false)
	cl := w.closureOfA()
	w.install()
	w.reopen()
	w.net.open(roleA, roleB)
	if w.closureOfA() != cl || len(w.held()) != 0 {
		t.Fatal("another closure, or held again")
	}
	for _, serial := range []uint64{2, 1} {
		w.ac = w.net.open(roleA, roleC)
		w.again(first[serial], serial == 1)
		if s := w.talks()[serial]; len(s.accepted) != 2 || len(s.published) != 2 || !slices.Equal(s.accepted[0], s.accepted[1]) || s.published[0] != s.published[1] {
			t.Fatalf("slot %d: %d and %d answers; A: %v", serial, len(s.accepted), len(s.published), w.net.carriers[roleA].LastError())
		}
	}
	w.net.open(roleA, roleC)
	w.writes(roleC, "three")
	w.writes(roleB, "four")
	w.feedAll()
	w.releases("the later ones", false)
}

// One file of A's copy is read slowly, as from a bad sector. The text says that this
// holds up no other slot. C writes; does a session of B with A still work meanwhile?
// The file is read until B has its answer, so a B that waits for it never gets one, and no
// time of this machine decides.
func TestR9d56c2SlowCopyHoldsUpNobody(t *testing.T) {
	w := newReleaseWorld(t, 64300)
	w.clients[roleB].timeout = gcWait
	w.writes(roleC, "one")
	w.net.settle()
	w.feedAll()
	root, err := w.clients[roleB].Root()
	if err != nil {
		t.Fatal(err)
	}
	look := func() (fsapi.Errno, time.Duration) {
		start := time.Now()
		r, err := w.dispatch(roleB, fsapi.Command{Operation: fsapi.Getattr, Object: root})
		if err != nil {
			t.Fatal(err)
		}
		return w.code(r), time.Since(start)
	}
	if code, took := look(); code != fsapi.OK {
		t.Fatalf("before: %v after %v", code, took)
	}
	cl := w.closureOfA()
	holds, reading, read := cl.copies.holds, make(chan struct{}, 8), make(chan struct{})
	cl.copies.holds = func(ctx context.Context, frames []record.NormalRef) error {
		reading <- struct{}{}
		<-read
		return holds(ctx, frames)
	}
	// The cure took the look out of the write, so the catch-up's step makes it here.
	released := make(chan error, 1)
	go func() { released <- cl.releasePublished() }()
	r, err := w.create(roleC, "two")
	if err != nil {
		t.Fatal(err)
	}
	<-reading
	start := time.Now()
	code, took := look()
	close(read)
	t.Logf("B's getattr: %v after %v; C's write: %v after %v", code, took.Round(time.Millisecond), w.code(r), time.Since(start).Round(time.Millisecond))
	if code != fsapi.OK {
		t.Error("the slow file of C's slot held up B")
	}
	if err := <-released; err != nil {
		t.Error(err)
	}
}

// C's result comes again while A reads the disk for the release of that very slot, on
// the same session and on a new one: before, within and after the release.
func TestR9d56c2RepeatWithinARelease(t *testing.T) {
	for i, fresh := range []bool{false, true} {
		w := newReleaseWorld(t, 64400+uint64(i))
		w.writes(roleC, "one")
		w.net.settle()
		first := w.talks()[1]
		w.feedAll()
		cl := w.closureOfA()
		holds, nested := cl.copies.holds, 0
		cl.copies.holds = func(ctx context.Context, frames []record.NormalRef) error {
			nested++
			if fresh {
				w.away(roleC, w.ac)
				w.net.settle()
				w.ac = w.net.open(roleA, roleC)
			}
			w.again(first, true)
			w.again(first, false)
			return holds(ctx, frames)
		}
		w.releases("beside the repeats", false)
		cl.copies.holds = holds
		w.again(first, true)
		s := w.talks()[1]
		if nested != 1 || len(s.accepted) != 4 || len(s.published) != 4 {
			t.Fatalf("fresh %v: nested %d, %d and %d answers; A: %v", fresh, nested, len(s.accepted), len(s.published), w.net.carriers[roleA].LastError())
		}
		for n := range s.accepted {
			if !slices.Equal(s.accepted[n], s.accepted[0]) || s.published[n] != s.published[0] {
				t.Errorf("answer %d differs", n)
			}
		}
		w.writes(roleB, "two")
		w.writes(roleC, "three")
	}
}

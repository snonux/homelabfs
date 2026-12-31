package normalnode

// Attacks of the review of hb5, part 7a: the inspection of a replica behind a takeover.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// A node that only keeps copies has every frame of a slot that A selected and does not show, also the certificate and the grant that
// names the slot before. It tells the slot before, and not this one, under a successor's authority.
func TestReviewHb5N7aOnlySelectedAtANodeThatKeepsCopies(t *testing.T) {
	w := newBaseWorld(t, 7801)
	w.nodes[roleB].r.copies.Store(&w.k.hash)
	w.slots(roleC, roleC)
	cl := w.closureOfA()
	read, err := cl.view.Begin(t.Context()) // A cannot publish beside this reader
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.create(roleC, "three")
	if err != nil {
		t.Fatal(err)
	}
	ac := w.ac
	w.until("the publication fails", func() bool { return !w.nodes[roleA].r.SessionReady(ac) })
	w.fed(roleB)
	s := cl.view.Frontiers().Selected
	if s == nil || s.Slot.Serial != 3 {
		t.Fatal("slot 3 is not selected")
	}
	src, err := w.svc[roleB].current().receiver.Copy(s.Certificate.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Read(t.Context(), s.Certificate); err != nil {
		t.Fatal("B does not have the certificate", err)
	}
	w.shows(roleB, 2)
	w.refuses(roleB, 3, errViewBehind, "from A's next one")
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	w.nodes[roleC].r.CloseSession(ac)
	_ = w.code(r)
}

// The authority closes after the view was made and before the digest is told. The rebuild does not look at its context any more.
func TestReviewHb5N7aNoDigestOnceClosed(t *testing.T) {
	w := newBaseWorld(t, 7802)
	w.slots(roleC, roleB)
	w.fed(roleC)
	svc, floor := w.svc[roleC], &toggleFloor{}
	if err := svc.repl.auth.SetPromiseFloor(floor); err != nil {
		t.Fatal(err)
	}
	var kept *logicalview.Store
	svc.viewer = func(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, error) {
		s, cut, err := svc.replicaView(ctx, slot)
		kept = s
		floor.closed.Store(true)
		return s, cut, err
	}
	got, err := svc.InspectReplica(t.Context(), w.volume(), 2)
	if got != (ReplicaInspection{}) || !errors.Is(err, ErrNotReady) || kept == nil {
		t.Fatalf("%+v, %v", got, err)
	}
	w.unused(roleC)
}

// tookBase gives node i the base view, on its disk and in its memory.
func (w *baseWorld) tookBase(i int, view *nextview.View) {
	w.t.Helper()
	k := &succession{hash: w.k.hash, view: view, limits: w.k.limits}
	var raw bytes.Buffer
	if err := view.WriteBase(&raw, k.hash); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.files[i].BasePath(k.hash), raw.Bytes(), 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.nodes[i].r.roles.inherited.Store(k)
}

// The base of another successor, whole, in the place of this one.
func TestReviewHb5N7aTheBaseOfAnotherSuccessor(t *testing.T) {
	w := newBaseWorld(t, 7803)
	w.slots(roleC, roleB)
	w.fed(roleC)
	var raw bytes.Buffer
	if err := w.k.view.WriteBase(&raw, record.Hash{7}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.files[roleC].BasePath(w.k.hash), raw.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	w.refuses(roleC, 2, ErrBaseFile, "it is of authority")
}

// The base of a node has the right files and another ledger. No grant shows that, and neither does the
// answer: this node says the same as the others, although the next takeover will refuse its base.
func TestReviewHb5N7aFindingAnotherLedgerIsNotShown(t *testing.T) {
	w := newBaseWorld(t, 7804)
	w.slots(roleC, roleB)
	w.fed(roleC)
	history, _ := w.k.view.Parts()
	more := w.k.view.Inherited()
	more.Identities = append(slices.Clone(more.Identities), logicalview.RecoveryIdentity{ID: id(251), State: 3})
	other, err := w.k.view.Unite(history, more, w.k.limits)
	if err != nil {
		t.Fatal(err)
	}
	if other.Digest() == w.k.view.Digest() {
		t.Fatal("the same digest")
	}
	good, err := w.asked(roleC, 2)
	if err != nil {
		t.Fatal(err)
	}
	w.tookBase(roleC, other)
	got, err := w.asked(roleC, 2)
	got.JournalReceived, got.JournalDurable = good.JournalReceived, good.JournalDurable
	if err == nil && got == good {
		t.Errorf("a base with another ledger gives exactly the same answer: %+v", got)
	}
}

// asked is InspectReplica of node i at slot, once the node has confirmed what it has.
func (w *baseWorld) asked(i int, slot uint64) (ReplicaInspection, error) {
	w.t.Helper()
	time.Sleep(2 * time.Millisecond) // the interval of the receiver checkpoints
	if err := w.svc[i].current().flush(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	got, err := w.svc[i].InspectReplica(w.t.Context(), w.volume(), slot)
	w.unused(i)
	return got, err
}

// The base goes away, or becomes another one, after it was read and before the answer. The start is held to the same file at the end
// only for an installed checkpoint.
func TestReviewHb5N7aTheBaseGoesDuringTheRebuild(t *testing.T) {
	w := newBaseWorld(t, 7805)
	w.slots(roleC, roleB)
	w.fed(roleC)
	path := w.files[roleC].BasePath(w.k.hash)
	w.hook[roleC].reads.set(func() { _ = os.Remove(path) })
	s, _, err := w.svc[roleC].replicaView(t.Context(), 2)
	w.hook[roleC].reads.set(nil)
	if err == nil {
		_ = s.Close()
	}
	if _, gone := os.Stat(path); !errors.Is(gone, fs.ErrNotExist) {
		t.Fatal("the hook did not run")
	}
	t.Logf("the base went meanwhile: %v", err)
	w.refuses(roleC, 2, ErrNoBase, "is gone")
}

// A link, a directory and a file that others may write are no base.
func TestReviewHb5N7aTheBaseIsAPrivateFile(t *testing.T) {
	w := newBaseWorld(t, 7806)
	w.slots(roleC, roleB)
	w.fed(roleC)
	path := w.files[roleC].BasePath(w.k.hash)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, put := range map[string]func() error{
		"a link": func() error {
			real := filepath.Join(t.TempDir(), "real")
			return errors.Join(os.WriteFile(real, good, 0o600), os.Symlink(real, path))
		},
		"a directory": func() error { return os.Mkdir(path, 0o700) },
		"open to all": func() error { return errors.Join(os.WriteFile(path, good, 0o600), os.Chmod(path, 0o666)) },
		"empty":       func() error { return os.WriteFile(path, nil, 0o600) },
	} {
		if err := errors.Join(os.Remove(path), put()); err != nil {
			t.Fatal(name, err)
		}
		s, _, err := w.svc[roleC].replicaView(t.Context(), 2)
		if s != nil || !errors.Is(err, ErrBaseFile) {
			t.Errorf("%s: %v", name, err)
		}
		w.unused(roleC)
	}
}

// A sequencer under a successor with a checkpoint of its own: the view from it and the one from the base agree, and a base that is
// gone is told of where the view needs it.
func TestReviewHb5N7aACheckpointOverTheBase(t *testing.T) {
	w := newBaseWorld(t, 7807)
	w.slots(roleC, roleB, roleC)
	at := w.published()
	w.slots(roleB, roleC)
	w.fed(roleA)
	w.begun(roleA, 5, &at)
	w.begun(roleA, 2, nil)
	w.fed(roleC)
	w.begun(roleC, 5, nil)
	if err := os.Remove(w.files[roleA].BasePath(w.k.hash)); err != nil {
		t.Fatal(err)
	}
	w.refuses(roleA, 2, ErrNoBase, "is gone")
	s, _, err := w.svc[roleA].replicaView(t.Context(), 5)
	if err == nil {
		err = s.Close()
	}
	t.Logf("A from its checkpoint without the base on its disk: %v", err)
	if err != nil && !strings.Contains(err.Error(), "gone") && !errors.Is(err, fsapi.Stale) {
		t.Fatal(err)
	}
}

// An earlier journal of this node has a cut end, as after a power cut. With the keys of a takeover that is no doubt, but each of its
// whole frames is still read now: one that is damaged or gone since the start gives no digest, and without the keys none is given at all.
func TestReviewHb5N7aACutEndHidesNoDamage(t *testing.T) {
	for _, keys := range []bool{false, true} {
		t.Run(fmt.Sprint("keys ", keys), func(t *testing.T) { cutEndHidesNoDamage(t, keys) })
	}
}

func cutEndHidesNoDamage(t *testing.T, keys bool) {
	w := newBaseWorld(t, 7808)
	w.slots(roleC, roleB, roleC)
	disk := w.hook[roleB].Simulator
	stream := w.own(roleB).Stream()
	stream.Journal = id(240)
	writeJournal(t, disk, stream, 2)
	tear(t, disk, stream, 3)
	w.svc[roleB].journals.cuts.Store(keys)
	w.again()
	w.fed(roleB)
	if !keys {
		if got, err := w.asked(roleB, 3); err == nil {
			t.Errorf("without the keys of a takeover: %+v", got)
		}
		return
	}
	if r := w.svc[roleB].current(); len(r.torn) != 1 || r.unknown == nil || r.doubt() != nil {
		t.Fatalf("torn %d, unknown %v", len(r.torn), r.unknown)
	}
	good, err := w.asked(roleB, 3)
	if err != nil || good.Digest != w.want[3] {
		t.Fatalf("a cut end: %+v, %v", good, err)
	}
	for name, raw := range diskFiles(t, disk) {
		if len(raw) == 0 || !strings.HasPrefix(name, segment.OriginDirectory(stream)+"/") || strings.Contains(name, "s00000000000000000003") {
			continue
		}
		back := w.flipped(roleB, name)
		if got, err := w.asked(roleB, 3); err == nil {
			t.Errorf("%s is damaged: %+v", name, got)
		}
		back()
		if _, err := w.asked(roleB, 3); err != nil {
			t.Errorf("%s is back: %v", name, err)
		}
	}
	if err := disk.Unlink(t.Context(), segment.OriginDirectory(stream)+"/s00000000000000000002.hfsn"); err != nil {
		t.Fatal(err)
	}
	if got, err := w.asked(roleB, 3); err == nil {
		t.Errorf("frame 2 is gone: %+v", got)
	}
}

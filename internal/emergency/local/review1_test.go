package local

import (
	"errors"
	"slices"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Review round 1 cases.

// TestActivateRefusesAnExistingJournal: when the control storage lost the
// witness, Restart refuses and Activate must not start an empty journal
// over the existing one (loss of the witness is an authority-reconstruction
// incident, not an automatic restart).
func TestActivateRefusesAnExistingJournal(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	if _, err := w.operation(j, 3); err != nil {
		t.Fatal(err)
	}
	w.disk.crash()
	w.control = newFaultFS(t)
	w.disk.reset()
	got, err := Activate(bg, w.config(), w.ctl())
	if !errors.Is(err, ErrConflict) || got != nil {
		t.Fatalf("activation over an existing journal: %v, %v", got, err)
	}
	if n := w.disk.count() + w.control.count(); n != 0 {
		t.Fatalf("refused activation wrote: %v %v", w.disk.log, w.control.log)
	}
	if _, _, err := loadWitness(bg, w.control); !errors.Is(err, ErrWitness) {
		t.Fatalf("refused activation published a witness: %v", err)
	}
}

// TestE02RestartResyncsEverythingItAccepts: the new launch inherits no sync
// receipt. Before Restart returns it syncs every accepted frame and object
// file itself and then the directories, and it raises nothing it did not
// sync.
func TestE02RestartResyncsEverythingItAccepts(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	first, err := w.operation(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.write(j, 4); err != nil { // uncertain tail
		t.Fatal(err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	d := w.relaunch()
	w.disk.reset()
	if _, _, err := Restart(bg, w.config(), d, w.ctlBytes); err != nil {
		t.Fatal(err)
	}
	log := w.disk.log
	lastFileSync := -1
	want := []string{
		"sync " + framesDir + "/" + hexName(first.Target.Frame.SHA256),
		"sync " + framesDir + "/" + hexName(first.Proof.Frame.SHA256),
		"sync " + objectsDir + "/" + hexName(w.selRef.SHA256),
		"sync " + objectsDir + "/" + hexName(w.auth[1].Emergency.SHA256),
	}
	for _, step := range want {
		i := slices.Index(log, step)
		if i < 0 {
			t.Fatalf("restart did not re-sync %q: %v", step, log)
		}
		lastFileSync = max(lastFileSync, i)
	}
	syncs := 0
	for _, step := range log {
		if len(step) > 5 && step[:5] == "sync " {
			syncs++
		}
	}
	if syncs != 5 { // MUTATION, E_COMMIT, E_PROTECT and two objects; no quarantined file
		t.Fatalf("%d file syncs, want 5: %v", syncs, log)
	}
	for _, dir := range []string{framesDir, objectsDir, quarantineDir} {
		if i := slices.Index(log, "syncdir "+dir); i < lastFileSync {
			t.Fatalf("directory %s not synced after the files: %v", dir, log)
		}
	}
}

// TestE02RestartRefusesAnotherHead: a witness with the same proof count but
// another head is another journal.
func TestE02RestartRefusesAnotherHead(t *testing.T) {
	w, other := newWorld(t), newWorld(t)
	if _, err := w.operation(w.activate(), 3); err != nil {
		t.Fatal(err)
	}
	if _, err := other.operation(other.activate(), 4); err != nil {
		t.Fatal(err)
	}
	w.control = other.control
	if _, _, err := w.restart(); !errors.Is(err, ErrShortStream) {
		t.Fatalf("restart under another head: %v", err)
	}
}

// plantFrame writes and syncs a frame file directly, as a foreign writer
// or a restored copy would.
func plantFrame(t *testing.T, w *world, b []byte) {
	t.Helper()
	f, err := em.DecodeFrame(b)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := em.FrameRecordRef(f, b)
	if err != nil {
		t.Fatal(err)
	}
	name := framesDir + "/" + hexName(ref.Frame.SHA256)
	if err := writeFile(bg, w.disk, name, b); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(bg, w.disk, name); err != nil {
		t.Fatal(err)
	}
	if err := w.disk.SyncDir(bg, framesDir); err != nil {
		t.Fatal(err)
	}
}

// TestE02RestartRefusesConflictingFrames: two frames at one position and a
// second proof without a predecessor (a forked chain) refuse.
func TestE02RestartRefusesConflictingFrames(t *testing.T) {
	t.Run("two frames at one position", func(t *testing.T) {
		w := newWorld(t)
		j := w.activate()
		done, err := w.operation(j, 3)
		if err != nil {
			t.Fatal(err)
		}
		f, err := em.DecodeFrame(w.mutation(9))
		if err != nil {
			t.Fatal(err)
		}
		f.Header.Sequence = done.Target.Frame.Position.Sequence
		plantFrame(t, w, w.encode(f))
		if _, _, err := w.restart(); !errors.Is(err, ErrConflict) {
			t.Fatalf("restart: %v", err)
		}
	})
	t.Run("forked proof chain", func(t *testing.T) {
		w := newWorld(t)
		j := w.activate()
		done, err := w.operation(j, 3)
		if err != nil {
			t.Fatal(err)
		}
		fork := em.Frame{Header: w.header(em.RecordEProtect, 3), Mode: em.ModeEmergency, Authority: w.authRef(),
			Body: em.EProtect{Target: done.Target, Prefix: []em.Position{history(2)}, Objects: []em.ObjectRef{w.selRef}}}
		plantFrame(t, w, w.encode(fork))
		if _, _, err := w.restart(); !errors.Is(err, ErrConflict) {
			t.Fatalf("restart: %v", err)
		}
	})
}

// TestE02RestartRaisesTheWitness: a proof that became durable before the
// witness named it is replayed and the witness then names it.
func TestE02RestartRaisesTheWitness(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	if _, err := w.operation(j, 3); err != nil {
		t.Fatal(err)
	}
	w.control.arm(1, errCrash)
	if _, err := w.operation(j, 4); err == nil {
		t.Fatal("operation survived the crash")
	}
	_, r, err := w.restart()
	if err != nil || len(r.Outcomes) != 2 {
		t.Fatalf("restart: %+v, %v", r, err)
	}
	wit, _, err := loadWitness(bg, w.control)
	if err != nil || wit.Count != 2 || wit.Head != r.Outcomes[1].Proof {
		t.Fatalf("witness after restart: %+v, %v", wit, err)
	}
	w.control.crash()
	if wit, _, err = loadWitness(bg, w.control); err != nil || wit.Count != 2 {
		t.Fatalf("raised witness is not durable: %+v, %v", wit, err)
	}
}

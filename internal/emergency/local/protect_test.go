package local

import (
	"errors"
	"syscall"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// TestProtectRequiresLocalSync: written but unsynced frames are not
// protected and nothing is written for the refusal; after the sync the
// same operation completes.
func TestProtectRequiresLocalSync(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	c, err := w.write(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	w.disk.reset()
	w.control.reset()
	if _, err := j.Protect(bg, w.proof(c)); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("protect before sync: %v", err)
	}
	if n := w.disk.count() + w.control.count(); n != 0 {
		t.Fatalf("refused protect did %d storage operations: %v", n, w.disk.log)
	}
	if _, ok := j.Completed(c); ok {
		t.Fatal("completion without protection")
	}
	if err := j.Gated(); err != nil {
		t.Fatalf("a refusal gated the journal: %v", err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	done, err := j.Protect(bg, w.proof(c))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := j.Completed(c); !ok || got != done || done.Index != 1 {
		t.Fatalf("completion %+v, %v", got, ok)
	}
	again, err := j.Protect(bg, w.proof(c))
	if err != nil || again != done {
		t.Fatalf("second protect of the same target: %+v, %v", again, err)
	}
}

// TestProtectNeedsEveryDependency: a missing or unsynced object that a
// frame of the prefix names keeps the operation unprotected.
func TestProtectNeedsEveryDependency(t *testing.T) {
	w := newWorld(t)
	j, err := Activate(bg, w.config(), w.ctl())
	if err != nil {
		t.Fatal(err)
	}
	w.j = j
	if _, err := j.PutObject(bg, w.authority(1)); err != nil {
		t.Fatal(err)
	}
	c, err := w.write(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Protect(bg, w.proof(c)); !errors.Is(err, ErrUnprotected) || !errors.Is(err, em.ErrMissingDependency) {
		t.Fatalf("selection object absent: %v", err)
	}
	if _, err := j.PutObject(bg, w.selection); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Protect(bg, w.proof(c)); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("selection object written but not synced: %v", err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Protect(bg, w.proof(c)); err != nil {
		t.Fatal(err)
	}
}

// TestProtectTargetRules: an unknown target and a frame of another launch
// are refused.
func TestProtectTargetRules(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	c, err := w.write(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	unknown := c
	unknown.Frame.SHA256 = hash(0xee)
	if _, err := j.Protect(bg, w.proof(unknown)); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("unknown target: %v", err)
	}
	if _, err := j.Protect(bg, w.proof(c)); err != nil {
		t.Fatal(err)
	}
	proofRef, _ := j.Completed(c)
	if _, err := j.Protect(bg, w.proof(proofRef.Proof)); !errors.Is(err, ErrUnprotected) {
		t.Fatalf("proof of a proof: %v", err)
	}
}

// TestAppendRules: only the current launch appends, in sequence, and
// proofs enter only through Protect.
func TestAppendRules(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	m := w.mutation(3)
	f, err := em.DecodeFrame(m)
	if err != nil {
		t.Fatal(err)
	}
	other := f
	other.Header.Incarnation = id(0x7f)
	if _, err := j.Append(bg, w.encode(other)); !errors.Is(err, ErrIncarnation) {
		t.Fatalf("frame of another incarnation: %v", err)
	}
	gap := f
	gap.Header.Sequence = 5
	if _, err := j.Append(bg, w.encode(gap)); !errors.Is(err, ErrSequence) {
		t.Fatalf("sequence gap: %v", err)
	}
	foreign := f
	foreign.Header.Epoch = 9
	if _, err := j.Append(bg, w.encode(foreign)); !errors.Is(err, ErrFrame) {
		t.Fatalf("frame of an unknown stream: %v", err)
	}
	ref, err := j.Append(bg, m)
	if err != nil {
		t.Fatal(err)
	}
	forged := em.Frame{Header: w.header(em.RecordEProtect, 3), Mode: em.ModeEmergency, Authority: w.authRef(),
		Body: em.EProtect{Target: ref, Prefix: []em.Position{history(1)}, Objects: []em.ObjectRef{w.selRef}}}
	if _, err := j.Append(bg, w.encode(forged)); !errors.Is(err, ErrFrame) {
		t.Fatalf("E_PROTECT through Append: %v", err)
	}
	if _, err := j.Append(bg, m[:len(m)-1]); !errors.Is(err, ErrFrame) {
		t.Fatalf("truncated frame: %v", err)
	}
	if err := j.Gated(); err != nil {
		t.Fatalf("refusals gated the journal: %v", err)
	}
}

// operationSteps counts the storage operations of one complete operation
// on each disk.
func operationSteps(t *testing.T) (disk, control int) {
	t.Helper()
	w := newWorld(t)
	j := w.activate()
	w.disk.reset()
	w.control.reset()
	if _, err := w.operation(j, 3); err != nil {
		t.Fatal(err)
	}
	return w.disk.count(), w.control.count()
}

// TestENOSPCGatesWithoutSuccess injects ENOSPC at every storage operation
// of one operation, on the journal disk and on the control disk. The
// operation never completes, the journal gates every later admission and
// completion, and the frames stay on disk as an uncertain operation.
func TestENOSPCGatesWithoutSuccess(t *testing.T) {
	diskSteps, controlSteps := operationSteps(t)
	if diskSteps < 6 || controlSteps < 3 {
		t.Fatalf("operation has %d disk and %d control steps", diskSteps, controlSteps)
	}
	run := func(name string, onControl bool, n int) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			j := w.activate()
			first, err := w.operation(j, 3)
			if err != nil {
				t.Fatal(err)
			}
			target := w.disk
			if onControl {
				target = w.control
			}
			target.arm(n, errNoSpace)
			done, err := w.operation(j, 4)
			if err == nil {
				t.Fatalf("operation completed %+v despite ENOSPC at step %d", done, n)
			}
			if !errors.Is(err, syscall.ENOSPC) || !errors.Is(err, ErrGated) {
				t.Fatalf("error %v", err)
			}
			if done != (Completion{}) {
				t.Fatalf("completion %+v returned with an error", done)
			}
			if j.Gated() == nil {
				t.Fatal("journal not gated")
			}
			if _, err := j.Append(bg, w.mutation(5)); !errors.Is(err, ErrGated) {
				t.Fatalf("admission after the failure: %v", err)
			}
			if err := j.Sync(bg); !errors.Is(err, ErrGated) {
				t.Fatalf("sync after the failure: %v", err)
			}
			if _, err := j.Protect(bg, w.proof(first.Target)); !errors.Is(err, ErrGated) {
				t.Fatalf("completion after the failure: %v", err)
			}
			if got := j.Outcomes(); len(got) != 1 || got[0] != first {
				t.Fatalf("outcomes %+v", got)
			}
		})
	}
	for n := 1; n <= diskSteps; n++ {
		run("disk/"+itoa(n), false, n)
	}
	for n := 1; n <= controlSteps; n++ {
		run("control/"+itoa(n), true, n)
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// TestActivateRules: activation needs the designated launch of an active
// Control and never replaces an existing witness.
func TestActivateRules(t *testing.T) {
	w := newWorld(t)
	c := w.ctl()
	barred := w.config()
	barred.Launch.Node = id(nodeB)
	if _, err := Activate(bg, barred, c); !errors.Is(err, ErrNotDesignated) {
		t.Fatalf("activation on another node: %v", err)
	}
	inactive := c
	inactive.Phase = em.PhaseEnrolled
	if _, err := Activate(bg, w.config(), inactive); !errors.Is(err, ErrNotDesignated) {
		t.Fatalf("activation without an active Control: %v", err)
	}
	bad := w.config()
	bad.Streams = nil
	if _, err := Activate(bg, bad, c); !errors.Is(err, ErrConfig) {
		t.Fatalf("no streams: %v", err)
	}
	w.activate()
	if _, err := Activate(bg, w.config(), c); !errors.Is(err, ErrConflict) {
		t.Fatalf("second activation over a witness: %v", err)
	}
}

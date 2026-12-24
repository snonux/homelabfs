package fencebroker

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of mb5-l1l4 (REVIEW-mb5-authorizer.md, seventh part).

// cloned is a copy of the store without the last cut audit records.
func cloned(t *testing.T, s *MemStore, cut int) *MemStore {
	t.Helper()
	out := NewMemStore()
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, raw := range s.files {
		out.files[name] = bytes.Clone(raw)
	}
	n := 0
	for name := range out.files {
		if len(name) > 6 && name[:6] == "audit/" {
			n++
		}
	}
	for i := range min(cut, n) {
		delete(out.files, auditPath(uint64(n-i)))
	}
	return out
}

type given struct {
	l         codec.NodeLaunch
	confirmed bool
}

// walk drives a broker through random stops, grants, wrong requests and kills, and keeps by itself what was granted.
type walk struct {
	*rig
	rnd     *rand.Rand
	nonce   byte
	log     []given
	granted int
}

func (w *walk) revision() uint64 {
	v, err := checkVM(w.store, uid(0x10))
	if err != nil {
		w.t.Fatal(err)
	}
	return v.guard.Revision
}

func (w *walk) grantOne(l codec.NodeLaunch, kill bool) {
	before := w.revision()
	if last := w.last(); last != (codec.NodeLaunch{}) {
		_ = w.giveUp(last)
	}
	if kill {
		w.store.CrashAfter(1 + w.rnd.IntN(2))
	}
	err := w.authorize(l)
	w.restart()
	if w.revision() != before {
		w.log = append(w.log, given{l, err == nil})
		w.granted++
	}
}

func (w *walk) last() codec.NodeLaunch {
	v, err := checkVM(w.store, uid(0x10))
	if err != nil || !v.exists {
		return codec.NodeLaunch{}
	}
	return v.guard.last().Launch
}

// stopOne stops l and returns the guard at which its end was seen, if it was.
func (w *walk) stopOne(l codec.NodeLaunch, hang bool) (codec.GuardBinding, bool) {
	w.nonce++
	w.exec.vms = map[record.UUID]*vmState{}
	if w.exec.exitAfter = 0; hang {
		w.exec.exitAfter = -1
	}
	res, err := w.b.Submit(w.t.Context(), on(w.t, l, w.nonce))
	if err != nil || res.Outcome != Completed {
		return codec.GuardBinding{}, false
	}
	s, err := codec.DecodeAttestation(res.Attestation, codec.Form1)
	if err != nil {
		w.t.Fatal(err)
	}
	return s.Body.Guard, true
}

// The count against a log of its own, in some hundred histories: a proof never passes when another
// launch was granted after l's first grant, or at all if l has none. Current and FirstCheck say the same,
// also about launches that the proof is not of. No cut of the audit makes a refused proof pass.
func TestNoHistoryOfGrantsLetsALateEndPass(t *testing.T) {
	t.Parallel()
	never := codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0xf2), Launch: uid(0xf3)}
	half := codec.NodeLaunch{Node: uid(0x20), Incarnation: oldLaunch(0).Incarnation, Launch: grantedLaunch(1).Launch}
	launches := []codec.NodeLaunch{oldLaunch(0), grantedLaunch(0), grantedLaunch(1), grantedLaunch(2), never, half}
	passed, refused, honest := 0, 0, 0
	for seed := range uint64(300) {
		w := &walk{rig: newRig(t), rnd: rand.New(rand.NewPCG(seed, 1))}
		for range 4 + w.rnd.IntN(8) {
			l := launches[w.rnd.IntN(len(launches))]
			if w.rnd.IntN(2) == 0 {
				w.grantOne(l, w.rnd.IntN(4) == 0)
				continue
			}
			g, ended := w.stopOne(l, w.rnd.IntN(3) == 0)
			if !ended {
				continue
			}
			own, late, unconfirmed := false, false, false
			for _, e := range w.log {
				if e.l == l && e.confirmed {
					own = true
				} else if own && e.confirmed {
					late = true
				} else if own {
					unconfirmed = true
				}
			}
			if !own {
				for _, e := range w.log {
					late = late || e.confirmed
					unconfirmed = unconfirmed || !e.confirmed
				}
			}
			err := FirstCheck(w.store, uid(0x10), l, g)
			switch {
			case err == nil && late:
				t.Fatalf("seed %d: a late end passed: %+v", seed, w.log)
			case err == nil:
				passed++
			default:
				refused++
				if !late && !unconfirmed {
					t.Errorf("seed %d: refused without another grant: %v %+v", seed, err, w.log)
				} else if !late {
					honest++
				}
			}
			for _, other := range launches {
				a, b := w.b.Current(uid(0x10), other, g), FirstCheck(w.store, uid(0x10), other, g)
				if (a == nil) != (b == nil) || a != nil && a.Error() != b.Error() {
					t.Fatalf("seed %d: Current %v, FirstCheck %v", seed, a, b)
				}
			}
			for cut := 1; err != nil && cut < 12; cut++ {
				if err := FirstCheck(cloned(t, w.store, cut), uid(0x10), l, g); err == nil {
					t.Fatalf("seed %d: passes after a cut of %d: %+v", seed, cut, w.log)
				}
			}
		}
	}
	t.Logf("%d passed, %d refused, %d of them only for an unconfirmed grant", passed, refused, honest)
	if passed == 0 || refused == 0 || honest == 0 {
		t.Error("a case was never met")
	}
}

// The two first checks over the same damaged store: one record is missing or torn. Both refuse alike.
func TestTheTwoFirstChecksAgreeBesideDamage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	g := func() codec.GuardBinding {
		mustComplete(t, r, on(t, oldLaunch(0), 1))
		if err := r.authorize(freshLaunch()); err != nil {
			t.Fatal(err)
		}
		r.exec.vms = map[record.UUID]*vmState{}
		mustComplete(t, r, on(t, freshLaunch(), 2))
		b, err := ReadGuard(r.store, uid(0x10), freshLaunch())
		if err != nil {
			t.Fatal(err)
		}
		return b
	}()
	names, err := r.store.List("")
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, name := range names {
		if name == AllowlistPath {
			continue
		}
		for _, torn := range []bool{false, true} {
			s := cloned(t, r.store, 0)
			if delete(s.files, name); torn {
				s.files[name] = []byte("torn")
			}
			cfg := r.config()
			cfg.Store = s
			b, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			first := FirstCheck(s, uid(0x10), freshLaunch(), g)
			current := b.Current(uid(0x10), freshLaunch(), g)
			if (first == nil) != (current == nil) || first != nil && !bytes.HasPrefix([]byte(current.Error()), []byte(first.Error())) {
				t.Errorf("%s, torn %v: %v, %v", name, torn, first, current)
			}
			if first != nil {
				refused++
			} else if torn && name != ordinalPath && !strings.HasPrefix(name, "attest/") { // whoever verifies reads the proof itself
				t.Errorf("%s torn passes", name)
			}
		}
	}
	if refused == 0 {
		t.Error("no damage was met")
	}
}

// Finding M1: a launch was granted, and somebody grants the same one again, for example because an answer
// was lost. A kill between that tombstone and its audit record, and a third try, end the proof
// about the launch for good, though nothing else was ever granted. When this fails the gap is
// closed: turn it round.
func TestKnownGapAKilledRepeatEndsAnHonestProof(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	mustComplete(t, r, on(t, oldLaunch(0), 1))
	if err := r.authorize(freshLaunch()); err != nil {
		t.Fatal(err)
	}
	r.store.CrashAfter(1)
	if err := r.authorize(freshLaunch()); err == nil {
		t.Fatal("not killed")
	}
	r.restart()
	if err := errors.Join(r.authorize(freshLaunch()), r.b.CheckLaunch(uid(0x10), freshLaunch())); err != nil {
		t.Fatal(err)
	}
	r.exec.vms = map[record.UUID]*vmState{}
	res := mustComplete(t, r, on(t, freshLaunch(), 2))
	if err := r.firstCheck(res, freshLaunch()); !errors.Is(err, codec.ErrGuard) {
		t.Errorf("%v: the gap is closed", err)
	}
	if n := countEvents(r, EventRecoveryLaunch); n != 2 {
		t.Errorf("%d grants", n)
	}
}

// Finding M2: the broker grants M again after M2 without a word, although no proof about M is
// accepted from then on. When this fails the gap is closed: turn it round.
func TestKnownGapAGrantThatEndsItsOwnProof(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	mustComplete(t, r, on(t, oldLaunch(0), 1))
	for _, l := range []codec.NodeLaunch{grantedLaunch(1), grantedLaunch(2), grantedLaunch(1)} {
		if err := r.authorize(l); err != nil {
			t.Fatalf("%v: the gap is closed", err)
		}
	}
	r.exec.vms = map[record.UUID]*vmState{}
	if err := r.firstCheck(mustComplete(t, r, on(t, grantedLaunch(1), 2)), grantedLaunch(1)); !errors.Is(err, codec.ErrGuard) {
		t.Errorf("%v: the gap is closed", err)
	}
}

// A limit of the count: it knows only what was granted. A guest that was started by hand, past the launch
// guard, was never granted. It ran and was stopped after L's stop had ended UNKNOWN, and L's late end
// passes. The rule before this one refused it, for the revision had moved.
func TestALaunchByHandIsNotCounted(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	byHand := grantedLaunch(5)
	if err := r.b.CheckLaunch(uid(0x10), byHand); !errors.Is(err, ErrInhibited) {
		t.Fatal(err)
	}
	r.exec.vms = map[record.UUID]*vmState{}
	r.exec.exitAfter = 0
	mustComplete(t, r, on(t, byHand, 2))
	r.exec.vms = map[record.UUID]*vmState{}
	if err := r.firstCheck(mustComplete(t, r, on(t, oldLaunch(0), 3)), oldLaunch(0)); err != nil {
		t.Error(err)
	}
}

// A limit of every record check: M is granted, M2, and M again. The record of M's first grant was the newest once, and was lost
// then together with the memory of it. The numbers left are those of an honest M2, M.
func TestALostNewestRecordIsNotCounted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	mustComplete(t, r, on(t, oldLaunch(0), 1))
	m, m2 := grantedLaunch(1), grantedLaunch(2)
	if err := r.authorize(m); err != nil {
		t.Fatal(err)
	}
	newest := auditPath(uint64(len(r.audit())))
	r.store.mu.Lock()
	delete(r.store.files, newest)
	r.store.mu.Unlock()
	r.restart()
	if err := r.b.CheckLaunch(uid(0x10), m); !errors.Is(err, ErrInhibited) {
		t.Errorf("a grant without its record permits: %v", err)
	}
	if err := errors.Join(r.authorize(m2), r.authorize(m)); err != nil {
		t.Fatal(err)
	}
	r.exec.vms = map[record.UUID]*vmState{}
	if err := r.firstCheck(mustComplete(t, r, on(t, m, 2)), m); err != nil {
		t.Error(err)
	}
}

// A revocation that shares its incarnation with one launch and its launch UUID with another speaks for
// neither: each needs a COMPLETED stop of its own, and its own count.
func TestAHalfRevocationSpeaksForNobody(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	old, later := oldLaunch(0), grantedLaunch(1)
	half := codec.NodeLaunch{Node: old.Node, Incarnation: old.Incarnation, Launch: later.Launch}
	never := codec.NodeLaunch{Node: old.Node, Incarnation: uid(0xf2), Launch: uid(0xf3)}
	r.wrongStop(never, 1)
	if err := errors.Join(r.giveUp(never), r.authorize(later)); err != nil {
		t.Fatal(err)
	}
	r.exec.vms = map[record.UUID]*vmState{}
	r.exec.exitAfter = 0
	res := mustComplete(t, r, on(t, half, 2)) // takes the grant out of the tombstone
	att, err := codec.DecodeAttestation(res.Attestation, codec.Form1)
	if err != nil {
		t.Fatal(err)
	}
	r.withCopy()
	for _, l := range []codec.NodeLaunch{old, later} {
		if answer, err := r.ask(l); answer != nil || !errors.Is(err, ErrNotFound) {
			t.Errorf("%v: %x %v", l.Launch, answer, err)
		}
		a := fenceAtt(res, l)
		if a.Launch.Incarnation != half.Incarnation {
			if err := verifier(t, r).Verify(a); !errors.Is(err, codec.ErrCoverage) {
				t.Errorf("%v: %v", l.Launch, err)
			}
		}
	}
	if err := r.b.Current(uid(0x10), old, att.Body.Guard); !errors.Is(err, ErrHistory) {
		t.Errorf("the old launch: %v", err)
	}
	if ref := sha256.Sum256(res.Attestation); ref != res.Ref {
		t.Error("not the stored proof")
	}
}

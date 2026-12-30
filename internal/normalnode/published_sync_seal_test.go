package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// syncedSealInput is firstSealInput with syncs: calls has one letter for each
// call of C's client, w for a CREATE and s for a sync of the root.
func syncedSealInput(t *testing.T, seed uint64, calls string) (*clientWorld, *closure, serialExclusion, recovery.Submission) {
	t.Helper()
	c := newClientWorldLimited(t, seed, ClientOptions{ReadTimeout: 5 * time.Second, Barriers: true}, simLimits, rolls, withRights)
	for i, call := range calls {
		if call == 'w' {
			c.writes(roleC, string(rune('a'+i)))
			continue
		}
		sync := fsapi.Command{Operation: fsapi.Sync, Object: c.rootOf(roleC), Durability: fsapi.DirectoryDurability}
		if r := c.callsAs(roleC, fsapi.Cred{}, sync); r.Code != fsapi.OK {
			t.Fatalf("sync %d: %+v", i, r)
		}
	}
	c.net.settle()
	stopAll(t, c.nodes[roleC].r, fence.OriginChoice)
	s := clientSerialSubmission(t, c)
	x := serialExclusion{authority: c.authority, old: c.nodes[roleC].launch, successor: s.Successor, attempt: s.Attempt, exclusion: s.Exclusion, continuous: true}
	return c, c.closureOfA(), x, s
}

// An NFS client syncs after each change, so C's journal has frames that no list
// of its report names. A seals such a history, wherever the syncs are.
func TestPublishedSealOfAHistoryWithSyncs(t *testing.T) {
	for i, calls := range []string{"ws", "wsws", "wwss", "wsw", "wssw"} {
		t.Run(calls, func(t *testing.T) {
			_, a, x, s := syncedSealInput(t, 9930+uint64(i), calls)
			writes := uint64(0)
			for _, call := range calls {
				if call == 'w' {
					writes++
				}
			}
			report := s.Reports[0]
			if through := report.Payload.VerifiedThrough; through != 3*writes+uint64(len(calls))-writes {
				t.Fatalf("C's stream has %d frames", through)
			}
			out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, report.Raw, record.Time{})
			if err != nil || !out.Durable || out.Hold != recovery.Running || len(out.Resend) != 0 {
				t.Fatalf("%+v, %v", out, err)
			}
			f, err := record.DecodeNormal(out.Seal)
			p, ok := f.Payload.(record.LifetimeSeal)
			if err != nil || !ok || p.State != 2 || p.IssuedThrough != writes || uint64(len(p.Grants)) != writes || uint64(len(p.Retained)) != 3*writes {
				t.Fatalf("seal %+v, %v", p, err)
			}
		})
	}
}

// C's disk has a sync that A did not complete, or A's memory has one that C lost.
func TestPublishedSealWithAnUnknownSync(t *testing.T) {
	_, a, x, s := syncedSealInput(t, 9940, "wsws")
	report := s.Reports[0]
	next := a.serial.Next()
	refused := func(what string) {
		t.Helper()
		out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, report.Raw, record.Time{})
		if err != nil || out.Durable || out.Hold == recovery.Running || a.serial.Next() != next {
			t.Fatalf("%s: %+v, %v", what, out, err)
		}
	}
	for _, ref := range a.frames.Refs() {
		if ref.Kind != record.NormalBarrierKind {
			continue
		}
		raw, _ := a.frames.Frame(ref)
		a.frames.Forget(ref)
		refused("a sync that A does not know")
		if err := a.frames.Retain(ref, raw); err != nil {
			t.Fatal(err)
		}
		other := ref
		other.Sequence += 100
		if err := a.frames.Retain(other, raw); err == nil {
			refused("a sync that C does not have")
			a.frames.Forget(other)
		}
	}
	if out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, report.Raw, record.Time{}); err != nil || !out.Durable {
		t.Fatalf("the unchanged history: %+v, %v", out, err)
	}
}

// The cut of a sync is what its answer promised. One that is not the last write
// before it, or a source that is not C's own prefix, is damage.
func TestPublishedSealChecksTheCutOfASync(t *testing.T) {
	_, a, x, s := syncedSealInput(t, 9941, "wwsw")
	shared := a.source.source.(*SharedJournal)
	h, err := a.firstHistory(t.Context(), shared, x)
	if err != nil || !a.publishedEvidence(&h, &s.Reports[0], serialExclusion{}) {
		t.Fatal("no history", err)
	}
	if d := h.Reconcile(s); d.Hold != recovery.Running {
		t.Fatalf("the unchanged history: %v %q", d.Hold, d.Reason)
	}
	frames := s.Reports[0].Frames
	results := s.Reports[0].Payload.Results
	selected := func(i int) record.SelectedRef {
		f, err := record.DecodeNormal(frames[results[i]])
		if err != nil {
			t.Fatal(err)
		}
		return f.Payload.(record.NormalResult).Selected
	}
	for name, change := range map[string]func(*record.NormalBarrier){
		"an earlier cut":        func(p *record.NormalBarrier) { p.Cuts[0].Selected = selected(0) },
		"a later cut":           func(p *record.NormalBarrier) { p.Cuts[0].Selected = selected(2) },
		"a source that is less": func(p *record.NormalBarrier) { p.Sources[0].Through, p.Sources[0].Last = 3, results[0] },
		"a source that is more": func(p *record.NormalBarrier) {
			p.Sources[0].Through, p.Sources[0].Last = results[2].Sequence, results[2]
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := s
			bad.Reports = []recovery.Report{s.Reports[0]}
			bad.Reports[0].Frames = map[record.NormalRef][]byte{}
			for ref, raw := range frames {
				if ref.Kind == record.NormalBarrierKind {
					f, err := record.DecodeNormal(raw)
					if err != nil {
						t.Fatal(err)
					}
					p := f.Payload.(record.NormalBarrier)
					change(&p)
					f.Payload = p
					if raw, err = record.EncodeNormal(f); err != nil {
						t.Fatal(err)
					}
					if ref, err = record.NormalReference(raw); err != nil {
						t.Fatal(err)
					}
				}
				bad.Reports[0].Frames[ref] = raw
			}
			if d := h.Reconcile(bad); d.Hold == recovery.Running {
				t.Fatal("sealed")
			}
		})
	}
}

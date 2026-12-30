package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// C's journal has another frame where A completed a sync: a forged sync, or a frame
// of another kind. Neither the report nor A shows it.
func TestReviewForgedSyncInsideCsJournal(t *testing.T) {
	c, a, x, s := syncedSealInput(t, 9960, "wsw")
	n := c.nodes[roleC]
	stream := originStream(c.authority, n.launch.Node, n.r.roles.cfg.Journal)
	scan, err := recovery.ScanStream(t.Context(), c.disks[roleC], stream, segment.OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	good := slices.Clone(scan.Frames)
	forged := false
	for i, f := range scan.Frames {
		if f.Ref.Kind != record.NormalBarrierKind {
			continue
		}
		rec := f.Record
		p := rec.Payload.(record.NormalBarrier)
		p.Cuts = slices.Clone(p.Cuts)
		p.Cuts[0].Selected.Slot.Serial = 77 // a cut that A never gave
		rec.Operation, rec.Payload = record.UUID{0x99}, p
		raw, err := record.EncodeNormal(rec)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		scan.Frames[i] = recovery.Frame{Ref: ref, Raw: raw, Record: rec}
		forged = true
	}
	if !forged {
		t.Fatal("no sync")
	}
	hash, _ := record.NormalAuthorityHash(c.authority)
	reports, err := recovery.BuildReports(scan, recovery.ReportInput{Authority: hash, Previous: s.Old, Successor: s.Successor, Attempt: s.Attempt, Exclusion: s.Exclusion})
	if err != nil {
		t.Fatal(err)
	}
	// A cannot see it, so C must not send such a report.
	if out, err := a.firstPublishedSeal(t.Context(), x, s.Attestation, reports[0].Raw, record.Time{}); err != nil || out.Hold != recovery.Running {
		t.Fatalf("A alone: %+v, %v: does it see the frame now?", out, err)
	}
	writes := len(reports[0].Payload.Results)
	if recovery.OnlySyncsBeside(scan.Frames, writes, hash, s.Old, c.authority.Sequencer) {
		t.Error("C reports a journal whose completed sync is altered")
	}
	if !recovery.OnlySyncsBeside(good, writes, hash, s.Old, c.authority.Sequencer) {
		t.Error("C refuses its own journal")
	}
	if recovery.OnlySyncsBeside(good, writes+1, hash, s.Old, c.authority.Sequencer) || recovery.OnlySyncsBeside(good[1:], writes, hash, s.Old, c.authority.Sequencer) {
		t.Error("C takes a journal with a gap")
	}
}

// Attacks on A's own check of a sync frame.
func TestReviewSyncOrder(t *testing.T) {
	c, a, x, s := syncedSealInput(t, 9961, "wsswwsw")
	shared := a.source.source.(*SharedJournal)
	h, err := a.firstHistory(t.Context(), shared, x)
	if err != nil || !a.publishedEvidence(&h, &s.Reports[0], serialExclusion{}) {
		t.Fatal("no history", err)
	}
	if d := h.Reconcile(s); d.Hold != recovery.Running {
		t.Fatalf("unchanged: %q", d.Reason)
	}
	b := c.nodes[roleB].launch
	for name, change := range map[string]func(*record.NormalRecord, *record.NormalBarrier){
		"B's creator":     func(r *record.NormalRecord, _ *record.NormalBarrier) { r.Creator = b },
		"successor":       func(r *record.NormalRecord, _ *record.NormalBarrier) { r.Creator = s.Successor },
		"other recipient": func(_ *record.NormalRecord, p *record.NormalBarrier) { p.Recipient = b },
		"two sources": func(_ *record.NormalRecord, p *record.NormalBarrier) {
			q := p.Sources[0]
			q.Stream.Origin = b.Node
			q.Holder = b
			q.Last.Stream = q.Stream
			q.Last.Creator = b
			p.Sources = append(p.Sources, q)
		},
		"holder B":          func(_ *record.NormalRecord, p *record.NormalBarrier) { p.Sources[0].Holder = b },
		"other certificate": func(_ *record.NormalRecord, p *record.NormalBarrier) { p.Cuts[0].Selected.Certificate.SHA256[0] ^= 1 },
		"other authority":   func(_ *record.NormalRecord, p *record.NormalBarrier) { p.Authority.RegistryRevision++ },
		"twice":             nil,
	} {
		bad := s
		bad.Reports = []recovery.Report{s.Reports[0]}
		bad.Reports[0].Frames = map[record.NormalRef][]byte{}
		encoded := true
		for ref, raw := range s.Reports[0].Frames {
			bad.Reports[0].Frames[ref] = raw
			if ref.Kind != record.NormalBarrierKind || ref.Sequence < 10 { // only the last sync
				continue
			}
			f, _ := record.DecodeNormal(raw)
			p := f.Payload.(record.NormalBarrier)
			if change == nil {
				f.Operation = record.UUID{0x77}
			} else {
				change(&f, &p)
				delete(bad.Reports[0].Frames, ref)
			}
			f.Payload = p
			next, err := record.EncodeNormal(f)
			if err != nil {
				encoded = false
				break
			}
			ref, _ = record.NormalReference(next)
			bad.Reports[0].Frames[ref] = next
		}
		if !encoded {
			t.Logf("%s: not encodable", name)
			continue
		}
		if d := h.Reconcile(bad); d.Hold == recovery.Running {
			t.Errorf("%s: sealed", name)
		} else {
			t.Logf("%s: %q", name, d.Reason)
		}
	}
}

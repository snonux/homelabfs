package normalnode

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// finishedSlot is a real history of A and C up to a write that C's launch left
// open, which another launch of C then finishes. The frames behind the open
// write are made here, so that a test can forge them, the report and the seal by
// package recovery. What daemons write is in replica_successor_real_test.go and in
// package daemoncli (TestReplicaTakesTheHistoryOfManyReturns).
type finishedSlot struct {
	t           *testing.T
	a, c        record.OriginStream
	frames      verify.FrameMap
	streams     map[record.OriginStream][]record.NormalRef
	authority   record.NormalAuthority
	hash        record.Hash
	old         record.Launch
	grant       record.NormalRef
	g           record.NormalGrant
	part        record.NormalRef
	choice      record.NormalRef // of old, or none
	prepared    record.NormalRef // A's first receipt
	cut         record.SelectedRef
	outcome     uint8
	resultValue *record.GrantResult // instead of the grant's
	published   bool
	trimmed     fsservice.ReplicaHistory      // what a check behind a cut reads, or nil for all
	ledger      func(*recovery.Ledger)        // changes A's word on what it knows, or nil
	later       map[uint64]record.NormalGrant // of the slots behind it, as A gave them to old
}

func (h *finishedSlot) Frame(ref record.NormalRef) ([]byte, bool) { return h.frames.Frame(ref) }

func (h *finishedSlot) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	for _, next := range h.streams[ref.Stream] {
		if raw, ok := h.frames[next]; ok && next.Sequence > ref.Sequence && match(reviewBootstrapRecord(h.t, h.frames, next)) {
			return raw, true
		}
	}
	return nil, false
}

func (h *finishedSlot) hold(raw []byte) record.NormalRef {
	h.t.Helper()
	ref, err := record.NormalReference(raw)
	if err != nil {
		h.t.Fatal(err)
	}
	h.frames[ref] = raw
	h.streams[ref.Stream] = append(h.streams[ref.Stream], ref)
	return ref
}

func (h *finishedSlot) end(s record.OriginStream) uint64 {
	if refs := h.streams[s]; len(refs) != 0 {
		return refs[len(refs)-1].Sequence
	}
	return 0
}

// appends writes the next frame of s, as creator.
func (h *finishedSlot) appends(s record.OriginStream, creator record.Launch, op record.UUID, payload any) record.NormalRef {
	h.t.Helper()
	raw, _ := reviewBootstrapEncode(h.t, record.NormalRecord{Stream: s, Sequence: h.end(s) + 1, Operation: op, Creator: creator, Payload: payload})
	return h.hold(raw)
}

// openWrite takes the real frames up to the last one of slot that C wrote before
// it stopped: the fragment, or with chosen its COMMIT.
func openWrite(t *testing.T, v *viewWorld, slot uint64, chosen bool) *finishedSlot {
	t.Helper()
	v.net.settle()
	h := &finishedSlot{t: t, frames: verify.FrameMap{}, streams: map[record.OriginStream][]record.NormalRef{}, authority: v.authority, later: map[uint64]record.NormalGrant{}, old: v.nodes[roleC].launch, outcome: 1}
	var err error
	if h.hash, err = record.NormalAuthorityHash(h.authority); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{roleA, roleC} {
		cur, err := v.svc[i].current().own.Cursor(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for done := false; ; {
			raw, _, err := cur.Next(t.Context())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if g, ok := f.Payload.(record.NormalGrant); ok && g.Slot.Serial > slot {
				h.later[g.Slot.Serial] = g
			}
			if !done {
				done = h.takes(h.hold(raw), f.Payload, slot, chosen)
			}
		}
	}
	if h.part == (record.NormalRef{}) || h.prepared == (record.NormalRef{}) || chosen != (h.choice != record.NormalRef{}) {
		t.Fatal("no open write in this history")
	}
	return h
}

// takes notes a frame of the open write. true: it is the last one of its journal.
func (h *finishedSlot) takes(ref record.NormalRef, payload any, slot uint64, chosen bool) bool {
	switch p := payload.(type) {
	case record.NormalGrant:
		if p.Slot.Serial == slot {
			h.a, h.grant, h.g, h.c = ref.Stream, ref, p, p.Origin
		}
	case record.MemoryAcceptance:
		if p.Grant == h.grant && p.Phase == 1 {
			h.prepared = ref
			return true
		}
	case record.OriginFragment:
		if g, err := record.NormalReference(p.GrantBytes); err != nil {
			h.t.Fatal(err)
		} else if g == h.grant {
			h.part = ref
			return !chosen
		}
	case record.OriginChoice:
		if p.Grant == h.grant {
			h.choice = ref
			return true
		}
	}
	return false
}

func (h *finishedSlot) last(s record.OriginStream) record.NormalRef {
	refs := h.streams[s]
	return refs[len(refs)-1]
}

func (h *finishedSlot) accept(phase uint8, target record.NormalRef) record.NormalRef {
	through := target.Sequence
	if phase == 1 {
		through = 0
	}
	return h.appends(h.a, h.authority.Sequencer, h.g.Operation, record.MemoryAcceptance{Grant: h.grant, Slot: h.g.Slot, Origin: h.c, Recipient: h.authority.Sequencer,
		Phase: phase, Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}})
}

// selects is A's receipt for the choice and its certificate.
func (h *finishedSlot) selects() {
	h.certifies(h.accept(2, h.choice))
}

func (h *finishedSlot) certifies(accepted record.NormalRef) {
	cert := h.appends(h.a, h.authority.Sequencer, h.g.Operation, record.SlotSelection{Grant: h.grant, Slot: h.g.Slot, Predecessor: h.g.Predecessor, Outcome: h.outcome,
		Choice: h.choice, Acceptance: accepted, Volumes: []record.UUID{h.c.Volume}})
	h.cut = record.SelectedRef{Slot: h.g.Slot, Certificate: cert}
}

func (h *finishedSlot) chooses(by record.Launch, outcome uint8) {
	c := record.OriginChoice{Grant: h.grant, Slot: h.g.Slot, Choice: outcome, Fragment: []record.NormalRef{h.part}}
	if outcome == 1 {
		c.Prepared = &h.prepared
	}
	h.outcome, h.choice = outcome, h.appends(h.c, by, h.g.Operation, c)
}

func (h *finishedSlot) results(by record.Launch) {
	h.accept(3, h.resultOf(by))
	h.published = true
}

func (h *finishedSlot) resultOf(by record.Launch) record.NormalRef {
	value := h.g.Result
	if h.outcome == 2 {
		value = h.g.NoEffectResult
	}
	if h.resultValue != nil {
		value = *h.resultValue
	}
	return h.appends(h.c, by, h.g.Operation, record.NormalResult{Grant: h.grant, Selected: h.cut, Value: value})
}

// proves returns next's report of C's journal as it is now, and A's seal for it.
func (h *finishedSlot) proves(next record.Launch) (recovery.Report, record.LifetimeSeal) {
	t := h.t
	t.Helper()
	a := h.authority
	att := segment.ExclusionAttestation{Cluster: a.Cluster, Old: h.old, Successor: next, Boot: id(98), LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone, Revocations: []record.Launch{a.Sequencer}}
	raw, err := segment.EncodeExclusionAttestation(att)
	if err != nil {
		t.Fatal(err)
	}
	exclusion, err := segment.ExclusionAttestationHash(att)
	if err != nil {
		t.Fatal(err)
	}
	last := h.last(h.c)
	scan := recovery.Scan{Stream: h.c, Inspection: segment.OriginInspection{VerifiedThrough: last.Sequence, Last: &last}}
	for _, ref := range h.streams[h.c] {
		if ref.Creator == h.old {
			scan.Frames = append(scan.Frames, recovery.Frame{Ref: ref, Raw: h.frames[ref], Record: reviewBootstrapRecord(t, h.frames, ref)})
		}
	}
	reports, err := recovery.BuildReports(scan, recovery.ReportInput{Authority: h.hash, Successor: next, Previous: h.old, Attempt: id(97), Exclusion: exclusion})
	if err != nil || len(reports) != 1 {
		t.Fatal(len(reports), err)
	}
	l := recovery.Ledger{Authority: a, Old: h.old, Continuous: true, IssuedThrough: h.g.Slot.Serial, RetainedFrames: map[record.NormalRef][]byte{}}
	for _, ref := range h.streams[h.a] {
		switch p := reviewBootstrapRecord(t, h.frames, ref).Payload.(type) {
		case record.NormalGrant:
			f := recovery.Yes
			if ref == h.grant && !h.published {
				f = recovery.No
			}
			l.Grants = append(l.Grants, recovery.LedgerGrant{Ref: ref, Origin: p.Origin, Selected: f, ResultProtected: f, Published: f})
		case record.MemoryAcceptance:
			l.Retained, l.RetainedFrames[ref] = append(l.Retained, ref), h.frames[ref]
		}
	}
	if h.cut.Certificate != (record.NormalRef{}) {
		l.Grants[len(l.Grants)-1].Selected = recovery.Yes
	}
	if h.ledger != nil {
		h.ledger(&l)
	}
	out := recovery.Reconcile(l, recovery.Submission{Old: h.old, Successor: next, Attempt: reports[0].Payload.Attempt, Exclusion: exclusion, Attestation: raw, Reports: reports})
	if out.Hold != recovery.Running {
		t.Fatal(out.Hold, out.Reason)
	}
	return reports[0], out.Seal
}

func (h *finishedSlot) seals(s record.LifetimeSeal) {
	h.t.Helper()
	raw, _, err := recovery.SealFrame(s, h.a, h.end(h.a)+1, h.authority.Sequencer, record.Time{})
	if err != nil {
		h.t.Fatal(err)
	}
	h.hold(raw)
}

// succeeds is the whole return of C: A's seal, then the report in C's journal.
func (h *finishedSlot) succeeds(next record.Launch) {
	r, s := h.proves(next)
	h.seals(s)
	h.hold(r.Raw)
}

// forges is succeeds with a report and a seal that package recovery would not make.
func (h *finishedSlot) forges(next record.Launch, change func(*record.LifetimeReport, *record.LifetimeSeal)) {
	r, s := h.proves(next)
	change(&r.Payload, &s)
	s.Reports = []record.NormalRef{h.appends(h.c, next, r.Payload.Attempt, r.Payload)}
	h.seals(s)
}

// goesOn writes the slot behind h's as by's own, in journal.
func (h *finishedSlot) goesOn(by record.Launch, journal record.UUID) {
	h.t.Helper()
	cut := h.cut
	g, ok := h.later[cut.Slot.Serial+1]
	if !ok {
		h.t.Fatal("no later write in this history")
	}
	g.Predecessor, g.OriginLaunch = &cut, by
	g.Origin.Journal = journal
	g.Cuts = slices.Clone(g.Cuts)
	for i := range g.Cuts {
		g.Cuts[i].Selected = cut
	}
	h.g, h.c, h.outcome = g, g.Origin, 1
	h.grant = h.appends(h.a, h.authority.Sequencer, g.Operation, g)
	h.part = h.appends(h.c, by, g.Operation, record.OriginFragment{GrantBytes: h.frames[h.grant]})
	h.prepared = h.accept(1, h.grant)
	h.chooses(by, 1)
	h.selects()
	h.results(by)
}

// replays rebuilds the view of B from h, through h's last slot.
func (h *finishedSlot) replays(v *viewWorld) (*logicalview.Store, error) {
	r, err := v.svc[roleB].newViewRun(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	baseline, hash, err := r.baseline(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return r.replay(h.t.Context(), h.cut, baseline, hash, h)
}

// noEffect says that the claim of slot in s ended without effect.
func noEffect(s *logicalview.Store, slot uint64) bool {
	return slices.ContainsFunc(s.Claims(), func(c logicalview.Claim) bool { return c.Stage.Slot.Serial == slot && c.Evidence.NoEffect })
}

func successorWorld(t *testing.T, seed uint64) *viewWorld {
	t.Helper()
	v := newViewWorld(t, seed)
	for _, name := range []string{"one", "two", "three"} {
		v.writes(roleC, name)
		v.seen()
	}
	return v
}

// C's next launch finishes the write that its last one left open: it declines
// one that was only staged, and writes the result of a COMMIT, whether A had
// selected that before C stopped or not. After it C goes on behind its report in
// the same journal, or in a new one.
func TestReplicaTakesASlotThatASuccessorFinished(t *testing.T) {
	v := successorWorld(t, 7681)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	for name, build := range map[string]func(slot uint64) *finishedSlot{
		"declined": func(slot uint64) *finishedSlot {
			h := openWrite(t, v, slot, false)
			h.succeeds(next)
			h.chooses(next, 2)
			h.selects()
			h.results(next)
			return h
		},
		"COMMIT selected after the return": func(slot uint64) *finishedSlot {
			h := openWrite(t, v, slot, true)
			h.succeeds(next)
			h.selects()
			h.results(next)
			return h
		},
		"COMMIT selected before": func(slot uint64) *finishedSlot {
			h := openWrite(t, v, slot, true)
			h.selects()
			h.succeeds(next)
			h.results(next)
			return h
		},
	} {
		for _, slot := range []uint64{1, 2} { // slot 1 has the check of the whole graph too
			h := build(slot)
			if name != "declined" {
				h.goesOn(next, []record.UUID{h.c.Journal, id(99)}[slot-1])
			}
			s, err := h.replays(v)
			if err != nil {
				t.Fatalf("%s, slot %d: %v", name, slot, err)
			}
			got, err := viewdigest.Inspect(t.Context(), s, v.volume(), h.cut)
			if err != nil {
				t.Fatal(err)
			}
			if name == "declined" { // the root and the files of the slots before
				if uint64(got.Objects) != slot || !noEffect(s, slot) {
					t.Fatalf("slot %d: a declined write left %d objects", slot, got.Objects)
				}
			} else if got.Digest != v.want[slot+1] {
				t.Fatalf("%s, slot %d: other files than A's", name, slot)
			}
			closeReplicaView(t, s)
			v.unused(roleB)
		}
	}
}

// Each of these is the slot of a successor without the proof, or with one that
// proves something else.
func TestReplicaRefusesASlotWithoutTheProofOfTheSuccessor(t *testing.T) {
	v := successorWorld(t, 7682)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	other := record.Launch{Node: next.Node, Incarnation: id(211)}
	declines := func(h *finishedSlot, by record.Launch) {
		h.chooses(by, 2)
		h.selects()
		h.results(by)
	}
	commits := func(h *finishedSlot, by record.Launch) {
		h.selects()
		h.results(by)
	}
	drop := func(h *finishedSlot, kind uint16) {
		for ref := range h.frames {
			if ref.Kind == kind {
				delete(h.frames, ref)
			}
		}
	}
	const sealKind, reportKind = record.NormalLifetimeSealKind, record.NormalLifetimeReportKind
	for name, tc := range map[string]struct {
		chosen bool
		build  func(h *finishedSlot)
		want   error
		why    string
	}{
		"DECLINE without a seal": {false, func(h *finishedSlot) { declines(h, next) }, fsapi.Invalid, "without a lifetime seal"},
		"result without a seal":  {true, func(h *finishedSlot) { commits(h, next) }, fsapi.Invalid, "without a lifetime seal"},
		"DECLINE by another than the seal names": {false, func(h *finishedSlot) {
			h.succeeds(other)
			declines(h, next)
		}, fsapi.Invalid, "names other launches"},
		"result by another than the seal names": {true, func(h *finishedSlot) {
			h.succeeds(other)
			commits(h, next)
		}, fsapi.Invalid, "names other launches"},
		"a second successor, which is sealed too": {false, func(h *finishedSlot) {
			_, first := h.proves(other)
			h.seals(first)
			h.succeeds(next)
			declines(h, next)
		}, fsapi.Invalid, "second lifetime seal"},
		"a second successor before the result": {true, func(h *finishedSlot) {
			h.succeeds(next)
			h.selects()
			h.seals(record.LifetimeSeal{Authority: h.hash, Old: next, Successor: other, Attempt: id(96), State: 1, IssuedThrough: h.g.Slot.Serial, Exclusion: record.Hash{1}})
			h.results(next)
		}, fsapi.Invalid, "second lifetime seal"},
		"DECLINE of one, result of the other": {false, func(h *finishedSlot) {
			h.succeeds(next)
			h.chooses(next, 2)
			h.selects()
			h.results(other)
		}, fsapi.Invalid, "names other launches"},
		"seal behind the receipt for the DECLINE": {false, func(h *finishedSlot) {
			r, s := h.proves(next)
			h.hold(r.Raw)
			h.chooses(next, 2)
			accepted := h.accept(2, h.choice)
			h.seals(s)
			h.certifies(accepted)
			h.results(next)
		}, fsapi.Invalid, "without a lifetime seal"},
		"seal behind the receipt for the result": {true, func(h *finishedSlot) {
			r, s := h.proves(next)
			h.hold(r.Raw)
			commits(h, next)
			h.seals(s)
		}, fsapi.Invalid, "without a lifetime seal"},
		"DECLINE of what the old launch committed": {true, func(h *finishedSlot) {
			h.succeeds(next)
			declines(h, next)
		}, fsapi.Invalid, "says otherwise about this grant"},
		"result though the seal calls the grant unresolved": {true, func(h *finishedSlot) {
			r, s := h.proves(next)
			s.Unresolved = []record.NormalRef{h.grant}
			h.seals(s)
			h.hold(r.Raw)
			commits(h, next)
		}, fsapi.Invalid, "says otherwise about this grant"},
		"COMMIT by the successor": {false, func(h *finishedSlot) {
			h.succeeds(next)
			h.chooses(next, 1)
			commits(h, next)
		}, fsapi.Invalid, "choice not made by the origin"},
		"another result than the grant's": {true, func(h *finishedSlot) {
			h.succeeds(next)
			value := h.g.Result
			value.AcceptedBytes++
			h.resultValue = &value
			commits(h, next)
		}, fsapi.Invalid, "result differs"},
		"DECLINE before the report": {false, func(h *finishedSlot) {
			h.forges(next, func(r *record.LifetimeReport, _ *record.LifetimeSeal) {
				h.chooses(next, 2)
				r.VerifiedThrough, r.Last = h.choice.Sequence, &h.choice
			})
			h.selects()
			h.results(next)
		}, fsapi.Invalid, "before its report"},
		"seal of another launch than the grant's": {true, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Old = other })
			commits(h, next)
		}, fsapi.Invalid, "names other launches"},
		"seal of another authority": {true, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Authority[0] ^= 1 })
			commits(h, next)
		}, fsapi.Invalid, "names other launches"},
		"seal without the grant": {true, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Grants = s.Grants[:len(s.Grants)-1] })
			commits(h, next)
		}, fsapi.Invalid, "says otherwise about this grant"},
		"seal from before the slot": {true, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.IssuedThrough-- })
			commits(h, next)
		}, fsapi.Invalid, "says otherwise about this grant"},
		"report of another attempt": {true, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Attempt = id(95) })
			commits(h, next)
		}, fsapi.Invalid, "differs from its seal"},
		"report without the staged grant": {false, func(h *finishedSlot) {
			h.forges(next, func(r *record.LifetimeReport, _ *record.LifetimeSeal) { r.Fragments = r.Fragments[:len(r.Fragments)-1] })
			declines(h, next)
		}, fsapi.Invalid, "who staged the grant"},
		"DECLINE though the report has the old COMMIT": {true, func(h *finishedSlot) {
			h.forges(next, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Unresolved = []record.NormalRef{h.grant} })
			declines(h, next)
		}, fsapi.Invalid, "another end of this slot"},
		"result though the report has one": {true, func(h *finishedSlot) {
			h.forges(next, func(r *record.LifetimeReport, _ *record.LifetimeSeal) {
				old := h.choice
				old.Kind = record.NormalResultKind
				r.Results = append(r.Results, old)
			})
			commits(h, next)
		}, fsapi.Invalid, "another end of this slot"},
		"report not here": {false, func(h *finishedSlot) {
			h.succeeds(next)
			declines(h, next)
			drop(h, reportKind)
		}, fsapi.Unavailable, "missing creator bytes"},
		"seal not here": {true, func(h *finishedSlot) {
			h.succeeds(next)
			commits(h, next)
			drop(h, sealKind)
		}, fsapi.Unavailable, "missing frames of A"},
	} {
		for _, slot := range []uint64{1, 2} {
			h := openWrite(t, v, slot, tc.chosen)
			tc.build(h)
			s, err := h.replays(v)
			if s != nil || !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.why) {
				t.Errorf("%s, slot %d: %v; want %v (%s)", name, slot, err, tc.want, tc.why)
			}
			if s != nil {
				closeReplicaView(t, s)
			}
		}
	}
}

// The check of the publications makes its own verifier, and a source that
// cannot be read on from a frame cannot show that no other launch came between.
func TestReplicaSuccessorNeedsTheJournals(t *testing.T) {
	v := successorWorld(t, 7683)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	h := openWrite(t, v, 1, true)
	h.succeeds(next)
	h.selects()
	h.results(next)
	hash := v.closureOfA().machineBaseline(t, v)
	v.checksAgainst(h, h.cut, hash, nil)

	snapshot, _, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), v.authority)
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := fsservice.GenesisSuffix(hash, h.cut, 8, h)
	if err != nil {
		t.Fatal(err)
	}
	c, err := suffix.Next(t.Context(), 0, snapshot.Image)
	if err != nil {
		t.Fatal(err)
	}
	check, err := fsservice.CheckGenesisPublications(v.authority, hash, h.frames)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(t.Context(), snapshot.Image, c); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "origin choice is not durable") {
		t.Fatal("checked without the journals:", err)
	}
}

// A real checkpoint whose slots are all of C's later launch, while the journal
// of the earlier one ends in a result of a slot before them. If the later
// launch wrote that result, only the claims in the checkpoint's artifacts say
// that the journal is not its own. The frame of the result stays as it is, so
// this shows the way of the claims to the check, not a whole adoption.
func TestBootstrapCutBehindAnAdoptedSlot(t *testing.T) {
	w := newRebuildWorld(t, 7684)
	was := w.restartsC(177)
	w.again()
	w.fed(3)
	w.mustPass(w.p)
	stopProducer(t, w.p)
	w.writes(roleC, "after1")
	w.meets()
	w.catchesUp() // without the ended journal: B gets it with the checkpoint alone
	w.rebuilt(7)

	r, in := w.c.round.receiver, receiver.RestoreInput{View: w.settings()}
	_, hash, _, _ := w.b.installedAt()
	_, m, _, err := receiver.InstalledManifest(t.Context(), w.own, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if in.Inputs.Predecessor, err = w.c.installedPredecessor(t.Context(), w.authority, m); err != nil {
		t.Fatal(err)
	}
	if in.Policy, _, err = policyForSelf(t.Context(), r, w.authority, w.b.local.Node, w.b.roles.cfg.runs.capacity); err != nil {
		t.Fatal(err)
	}
	through, err := w.b.publishedBehind(hash, m.Cut)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newReplicaHistory(t.Context(), r.Copy, w.c.round.own, nil)
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := fsservice.ReplicaSuffix(m.Cut, through, 8, h)
	if err != nil {
		t.Fatal(err)
	}
	in.View.Authority, in.Published, in.Frames = w.authority, &suffix, h
	in.CheckPublished = func(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (logicalview.CheckPublication, error) {
		at := slices.IndexFunc(m.Sources, func(c record.SourceCut) bool { return c.Stream == was.stream })
		if at < 0 || m.Sources[at].Last.Kind != record.NormalResultKind || slices.ContainsFunc(m.Slots, func(s record.SlotMapping) bool { return s.Fragment.Stream == was.stream }) {
			t.Fatal("wanted the ended journal with a result at its end, and no slot of it")
		}
		last := *m.Sources[at].Last
		last.Creator = w.nodes[roleC].launch
		m.Sources = slices.Clone(m.Sources)
		m.Sources[at].Last = &last
		if _, err := fsservice.CheckReplicaPublications(m, nil, in.View.Authority, in.Frames); !errors.Is(err, fsapi.Unsupported) {
			t.Error("two journals of one launch are taken without the claims:", err)
		}
		return fsservice.CheckReplicaPublications(m, retired, in.View.Authority, in.Frames)
	}
	s, _, err := r.RestoreInstalled(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	w.sameAsA(s)
}

package sequencer_test

import (
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// origin models O's durable stream and A's role as memory recipient M for a
// remote origin. Every frame it creates is retained in A's frame store.
type origin struct {
	f        *fixture
	launch   record.Launch
	stream   record.OriginStream
	sequence uint64
	durable  uint64 // O's synced prefix
	// per grant
	grantRaw []byte
	grant    record.NormalRef
	g        record.NormalGrant
	fragment record.NormalRef
	choice   record.NormalRef
	accepted record.NormalRef
	cut      record.SelectedRef
	raw      []byte // the last frame of own
	whole    []byte // the fragment
}

func (f *fixture) origin(l record.Launch) *origin {
	if o := f.origins[l.Node]; o != nil {
		return o
	}
	o := &origin{f: f, launch: l, stream: f.stream(l.Node)}
	f.origins[l.Node] = o
	return o
}

// own appends and syncs one frame in O's stream.
func (o *origin) own(payload any) (record.NormalRef, []byte) {
	ref, raw := o.append(payload)
	o.raw = raw
	return ref, raw
}

func (o *origin) append(payload any) (record.NormalRef, []byte) {
	o.f.t.Helper()
	if o.launch == launchA { // O=A: one stream shared with A's own frames
		f := o.f
		ref, raw := f.encode(o.stream, o.launch, f.aNext(), o.g.Operation, payload)
		f.aWrite(ref, raw, true)
		o.durable = ref.Sequence
		return ref, raw
	}
	o.sequence++
	ref, raw := o.f.encode(o.stream, o.launch, o.sequence, o.g.Operation, payload)
	o.durable = o.sequence
	return ref, raw
}

// accept creates M's acceptance: for O!=A in A's own stream through A's
// ledger, for O=A in B's stream.
func (o *origin) accept(phase uint8, target record.NormalRef) record.NormalRef {
	o.f.t.Helper()
	f := o.f
	if f.real != nil {
		return o.realAccept(phase, target)
	}
	a := record.MemoryAcceptance{Grant: o.grant, Slot: o.g.Slot, Origin: o.g.Origin, Recipient: o.g.Recipient, Phase: phase, Target: target, Dependencies: []record.NormalRef{target}}
	if phase > 1 {
		a.DurableThrough = target.Sequence
	}
	if o.g.Recipient == launchB {
		f.bSequence++
		ref, _ := f.encode(f.stream(launchB.Node), launchB, f.bSequence, o.g.Operation, a)
		return ref
	}
	ref, raw := f.encode(f.stream(launchA.Node), launchA, f.aNext(), o.g.Operation, a)
	f.aWrite(ref, raw, false)
	return ref
}

func (f *fixture) encode(stream record.OriginStream, creator record.Launch, seq uint64, op record.UUID, payload any) (record.NormalRef, []byte) {
	f.t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: seq, Operation: op, Creator: creator, Payload: payload})
	if err != nil {
		f.t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.frames.Retain(ref, raw); err != nil {
		f.t.Fatal(err)
	}
	return ref, raw
}

// stage receives the last grant sent to O, syncs its fragment and gets
// PREPARED_ACCEPT from M.
func (o *origin) stage() {
	o.f.t.Helper()
	m := o.f.net.last(o.f.t, "grant")
	if m.to != o.launch {
		o.f.t.Fatalf("last grant went to %v, not %v", m.to, o.launch)
	}
	o.grantRaw = m.frame
	o.grant, o.g = decodeGrant(o.f.t, m.frame)
	o.fragment, o.whole = o.own(record.OriginFragment{GrantBytes: o.grantRaw})
}

// choose syncs COMMIT (after PREPARED_ACCEPT) or DECLINE and gets
// COMMIT_ACCEPT (phase CHOICE) from M.
func (o *origin) choose(commit bool) sequencer.Choice {
	o.f.t.Helper()
	c := record.OriginChoice{Grant: o.grant, Slot: o.g.Slot, Choice: 2, Fragment: []record.NormalRef{o.fragment}}
	if commit {
		prepared := o.accept(1, o.grant)
		c.Choice, c.Prepared = 1, &prepared
	}
	o.choice, _ = o.own(c)
	o.accepted = o.accept(2, o.choice)
	return sequencer.Choice{Grant: o.grant, Choice: o.choice, Acceptance: o.accepted, Sources: o.sources(o.choice)}
}

func (o *origin) sources(last record.NormalRef) []record.SourceCoverage {
	return []record.SourceCoverage{{Stream: o.stream, Holder: o.launch, Through: last.Sequence, Last: last}}
}

// protect receives SELECTED, syncs the fixed result and gets RESULT_ACCEPT.
func (o *origin) protect() sequencer.Protected {
	o.f.t.Helper()
	m := o.f.net.last(o.f.t, "selected")
	ref, err := record.NormalReference(m.frame)
	if err != nil {
		o.f.t.Fatal(err)
	}
	o.cut = record.SelectedRef{Slot: o.g.Slot, Certificate: ref}
	value := o.g.Result
	if r, _ := record.DecodeNormal(m.frame); r.Payload.(record.SlotSelection).Outcome == 2 {
		value = o.g.NoEffectResult
	}
	result, raw := o.own(record.NormalResult{Grant: o.grant, Selected: o.cut, Value: value})
	return sequencer.Protected{Result: raw, ResultAccept: o.accept(3, result), Sources: o.sources(result)}
}

// complete runs the whole COMMIT or DECLINE handshake for the last grant.
func (o *origin) complete(commit bool) {
	o.f.t.Helper()
	o.stage()
	if err := o.f.machine.Choose(o.f.t.Context(), o.choose(commit)); err != nil {
		o.f.t.Fatal(err)
	}
	if err := o.f.machine.Protect(o.f.t.Context(), o.protect()); err != nil {
		o.f.t.Fatal(err)
	}
}

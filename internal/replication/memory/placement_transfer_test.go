package memory_test

import (
	"crypto/sha256"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

// owned is a fake AcceptanceSource: the decoded kind-21 frame for the
// evidence bytes and the holders' durable frontiers.
type owned struct {
	acceptance memory.OwnedAcceptance
	err        error
	durable    uint64
}

func (o *owned) Owned(evidence []byte) (memory.OwnedAcceptance, error) {
	if o.err != nil {
		return memory.OwnedAcceptance{}, o.err
	}
	if sha256.Sum256(evidence) != o.acceptance.Frame.SHA256 {
		return memory.OwnedAcceptance{}, errors.New("evidence is not the kind-21 frame")
	}
	return o.acceptance, nil
}

func (o *owned) Durable(holder record.Launch, s record.OriginStream) (uint64, error) {
	if holder != o.acceptance.Frame.Creator || s != o.acceptance.Frame.Stream {
		return 0, errors.New("unknown holder stream")
	}
	return o.durable, nil
}

// placementCase runs a PREPARED obligation at old A and builds the manifest
// moving it to A' (launchC) with B' = launchB, plus A”s owned acceptance.
func placementCase(t *testing.T) (*memory.Recipient, *slot, *memory.PlacementVerifier, *owned, []byte) {
	t.Helper()
	w := newWorld(t)
	pv := &memory.PlacementVerifier{Attempt: uuid(0x31), Manifest: sha256.Sum256([]byte("manifest")), Sequencer: launchC, Partner: launchB}
	r := recipient(t, w, options{transfer: pv})
	s := w.grant(grantOptions{})
	p, err := r.Prepare(s.prepare())
	if err != nil {
		t.Fatal(err)
	}
	pv.Obligations = []memory.PlacementObligation{{Acceptance: p.Ref, From: launchA, To: launchC}}
	evidence := []byte("kind-21 frame of A'")
	frame := record.NormalRef{Stream: stream(nodeC), Sequence: 9, Creator: launchC, Kind: memory.PlacementAcceptanceKind, SHA256: sha256.Sum256(evidence)}
	src := &owned{acceptance: memory.OwnedAcceptance{Frame: frame, Attempt: pv.Attempt, Manifest: pv.Manifest, Role: memory.RoleSequencer, Accepted: []record.NormalRef{p.Ref}}, durable: 9}
	pv.Source = src
	return r, s, pv, src, evidence
}

// SN16: old A's RAM is released only after owned acceptance: the kind-21
// frame of the new holder names exactly its manifest obligations and is
// durable there.
func TestPlacementTransferReleasesOnlyAfterOwnedAcceptance(t *testing.T) {
	r, s, _, _, evidence := placementCase(t)
	if err := r.Transfer(s.grantRef, launchC, evidence); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Holding(s.grantRef); ok {
		t.Fatal("obligation still held after owned acceptance")
	}
	if u := r.Usage(); u.Used != (admission.Resources{}) {
		t.Fatalf("transfer kept credits %+v", u)
	}
}

func TestPlacementTransferRefusals(t *testing.T) {
	for name, forge := range map[string]func(*memory.PlacementVerifier, *owned, *[]byte){
		"no owned acceptance":   func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.err = errors.New("not fetched") },
		"evidence bytes differ": func(_ *memory.PlacementVerifier, _ *owned, e *[]byte) { *e = []byte("other bytes") },
		"not durable at holder": func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.durable = 8 },
		"other attempt":         func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.acceptance.Attempt = uuid(0x32) },
		"other manifest":        func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.acceptance.Manifest = record.Hash{9} },
		"wrong role":            func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.acceptance.Role = memory.RolePartner },
		"not kind 21":           func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.acceptance.Frame.Kind = 5 },
		"created by another":    func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.acceptance.Frame.Creator = launchB },
		"acceptance omits it":   func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) { o.acceptance.Accepted = nil },
		"acceptance adds extra": func(_ *memory.PlacementVerifier, o *owned, _ *[]byte) {
			o.acceptance.Accepted = append(o.acceptance.Accepted, fake(5))
		},
		"manifest lacks it": func(p *memory.PlacementVerifier, o *owned, _ *[]byte) {
			p.Obligations = nil
			o.acceptance.Accepted = nil
		},
		"manifest names other M": func(p *memory.PlacementVerifier, _ *owned, _ *[]byte) { p.Obligations[0].From = launchB },
		"target not A' or B'": func(p *memory.PlacementVerifier, _ *owned, _ *[]byte) {
			p.Sequencer = record.Launch{Node: nodeC, Incarnation: uuid(0x9a)}
		},
		"no source": func(p *memory.PlacementVerifier, _ *owned, _ *[]byte) { p.Source = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r, s, pv, src, evidence := placementCase(t)
			forge(pv, src, &evidence)
			if err := r.Transfer(s.grantRef, launchC, evidence); !errors.Is(err, memory.ErrTransfer) {
				t.Fatalf("transfer: %v", err)
			}
			if _, ok := r.Holding(s.grantRef); !ok {
				t.Fatal("refused transfer released old A's RAM")
			}
		})
	}
}

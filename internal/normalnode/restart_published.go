package normalnode

import (
	"bytes"
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Only the first in-process ordered origin and the lab mount use this path. No
// delivery, retirement, mounted domains or clients. An NFS client of the lab
// mount is no domain: C's NFS server was part of the old launch, and A's only
// passes calls to C (LabRelay), so nothing here submits for A. The accepting session supplies
// the pinned old launch and the successor separately from the proposal.
func (s RestartSessions) SealPublishedReplica(ctx context.Context, peer record.Launch, prior record.UUID, proof, raw []byte) (*RestartSeal, error) {
	return s.sealPublished(ctx, peer, prior, proof, raw, nil, false)
}

// SealOpenReplica is SealPublishedReplica for an origin that may have left one write or one
// sync open. tail are the last frames of its journal, which A may never have got.
func (s RestartSessions) SealOpenReplica(ctx context.Context, peer record.Launch, prior record.UUID, proof, raw []byte, tail [][]byte) (*RestartSeal, error) {
	if s.Node.Client() == nil || !s.Node.Client().restarts {
		return nil, ErrNotReady
	}
	return s.sealPublished(ctx, peer, prior, proof, raw, tail, true)
}

func (s RestartSessions) sealPublished(ctx context.Context, peer record.Launch, prior record.UUID, proof, raw []byte, tail [][]byte, open bool) (*RestartSeal, error) {
	a, h, ok := s.Candidate()
	r := s.Node.repl
	if !ok || !r.ordered || s.Node.Client() != nil && !s.Node.Client().restarts || s.Node.Promises() == nil || s.Node.Transport() == nil {
		return nil, ErrNotReady
	}
	old := record.Launch{Node: peer.Node, Incarnation: prior}
	att, err := segment.DecodeExclusionAttestation(proof)
	if err != nil || att.Cluster != a.Cluster || att.Old != old || att.Successor != peer || att.Clients != segment.ClientsNone ||
		att.LocalCache != segment.CacheBootChanged || len(att.Revocations) != 1 || att.Revocations[0] != a.Sequencer {
		return nil, ErrNotReady
	}
	sub, ok := publishedSubmission(proof, raw, open)
	if !ok || sub.Old != old || sub.Successor != peer || sub.Reports[0].Payload.Authority != h {
		return nil, ErrNotReady
	}
	x := serialExclusion{authority: a, old: old, successor: peer, attempt: sub.Attempt, exclusion: sub.Exclusion, continuous: true}
	if open {
		x.allowOpen(tail)
	}
	t := &RestartSeal{sessions: s, prior: restartPeer{prior, peer.Incarnation, h}, report: sub.Reports[0].Ref, attestation: bytes.Clone(proof),
		exclusion: &x, proposal: bytes.Clone(raw)}
	ctx, release, err := r.lease.takeOver(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	cl, err := t.closure()
	if err != nil {
		return nil, err
	}
	out, err := cl.firstPublishedSeal(ctx, x, t.attestation, t.proposal, fsapi.WallClock{}.Now())
	if err != nil {
		return nil, err
	}
	if !out.Durable || out.Hold != recovery.Running || !open && len(out.Resend) != 0 {
		return nil, ErrNotReady
	}
	t.raw, t.unstaged = out.Seal, out.Grant
	return t, nil
}

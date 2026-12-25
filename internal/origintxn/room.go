package origintxn

import (
	"git.buetow.org/homelabfs/internal/journal/record"
)

// How many bytes a run may write (RunRequest.Bytes). A frame can have 8 MiB, but a phase
// frame holds references, the closure and a few names. So the bound comes from what the
// frame says, and a plan that is larger is rejected before it is bound.
const (
	refBytes     = 256      // an encoded NormalRef
	smallFrame   = 2 << 10  // certificate, acceptance, choice or result
	headBytes    = 4 << 10  // a grant without what follows here
	memberBytes  = 1 << 10  // what a grant says of one member volume
	domainBytes  = 128      // and of one barrier domain
	setupContent = 16 << 10 // the client's part of a session record
	planContent  = 16 << 10 // the plan's part of a grant, beside the client's own names
)

// slotBytes bounds what one slot takes in one stream: in A's its grant and
// certificate, and as M three acceptances or as O the fragment around the grant, the
// choice and the result. O and M write less.
func (s *Sequencer) slotBytes(content int) int { return 2*s.grantBytes(content) + 4*smallFrame }

func (s *Sequencer) grantBytes(content int) int {
	return headBytes + s.authorityBytes + memberBytes*len(s.cfg.Authority.Volumes) + domainBytes*len(s.cfg.Domains) + content
}

// content bounds what the request and its plan add to a grant. The claim has the whole
// request; the bind and the prepares have the plan. The bind names the credentials five
// times: its own, and with source, both parents and the object that is replaced.
func (t *txn) content() int {
	b, err := record.EncodeOriginal(t.req.Original)
	if err != nil {
		return planContent // Execute has encoded it before
	}
	return planContent + len(b) + 5*4*len(t.req.Credentials.Groups)
}

// fits says whether each grant that carries the plan stays in the run's room. It encodes
// them as their phases will; only the slot and the reference to the begin are not the
// final ones, and their size does not change. What does not encode does not fit.
func (t *txn) fits(s *Sequencer) bool {
	limit, anchor := s.grantBytes(t.content()), t.id.Request.Session.Anchor
	if !t.encodes(s, anchor, limit, t.bindGrant(s, s.header(t.req.Origin, anchor))) {
		return false
	}
	for _, v := range t.participants {
		redo := t.plan.Redo[v]
		digest, err := record.TxnRedoDigest(redo)
		begin := t.claim.ref
		begin.Kind, begin.Stream.Volume = record.TxnBeginKind, v
		if err != nil || !t.encodes(s, v, limit, record.TxnPrepared{Header: s.header(t.req.Origin, v), ID: t.id, Begin: begin, Coordinator: s.members()[0], Term: t.term, Redo: redo, RedoSHA256: digest}) {
			return false
		}
	}
	return true
}

func (t *txn) encodes(s *Sequencer, volume record.UUID, limit int, payload any) bool {
	self := s.cfg.Authority.Sequencer
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: s.cfg.Journals(self.Node, volume), Sequence: 1, Operation: t.req.Operation, Creator: self, Payload: payload})
	return err == nil && len(raw) <= limit
}

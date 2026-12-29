package placement

import (
	"bytes"
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// evidenceOf derives a participant step's COMPLETE evidence from its
// persisted answer: the appended frame for P2, I2 and an I7 with instance,
// the acknowledgement of the answering launch otherwise.
func evidenceOf(code uint16, ans Answer) ([]transition.Evidence, error) {
	switch code {
	case codeP2, codeI2, codeI7:
		if ans.Ref == nil {
			return nil, fmt.Errorf("placement: step %d answer without a frame", code)
		}
		loc, err := record.EncodeNormalRef(*ans.Ref)
		return []transition.Evidence{{Class: transition.ClassFrame, Digest: ans.Ref.SHA256, Locator: loc}}, err
	}
	loc := append(append([]byte{}, ans.Launch.Node[:]...), ans.Launch.Incarnation[:]...)
	return []transition.Evidence{{Class: transition.ClassAcknowledge, Digest: ans.Digest, Locator: loc}}, nil
}

// accept checks one answer against its request: the addressed incarnation
// answered, and the answer binds exactly this request.
func (a *Actions) accept(ctx context.Context, code uint16, to record.Launch, req Request, ans Answer, pred record.NormalAuthority) error {
	bad := func(what string) error {
		return fmt.Errorf("placement: step %d answer from %s: %s", code, to.Node, what)
	}
	if ans.Launch != to {
		return bad("another incarnation answered")
	}
	p := a.cfg.Plan
	switch code {
	case codeP1:
		rc := ans.Receipt
		if rc == nil || rc.Holder != to || rc.Volume != p.Volume || rc.Predecessor != p.Authority || rc.Checkpoint == (record.Hash{}) || ans.Digest != ackDigest(code, to, *rc) {
			return bad("receipt")
		}
	case codeI6:
		if ans.Quiesced == nil || ans.Digest != ackDigest(code, to, *ans.Quiesced) {
			return bad("quiesce acknowledgement")
		}
		if !ans.Quiesced.settled(to.Node) {
			return bad("a slot of the sequencer itself is still open")
		}
		if ans.Quiesced.Head == nil {
			return checkBoundary(*ans.Quiesced, pred, p.Authority)
		}
	case codeI7:
		if ans.Ref == nil || ans.Digest != ackDigest(code, to, closeContent{*ans.Ref, ans.Boundary}) {
			return bad("origin close")
		}
		_, err := a.boundary(ctx, pred)
		return err
	case codeP2:
		return acceptReadiness(*req.Readiness, to, ans)
	case codeI8:
		return acceptFrame(to, ans, record.NormalPromiseKind, req.Promise.Promise)
	case codeI2:
		return acceptFrame(to, ans, record.NormalPlacementTransitionKind, *req.Manifest)
	case codeI3:
		if d, err := transition.InstallationDigest(req.Install.Installation); err != nil || ans.Digest != d {
			return bad("installation digest")
		}
	case codeI5:
		if ans.Digest != ackDigest(code, to, *req.Reverify) {
			return bad("re-verification")
		}
	case codeV1:
		if ans.Digest != ackDigest(code, to, *req.Serve) {
			return bad("serve acknowledgement")
		}
	}
	return nil
}

// acceptFrame: the answer's frame is of kind, created by to, hashes to its
// ref, and carries exactly payload.
func acceptFrame(to record.Launch, ans Answer, kind uint16, payload any) error {
	if ans.Ref == nil || ans.Ref.Kind != kind || ans.Ref.Creator != to {
		return fmt.Errorf("placement: frame of kind %d by %s missing", kind, to.Node)
	}
	ref, err := record.NormalReference(ans.Frame)
	if err != nil || ref != *ans.Ref {
		return fmt.Errorf("placement: frame bytes do not match their ref (%v)", err)
	}
	rec, err := record.DecodeNormal(ans.Frame)
	if err != nil {
		return err
	}
	rec.Payload = payload
	want, err := record.EncodeNormal(rec)
	if err != nil || !bytes.Equal(want, ans.Frame) {
		return fmt.Errorf("placement: frame of kind %d does not carry the requested payload (%v)", kind, err)
	}
	return nil
}

// acceptReadiness: D's current incarnation created a kind-29 record of this
// attempt and volume over the predecessor whose Through is V's boundary cut,
// with the capacity reserve held.
func acceptReadiness(req ReadinessRequest, to record.Launch, ans Answer) error {
	if ans.Ref == nil || ans.Ref.Kind != record.NormalPlacementReadinessKind || ans.Ref.Creator != to {
		return fmt.Errorf("placement: readiness record by %s missing", to.Node)
	}
	ref, err := record.NormalReference(ans.Frame)
	if err != nil || ref != *ans.Ref {
		return fmt.Errorf("placement: readiness bytes do not match their ref (%v)", err)
	}
	rec, err := record.DecodeNormal(ans.Frame)
	if err != nil {
		return err
	}
	pr, ok := rec.Payload.(record.PlacementReadiness)
	if !ok || pr.Transition != req.Attempt || pr.Volume != req.Volume || pr.Predecessor != req.Predecessor || pr.Through != req.Through || pr.Reserve < req.Reserve {
		return fmt.Errorf("placement: readiness record does not bind this attempt, volume, boundary and reserve")
	}
	return nil
}

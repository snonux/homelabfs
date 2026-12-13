package emergency

import (
	"bytes"
	"crypto/sha256"
	"math"
	"reflect"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The v1 semantic invariants (record/validate.go and record/context.go) are
// unexported, so the T walker re-applies them here to the v1-shaped value
// and its slots. Substitution-free values are checked by the exported strict
// v1 encoders instead: Intent through record.EncodeIntent, Mutation and Redo
// by lowering into a v1 MUTATION frame with the same header.

func invariant(name string) error { return errorf(ErrValue, "semantic invariant: %s", name) }

func next(old, new uint64) bool { return old < math.MaxUint64 && new == old+1 }

// checkStruct applies the per-type invariants after a struct is decoded.
func (d *tDecoder) checkStruct(v reflect.Value, path string) error {
	switch x := v.Interface().(type) {
	case record.Time:
		if !x.Valid() {
			return invariant("time")
		}
	case record.DecisionRef:
		return d.checkDecisionRef(x, path)
	case record.PrepareRef:
		ref := d.slot(join(path, "Prepare")).Record
		if ref.Encoding == EncodingNormal3 || UUID(x.Participant) != ref.Frame.Position.Volume {
			return invariant("PrepareRef")
		}
	case record.Binding:
		return d.checkBinding(x, path)
	case record.TerminalResult:
		return checkResult(x, d.provisional[path])
	case record.Alias:
		entry := x.Invalidate&3 != 0
		if entry && (x.Parent == nil || !validName(x.Name)) || !entry && x.Name != "" || x.Invalidate&12 != 0 && x.Object == nil {
			return invariant("Alias")
		}
	case record.Tail:
		if !sameStream(x.Received, x.Durable) || !sameStream(x.Received, x.Accepted) || !sameStream(x.Received, x.Applied) ||
			x.Durable.Sequence > x.Received.Sequence || x.Accepted.Sequence > x.Received.Sequence || x.Applied.Sequence > x.Received.Sequence {
			return invariant("Tail")
		}
	default:
		return checkEdit(v.Interface())
	}
	return nil
}

// checkEdit applies the namespace edit invariants (outside an Intent these
// occur only in VOLUME_INIT; inside one EncodeIntent applies them).
func checkEdit(value any) error {
	valid := true
	switch x := value.(type) {
	case record.Metadata:
		valid = (x.Type != 2 || x.Size == 0) && (x.Type != 1 || x.Nlink <= 4096)
		if x.Type == 3 {
			valid = valid && len(x.SymlinkText) > 0 && x.Size == uint64(len(x.SymlinkText)) && !bytes.Contains(x.SymlinkText, []byte{0})
		} else {
			valid = valid && len(x.SymlinkText) == 0
		}
	case record.EntryState:
		valid = x.Target == nil || x.Revision != 0
	case record.ObjectEdit:
		valid = next(x.ExpectedRevision, x.After.Revision)
	case record.LedgerEdit:
		valid = next(x.ExpectedRevision, x.ResultingRevision) && uint64(len(x.Remove)) <= x.ExpectedNlink &&
			x.ResultingNlink == x.ExpectedNlink-uint64(len(x.Remove))+uint64(len(x.Add))
		for _, a := range x.Remove {
			for _, b := range x.Add {
				valid = valid && (a.Parent != b.Parent || a.Name != b.Name)
			}
		}
	case record.ParentEdit:
		previous := uint64(0)
		if x.Before != nil {
			previous = x.Before.Revision
		}
		valid = next(previous, x.After.Revision)
	}
	if !valid {
		return invariant(reflect.TypeOf(value).String())
	}
	return nil
}

func sameStream(a, b record.Position) bool {
	return a.Volume == b.Volume && a.Generation == b.Generation && a.Configuration == b.Configuration && a.Epoch == b.Epoch
}

// checkDecisionRef requires a v1/E2 decision ref whose position is the
// decision's coordinator history. Normal3 has no transaction frames (D5).
func (d *tDecoder) checkDecisionRef(x record.DecisionRef, path string) error {
	ref := d.slot(join(path, "Decision")).Record
	if ref.Encoding == EncodingNormal3 {
		return errorf(ErrModeConfusion, "%s: decision ref names a normal3 frame", path)
	}
	p := ref.Frame.Position
	if UUID(x.ID.Coordinator) != p.Volume || UUID(x.ID.Generation) != p.Generation || UUID(x.ID.Configuration) != p.Configuration || x.ID.Epoch != p.Epoch {
		return invariant("DecisionRef")
	}
	return nil
}

func (d *tDecoder) checkBinding(x record.Binding, path string) error {
	anchor := record.UUID(d.slot(join(path, "Request")).Request.ID.Anchor)
	valid := len(x.Participants) > 0 && x.Coordinator == x.Participants[0] && containsRecordUUID(x.Participants, anchor)
	for _, e := range x.Intent.SelectedMetadata {
		valid = valid && containsRecordUUID(x.Participants, e.Object.Home)
	}
	var auths []AuthorityRef
	for _, s := range d.slots {
		if strings.HasPrefix(s.Path, join(path, "Authorities[")) {
			auths = append(auths, s.Authority)
		}
	}
	valid = valid && len(auths) == len(x.Participants)
	for i, a := range auths {
		valid = valid && a.Volume() == UUID(x.Participants[i]) && a.Tag == auths[0].Tag
		if i > 0 && a.Tag == AuthorityNormalV1 {
			n, first := a.NormalV1, auths[0].NormalV1
			valid = valid && n.Owner == first.Owner && n.Partner == first.Partner && reflect.DeepEqual(n.Members, first.Members)
		}
	}
	if !valid {
		return invariant("Binding")
	}
	return nil
}

func containsRecordUUID(set []record.UUID, u record.UUID) bool {
	for _, v := range set {
		if v == u {
			return true
		}
	}
	return false
}

// checkResult is the v1 terminal/provisional result rule.
func checkResult(v record.TerminalResult, provisional bool) error {
	valid := v.Code == 11 || len(v.Conflicts) == 0
	switch v.Status {
	case 1:
		valid = valid && v.Code == 0 && v.Source != nil
		if !provisional {
			valid = valid && v.Decision != nil && len(v.Committed) > 0 && v.Visibility != nil
		}
	case 2:
		valid = valid && v.Code != 0 && (provisional || v.Decision != nil) && len(v.Committed) == 0 && v.Visibility == nil
	case 3:
		valid = valid && v.Code != 0 && v.Decision == nil && v.Visibility == nil && len(v.Committed) == 0
	default:
		valid = false
	}
	if provisional {
		valid = valid && v.Decision == nil && v.Visibility == nil && len(v.Committed) == 0
	}
	if !valid {
		return invariant("terminal/provisional result")
	}
	return nil
}

// checkIdentityPrefix applies l.165-168: number 1 and the body's principal,
// anchor and nonce equal to the inner V1 identity.
func checkIdentityPrefix(inh *Inherited) error {
	if inh.Identity == nil {
		return nil
	}
	id := inh.Identity.ID
	var p record.Principal
	var anchor, nonce record.UUID
	switch b := inh.Body.Value.(type) {
	case record.Session:
		p, anchor, nonce = b.Principal, b.Anchor, b.Nonce
	case record.SessionRetire:
		p, anchor, nonce = b.Principal, b.Anchor, b.Nonce
	case record.SessionClose:
		p, anchor, nonce = b.Principal, b.Anchor, b.Nonce
	}
	if id.Number != 1 || UUID(p.Realm) != id.Principal.Realm || p.Subject != string(id.Principal.Subject) ||
		UUID(anchor) != id.Anchor || UUID(nonce) != id.Nonce {
		return invariant("session identity prefix")
	}
	return nil
}

// v1Header lowers a 2.x header to the v1 header type.
func v1Header(h FrameHeader) record.Header {
	return record.Header{
		Volume: record.UUID(h.Volume), Generation: record.UUID(h.Generation), Configuration: record.UUID(h.Configuration),
		Epoch: h.Epoch, Sequence: h.Sequence, Operation: record.UUID(h.Operation), Incarnation: record.UUID(h.Incarnation),
		Observed: record.Time{Seconds: h.Observed.Seconds, Nanoseconds: h.Observed.Nanoseconds},
	}
}

// checkLowered validates a substitution-free Mutation, with its local-home
// rules, by encoding it as a v1 MUTATION frame with the same header.
func checkLowered(h FrameHeader, m record.Mutation) error {
	if _, err := record.Encode(record.Record{Header: v1Header(h), Payload: m}); err != nil {
		return errorf(ErrValue, "mutation: %v", err)
	}
	return nil
}

// ownerRef requires an owner-stream ref; a normal3 ref has no stream kind.
func ownerRef(r RecordRef) bool {
	return r.Encoding == EncodingNormal3 || r.Frame.StreamKind == StreamOwner
}

func sameRequest(a, b RequestID2) bool { return reflect.DeepEqual(a, b) }

// ownerRoles and reporterRoles are the v1 typed reference roles
// (record.validateReferenceRoles), applied by the last field name of a slot.
var (
	ownerRoles = map[string]bool{
		"Mutation": true, "Commit": true, "Claim": true, "Bind": true, "Begin": true, "Binding": true,
		"Decision": true, "Prepare": true, "Retention": true, "Retirement": true, "Fence": true,
		"Fences": true, "Recovery": true, "TerminalResults": true, "ClosedSessions": true,
		"Installs": true, "CacheBarriers": true, "PinsReleased": true, "CheckpointAccepts": true, "Selected": true,
	}
	reporterRoles = map[string]bool{"Acceptance": true, "PriorAcceptances": true, "Promises": true, "Reports": true}
)

func lastField(path string) string {
	if i := strings.IndexByte(path, '['); i >= 0 {
		path = path[:i]
	}
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// checkCommon applies the rules shared by every inherited body: typed
// reference roles and the mode-NORMAL authority rule. In mode E the
// reporter roles do not apply: INSTALL.acceptance holds owner-stream
// E_PROTECT/E_IMPORT proofs, never ACCEPT (l.205-206; decided 2026-12-13
// under the owner's delegation; the owner may override).
func (d *tDecoder) checkCommon(v reflect.Value) error {
	exitConfiguration := false
	if c, ok := v.Interface().(record.Configuration); ok && c.Authorization.Kind == 12 {
		exitConfiguration = true
	}
	for _, s := range d.slots {
		field := lastField(s.Path)
		switch s.Kind {
		case SlotRecord:
			if s.Record.Encoding == EncodingNormal3 {
				continue
			}
			if ownerRoles[field] && s.Record.Frame.StreamKind != StreamOwner ||
				d.ctx.mode == ModeNormal && reporterRoles[field] && s.Record.Frame.StreamKind != StreamReporter {
				return errorf(ErrValue, "%s: reference stream role", s.Path)
			}
		case SlotAuthority:
			// An exit configuration may name emergency predecessors; nothing
			// else in a NORMAL body may carry an emergency authority.
			exitPredecessor := exitConfiguration && strings.HasPrefix(s.Path, "Predecessors[")
			if d.ctx.mode == ModeNormal && s.Authority.Tag != AuthorityNormalV1 && !exitPredecessor {
				return errorf(ErrModeConfusion, "%s: emergency authority in a NORMAL body", s.Path)
			}
		}
	}
	return nil
}

// checkPayload applies the header-dependent and per-kind invariants of a
// complete inherited body.
func (d *tDecoder) checkPayload(v reflect.Value) error {
	if err := d.checkCommon(v); err != nil {
		return err
	}
	switch p := v.Interface().(type) {
	case record.Mutation:
		return checkLowered(d.ctx.header, p)
	case record.VolumeInit:
		return d.checkVolumeInit(p)
	case record.Commit:
		if !ownerRef(d.slot("Mutation").Record) {
			return invariant("Commit")
		}
	case record.Barrier:
		if (p.Scope <= 2) != (p.Object != nil) {
			return invariant("Barrier")
		}
	case record.HandleRelease:
		if (p.Reason == 2) != (p.Fence != nil) {
			return invariant("HandleRelease")
		}
	case record.Pin:
		if (p.Action == 2) != (p.Predecessor != nil) {
			return invariant("Pin")
		}
	case record.OrdinaryResult:
		return d.checkOrdinaryResult(p)
	case record.SessionRetire:
		if p.NewFloor <= p.PreviousFloor {
			return invariant("SessionRetire")
		}
	case record.SessionClose:
		if (p.Floor == 0) != (p.Retirement == nil) {
			return invariant("SessionClose")
		}
	case record.ViewBarrier:
		if !p.Drained || p.Affinity != p.OldVisibility.Affinity || p.Affinity != p.NewVisibility.Affinity ||
			!next(p.OldVisibility.Generation, p.NewVisibility.Generation) || p.Attestation.Kind != 7 {
			return invariant("ViewBarrier")
		}
	default:
		return d.checkRequestPayload(v)
	}
	return nil
}

func (d *tDecoder) checkVolumeInit(p record.VolumeInit) error {
	h := d.ctx.header
	wellFormed := p.Initial.Type == 2 && p.RootParent.Parent == p.Root && p.RootParent.ParentEntryRevision == 0 &&
		p.RootLedger.Object == p.Root && p.Initial.Revision == 1 && p.RootLedger.ExpectedRevision == 0 &&
		p.RootParent.Revision == 1 && p.Authorization.Kind == 6
	if !wellFormed {
		return invariant("VolumeInit")
	}
	if UUID(p.Root.Home) != h.Volume || d.slot("Authority").Authority.Volume() != h.Volume {
		return invariant("VolumeInit root/authority home")
	}
	return nil
}

func (d *tDecoder) checkOrdinaryResult(p record.OrdinaryResult) error {
	commit, resolution := d.slot("Commit"), d.slot("Resolution")
	valid := ownerRef(d.slot("Mutation").Record) &&
		(p.Outcome != 1 || commit != nil && p.Code == 0) &&
		(p.Outcome != 2 || commit == nil && resolution != nil && p.Code != 0 && p.AcceptedBytes == 0)
	if !valid {
		return invariant("OrdinaryResult")
	}
	return nil
}

// checkRequestPayload covers the anchored-request and transaction kinds.
func (d *tDecoder) checkRequestPayload(v reflect.Value) error {
	switch p := v.Interface().(type) {
	case record.RequestClaim:
		digest, err := d.slot("Document").Document.Digest(d.minor)
		if err != nil || digest != [32]byte(p.Digest) {
			return invariant("RequestClaim digest")
		}
	case record.RequestBind:
		if !ownerRef(d.slot("Claim").Record) {
			return invariant("RequestBind")
		}
	case record.RequestResult:
		if !ownerRef(d.slot("Claim").Record) || p.Result.Status != 3 && d.slot("Binding") == nil {
			return invariant("RequestResult")
		}
	case record.Begin:
		return d.checkBegin(p)
	case record.TxAnchor:
		if !sameRequest(d.slot("Request").Request, d.slot("Binding.Request").Request) || p.Digest != p.Binding.RequestDigest {
			return invariant("TxAnchor")
		}
	case record.Prepared:
		return d.checkPrepared(p)
	case record.Decision:
		return d.checkDecision(p)
	case record.Install:
		return d.checkInstall(p)
	case record.Complete:
		return d.checkComplete(p)
	default:
		return d.checkRecoveryPayload(v)
	}
	return nil
}

func (d *tDecoder) checkBegin(p record.Begin) error {
	doc := d.slot("Document").Document
	digest, err := doc.Digest(d.minor)
	if err != nil || digest != [32]byte(p.Binding.RequestDigest) || !sameRequest(doc.ID, d.slot("Binding.Request").Request) {
		return invariant("Begin request")
	}
	var match bool
	switch doc.Class {
	case DocumentInternal:
		match = bytes.Equal(d.spans["Document.Internal.Intent"], d.spans["Binding.Intent"])
	case DocumentOriginal:
		match = publicIntentMatches(*doc.Original, p.Binding.Intent)
	}
	if !match {
		return invariant("Begin intent")
	}
	return nil
}

func publicIntentMatches(original record.OriginalRequest, intent record.Intent) bool {
	switch original.Operation {
	case 1:
		rename, ok := intent.Arguments.(record.Rename)
		return intent.Kind == 7 && ok && rename.Policy == original.Replacement && (original.ExpectedSource == nil || *original.ExpectedSource == rename.Source)
	case 2:
		link, ok := intent.Arguments.(record.Link)
		return intent.Kind == 4 && ok && (original.ExpectedSource == nil || *original.ExpectedSource == link.Source)
	}
	return false
}

func (d *tDecoder) checkPrepared(p record.Prepared) error {
	if !sameRequest(d.slot("Request").Request, d.slot("Binding.Request").Request) || p.Digest != p.Binding.RequestDigest ||
		sha256.Sum256(d.spans["Operation.Redo"]) != [32]byte(p.RedoSHA256) ||
		!bytes.Equal(d.spans["Binding.Intent"], d.spans["Operation.Intent"]) {
		return invariant("Prepared")
	}
	return checkLowered(d.ctx.header, p.Operation)
}

func (d *tDecoder) checkDecision(p record.Decision) error {
	h, a := d.ctx.header, d.slot("Authority").Authority
	// Outcome and result status must agree: 1 commit, 2 abort.
	agrees := (p.Outcome == 1 && p.Result.Status == 1) || (p.Outcome == 2 && p.Result.Status == 2)
	if !agrees {
		return invariant("Decision outcome")
	}
	if UUID(p.ID.Coordinator) != h.Volume || UUID(p.ID.Generation) != h.Generation || UUID(p.ID.Configuration) != h.Configuration ||
		p.ID.Epoch != h.Epoch || a.Volume() != h.Volume ||
		a.Tag == AuthorityNormalV1 && (a.NormalV1.Generation != h.Generation || a.NormalV1.Configuration != h.Configuration || a.NormalV1.Epoch != h.Epoch) {
		return invariant("Decision history/authority differs from coordinator identity")
	}
	return nil
}

func (d *tDecoder) checkInstall(p record.Install) error {
	req := d.slot("Request").Request
	valid := sameRequest(req, d.slot("Binding.Request").Request) && sameRequest(req, d.slot("Decision.ID.Request").Request) &&
		p.Digest == p.Binding.RequestDigest &&
		(p.Outcome == 1 && p.Prepare != nil && p.Redo != nil && p.Applied.Sequence > 0 || p.Outcome == 2 && p.Redo == nil)
	if valid && p.Outcome == 1 {
		redo := d.spans["Redo"]
		valid = len(redo) > 1 && sha256.Sum256(redo[1:]) == [32]byte(p.Prepare.RedoSHA256)
	}
	if !valid {
		return invariant("Install")
	}
	if p.Prepare != nil && UUID(p.Prepare.Participant) != d.ctx.header.Volume {
		return invariant("INSTALL prepare participant differs from header volume")
	}
	if p.Redo != nil {
		return checkLowered(d.ctx.header, record.Mutation{Intent: p.Binding.Intent, Redo: *p.Redo})
	}
	return nil
}

func (d *tDecoder) checkComplete(p record.Complete) error {
	valid := sameRequest(d.slot("Request").Request, d.slot("Decision.ID.Request").Request) && p.Result.Decision != nil &&
		bytes.Equal(d.spans["Result.Decision"][1:], d.spans["Decision"])
	if valid && p.Result.Status == 1 {
		valid = bytes.Equal(d.spans["Result.Committed"], d.spans["Installed"]) && p.Result.Visibility != nil &&
			bytes.Equal(d.spans["Result.Visibility"][1:], d.spans["Visibility"])
	}
	if !valid {
		return invariant("Complete")
	}
	return nil
}

// checkRecoveryPayload covers recovery, reporter and structural kinds.
func (d *tDecoder) checkRecoveryPayload(v reflect.Value) error {
	h := d.ctx.header
	switch p := v.Interface().(type) {
	case record.Promise:
		return reporterIncarnation(p.ReporterIncarnation, h)
	case record.TailReport:
		return reporterIncarnation(p.ReporterIncarnation, h)
	case record.Accept:
		return d.checkAccept(p)
	case record.RecoverySelect:
		if (p.SlotKind == 2) != (p.Binding != nil) || (p.Selected != nil) == p.AbsenceAbort {
			return invariant("RecoverySelect")
		}
	case record.SegmentOpen:
		return d.checkOpen(p)
	case record.SegmentSeal:
		// The seal's range, frame and byte counts must be self-consistent,
		// and the seal frame itself must follow the last sealed sequence.
		consistent := p.First > 0 && p.LastBeforeSeal >= p.First && p.LastBeforeSeal < math.MaxUint64 &&
			p.FrameCount == p.LastBeforeSeal-p.First+1 && p.ByteCount >= 184 && p.ByteCount <= record.MaxSegment-228
		if !consistent || !next(p.LastBeforeSeal, h.Sequence) {
			return invariant("SegmentSeal")
		}
	}
	return nil
}

func reporterIncarnation(inc record.UUID, h FrameHeader) error {
	if UUID(inc) != h.Incarnation {
		return invariant("reporter/header incarnation")
	}
	return nil
}

// checkAccept applies the v1 ACCEPT rules plus l.172-174: an ACCEPT for an
// EMERGENCY candidate, or with reporter = owner, is invalid.
func (d *tDecoder) checkAccept(p record.Accept) error {
	candidate := d.slot("Candidate").Record
	if (p.SlotKind == 2) != (p.Request != nil) || !ownerRef(candidate) {
		return invariant("Accept")
	}
	if candidate.Protection != ProtectionNormal {
		return errorf(ErrModeConfusion, "ACCEPT for an EMERGENCY candidate")
	}
	if a := d.slot("Authority").Authority; a.Tag != AuthorityNormalV1 || UUID(p.Reporter) == a.NormalV1.Owner ||
		!containsUUID(a.NormalV1.Members, UUID(p.Reporter)) {
		return errorf(ErrValue, "ACCEPT reporter must be a non-owner normal member")
	}
	return reporterIncarnation(p.ReporterIncarnation, d.ctx.header)
}

func (d *tDecoder) checkOpen(p record.SegmentOpen) error {
	h := d.ctx.header
	streamOK := p.StreamKind == 1 && p.Reporter == nil && p.ReporterIncarnation == nil ||
		p.StreamKind == 2 && p.Reporter != nil && p.ReporterIncarnation != nil
	prev := d.slot("PreviousSeal")
	if !streamOK || p.MaximumBytes < 412 || p.MaximumBytes < uint64(frameOverhead+len(d.r.b)+228) ||
		prev == nil && p.First != 1 || h.Sequence != p.First {
		return invariant("SegmentOpen")
	}
	if p.StreamKind == 2 && UUID(*p.ReporterIncarnation) != h.Incarnation {
		return invariant("reporter/header incarnation")
	}
	if prev == nil {
		return nil
	}
	ref := prev.Record
	// A previous seal selects the same version and stream (l.135-137).
	if ref.Encoding != EncodingV2 || ref.Frame.StreamKind != p.StreamKind || !next(ref.Frame.Position.Sequence, p.First) ||
		ref.Frame.Position.Volume != h.Volume || ref.Frame.Position.Generation != h.Generation ||
		ref.Frame.Position.Configuration != h.Configuration || ref.Frame.Position.Epoch != h.Epoch {
		return invariant("SegmentOpen predecessor stream")
	}
	if p.StreamKind == 2 && (ref.Frame.Reporter != UUID(*p.Reporter) || ref.Frame.ReporterIncarnation != UUID(*p.ReporterIncarnation)) {
		return invariant("SegmentOpen predecessor reporter")
	}
	return nil
}

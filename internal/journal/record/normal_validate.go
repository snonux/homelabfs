package record

import (
	"crypto/sha256"
	"math"
	"reflect"
)

func validateNormal(value any) error {
	if valid, ok := validateControl(value); ok {
		if !valid {
			return failure("normal control field/state invariant")
		}
		return nil
	}
	valid := true
	switch v := value.(type) {
	case NormalRef:
		valid = v.Creator.Node == v.Stream.Origin && knownNormalKind(v.Kind)
	case NormalAuthority:
		valid = validNormalAuthority(v)
	case SelectedRef:
		valid = v.Certificate.Kind == NormalSelectionKind && v.Certificate.Creator == v.Slot.Sequencer
	case NormalGrant:
		return validateNormalGrant(v)
	case OriginChoice:
		valid = grantKind(v.Grant.Kind) && (v.Choice == 1) == (v.Prepared != nil) && (v.Prepared == nil || v.Prepared.Kind == NormalAcceptanceKind)
	case MemoryAcceptance:
		valid = validMemoryAcceptance(v)
	case SlotSelection:
		valid = grantKind(v.Grant.Kind) && v.Choice.Kind == NormalChoiceKind && v.Acceptance.Kind == NormalAcceptanceKind && validPredecessor(v.Slot, v.Predecessor)
	case NormalResult:
		valid = grantKind(v.Grant.Kind)
	case SourceCoverage:
		valid = v.Stream == v.Last.Stream && v.Through == v.Last.Sequence
	case NormalFrontier:
		valid = validNormalFrontier(v)
	case ResultObservation:
		valid = grantKind(v.Grant.Kind) && (v.State == 3) == (v.Result != nil) && (v.Result == nil || v.Result.Kind == NormalResultKind)
	case OriginCloseReport:
		valid = validCloseReport(v)
	case ReportEquivalent:
		valid = v.Report == nil || v.Report.Kind == NormalCloseKind && v.Report.Creator.Node == v.Missing.Node
	case NormalRecovery:
		return validateNormalRecovery(v)
	case LifetimeReport:
		return validateLifetimeReport(v)
	case LifetimeSeal:
		return validateLifetimeSeal(v)
	case CategoryFloor:
		valid = validCategoryFloor(v)
	case SourceRelease:
		return validateSourceRelease(v)
	case ReplicaPolicy:
		return validateReplicaPolicy(v)
	case TransitionManifest:
		return validateTransitionManifest(v)
	case NormalLossRecovery:
		return validateLossRecovery(v)
	case PartnerKept:
		return validatePartnerKept(v)
	case SequencerJournals:
		return validateSequencerJournals(v)
	case SnapshotBarrier:
		return validateSnapshotBarrier(v)
	case SnapshotDecision:
		valid = v.End.Phase.Terminal()
	case SnapshotHoldAck:
		return validateSnapshotHoldAck(v)
	case SnapshotChild:
		valid = datasetName(v.Dataset)
	case BackupRelease:
		return validateBackupRelease(v)
	case PlacementTransition:
		return validatePlacementTransition(v)
	case PlacementReadiness:
		return validatePlacementReadiness(v)
	case NormalBarrier:
		valid = v.Origin.Cluster == v.Authority.Cluster && contains(v.Authority.Admitted, v.Origin.Origin) && validRecipient(v.Authority, v.Origin.Origin, v.Recipient)
	case OriginOpen:
		valid = v.Previous == nil || v.Previous.Kind == NormalSeal
	case OriginSeal:
		valid = v.First <= v.Last
	}
	if !valid {
		return failure("normal 3.0 identity/role/order invariant")
	}
	return nil
}

func validNormalAuthority(v NormalAuthority) bool {
	valid := v.Sequencer.Node != v.OwnerPartner.Node && contains(v.Admitted, v.Sequencer.Node) && contains(v.Admitted, v.OwnerPartner.Node)
	for _, volume := range v.Volumes {
		valid = valid && contains(volume.Replicas, v.Sequencer.Node) && contains(volume.Replicas, v.OwnerPartner.Node)
		for _, node := range volume.Replicas {
			valid = valid && contains(v.Admitted, node)
		}
	}
	return valid
}

func validMemoryAcceptance(v MemoryAcceptance) bool {
	valid := grantKind(v.Grant.Kind) && v.Recipient.Node != v.Origin.Origin
	if v.Phase == 1 {
		valid = valid && v.Target == v.Grant && v.DurableThrough == 0
	}
	if v.Phase == 2 {
		valid = valid && v.Target.Kind == NormalChoiceKind && v.Target.Stream == v.Origin && v.DurableThrough >= v.Target.Sequence
	}
	if v.Phase == 3 {
		valid = valid && v.Target.Kind == NormalResultKind && v.Target.Stream == v.Origin && v.DurableThrough >= v.Target.Sequence
	}
	return valid
}

func validNormalFrontier(v NormalFrontier) bool {
	valid := v.Durable <= v.Received && cutBefore(v.Visible, v.Selected) && cutBefore(v.Installed, v.Selected) && cutBefore(v.Checkpoint, v.Installed)
	for _, source := range v.Sources {
		valid = valid && source.Stream == v.Stream
	}
	return valid && refKinds(v.Acceptances, NormalAcceptanceKind)
}

func validCloseReport(v OriginCloseReport) bool {
	valid := (!v.Continuity || !v.LostRAM) && v.Reporter.Node == v.Origin.Node
	if v.State == 1 {
		valid = valid && !v.Continuity
	}
	if v.State == 2 {
		valid = valid && len(v.Unresolved)+len(v.Frontiers)+len(v.Retained)+len(v.Obligations) == 0
	}
	for _, f := range v.Frontiers {
		valid = valid && f.Stream.Origin == v.Origin.Node
	}
	return valid && grantKinds(v.Unresolved) && validCuts(v)
}

// validCuts: a disk that is whole but for these ends, said once, by the launch that read it. Each cut frame follows directly the
// last one that the report has of its journal, and one that it does not name had none. A launch without a frame has no
// frontiers, so there the other records of the report have to say it (survey.Set).
func validCuts(v OriginCloseReport) bool {
	if len(v.Cuts) == 0 {
		return true
	}
	valid := v.State != 1 && v.Origin == v.Reporter
	for i, c := range v.Cuts {
		valid = valid && (i == 0 || c.Stream != v.Cuts[i-1].Stream) // they are sorted, and a journal has one end
		through := uint64(0)
		for _, f := range v.Frontiers {
			if f.Stream == c.Stream {
				through = f.Durable
			}
		}
		valid = valid && c.Stream.Origin == v.Origin.Node && (v.State == 2 || c.Sequence == through+1)
	}
	return valid
}

func validateNormalGrant(v NormalGrant) error {
	a, o := v.Authority, v.Origin
	b, err := marshal(a)
	if err != nil {
		return err
	}
	valid := v.Slot.Authority == sha256.Sum256(b) && v.Slot.Sequencer == a.Sequencer && validPredecessor(v.Slot, v.Predecessor)
	valid = valid && o.Cluster == a.Cluster && contains(a.Admitted, o.Origin) && v.OriginLaunch.Node == o.Origin && validRecipient(a, o.Origin, v.Recipient)
	found := false
	for _, volume := range a.Volumes {
		if volume.Volume == o.Volume {
			found = volume.Generation == o.Generation && volume.Configuration == o.Configuration && volume.Epoch == o.Epoch
		}
	}
	valid = valid && found
	// This foundation represents ordinary single-home work. Public transaction
	// documents and foreign-home object graphs need the later typed 2PC contract.
	if v.Document.Class != 2 || !normalLocalObjects(reflect.ValueOf(v.Mutation), o.Volume) {
		return &Error{Unsupported, "normal3 transaction/foreign-home grant"}
	}
	valid = valid && v.Document.Internal.NamespaceVolume == o.Volume
	valid = valid && len(v.Mutation.Dependencies) == 0 && v.NoEffectResult.Code != 0 && v.NoEffectResult.AcceptedBytes == 0
	for _, authorization := range v.Mutation.Authorizations {
		valid = valid && equalEncoding(authorization.Credentials, v.Credentials)
	}
	if v.Document.Class == 2 {
		valid = valid && equalEncoding(v.Document.Internal.Intent, v.Mutation.Intent)
	}
	// Reuse v1's exact per-home metadata/redo agreement, without relaxing any v1
	// stream role or creating a legacy owner commit.
	if err := validateRecord(Record{Header: Header{Volume: o.Volume}, Payload: v.Mutation}); err != nil {
		return err
	}
	if !valid {
		return failure("normal grant authority/origin/intent binding")
	}
	return nil
}

func normalLocalObjects(value reflect.Value, volume UUID) bool {
	if value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer {
		return value.IsNil() || normalLocalObjects(value.Elem(), volume)
	}
	if value.Type() == reflect.TypeFor[ObjectID]() {
		return value.Interface().(ObjectID).Home == volume
	}
	switch value.Kind() {
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			if !normalLocalObjects(value.Field(i), volume) {
				return false
			}
		}
	case reflect.Slice:
		if value.Type().Elem().Kind() != reflect.Uint8 {
			for i := 0; i < value.Len(); i++ {
				if !normalLocalObjects(value.Index(i), volume) {
					return false
				}
			}
		}
	}
	return true
}

func validRecipient(a NormalAuthority, origin UUID, recipient Launch) bool {
	if origin == a.Sequencer.Node {
		return recipient == a.OwnerPartner
	}
	return recipient == a.Sequencer && recipient.Node != origin
}

func validPredecessor(slot OrderedSlot, previous *SelectedRef) bool {
	if slot.Serial == 1 {
		return previous == nil
	}
	return previous != nil && previous.Slot.Authority == slot.Authority && previous.Slot.Sequencer == slot.Sequencer && previous.Slot.Serial < math.MaxUint64 && previous.Slot.Serial+1 == slot.Serial
}

func cutBefore(left, right *SelectedRef) bool {
	if left == nil {
		return true
	}
	if right == nil {
		return false
	}
	return left.Slot.Authority == right.Slot.Authority && left.Slot.Sequencer == right.Slot.Sequencer && left.Slot.Serial <= right.Slot.Serial && (left.Slot.Serial != right.Slot.Serial || *left == *right)
}

func validateNormalRecovery(v NormalRecovery) error {
	// Graph refs must be present, exact and acyclic. Recovery byte verification
	// and source coverage validation remain explicit additional gates.
	for _, r := range v.Reports {
		if len(r.Cuts) > 0 { // here they would be lost without a word
			return failure("NormalRecovery.Reports: a report with cut ends")
		}
	}
	nodes := make(map[NormalRef]RecoveryNode, len(v.Graph))
	for _, n := range v.Graph {
		nodes[n.Frame] = n
	}
	state := make(map[NormalRef]uint8, len(nodes))
	var visit func(NormalRef) bool
	visit = func(ref NormalRef) bool {
		node, ok := nodes[ref]
		if !ok || state[ref] == 1 {
			return false
		}
		if state[ref] == 2 {
			return true
		}
		state[ref] = 1
		for _, dependency := range node.Dependencies {
			if !visit(dependency) {
				return false
			}
		}
		state[ref] = 2
		return true
	}
	for ref := range nodes {
		if !visit(ref) {
			return failure("normal recovery incomplete/cyclic graph")
		}
	}
	for _, ref := range normalDependencies(v) {
		if !visit(ref) {
			return failure("normal recovery missing typed source/report dependency")
		}
	}
	if v.Selected != nil && !visit(v.Selected.Certificate) {
		return failure("normal recovery missing selected certificate")
	}
	for _, source := range v.Sources {
		if !visit(source.Last) {
			return failure("normal recovery missing source endpoint")
		}
	}
	for _, ref := range v.Unresolved {
		if !grantKind(ref.Kind) || !visit(ref) {
			return failure("normal recovery missing unresolved grant")
		}
	}
	for _, result := range v.Results {
		if !visit(result.Grant) || result.Result != nil && !visit(*result.Result) {
			return failure("normal recovery missing result graph")
		}
	}
	return nil
}

// runtimeCapability is the exact negotiated HFSNCAP with normal records and
// normal control (features 3); transactionCapability adds the transaction
// kinds (features 7), orderCapability those of the one order (features 15).
// frontendCapability adds only the M1 frontend (features 67) to the base, orderFrontendCapability to the one order (79).
// SessionManifest binds the one its session negotiated.
var (
	runtimeCapability       = [24]byte{'H', 'F', 'S', 'N', 'C', 'A', 'P', 0, 0, 3, 0, 3, 0, 3, 0, 3, 23: 3}
	transactionCapability   = [24]byte{'H', 'F', 'S', 'N', 'C', 'A', 'P', 0, 0, 3, 0, 3, 0, 3, 0, 3, 23: 7}
	orderCapability         = [24]byte{'H', 'F', 'S', 'N', 'C', 'A', 'P', 0, 0, 3, 0, 3, 0, 3, 0, 3, 23: 15}
	frontendCapability      = [24]byte{'H', 'F', 'S', 'N', 'C', 'A', 'P', 0, 0, 3, 0, 3, 0, 3, 0, 3, 23: 67}
	orderFrontendCapability = [24]byte{'H', 'F', 'S', 'N', 'C', 'A', 'P', 0, 0, 3, 0, 3, 0, 3, 0, 3, 23: 79}
)

// validateControl reports whether value is a control body type and, if so,
// whether its context-free field rules hold. Unused fields are zero/absent.
func validateControl(value any) (valid, ok bool) {
	switch v := value.(type) {
	case ControlHeader:
		return v.Sender.Node != v.Receiver.Node, true
	case SessionManifest:
		valid = (v.Capability == runtimeCapability || v.Capability == transactionCapability || v.Capability == orderCapability || v.Capability == frontendCapability || v.Capability == orderFrontendCapability) && cutBefore(v.Visible, v.Selected)
		return valid && grantKinds(v.Unresolved) && refKinds(v.Retained, NormalAcceptanceKind), true
	case SessionReady:
		return v.Local != v.Peer, true
	case RequestReply:
		return validRequestReply(v), true
	case CancelReply:
		return (v.State == 2) == (v.Grant != nil) && (v.Grant == nil || v.Grant.Kind == NormalGrantKind), true
	case Durable:
		// Last.Creator.Node == Stream.Origin restates the NormalRef rule here.
		return v.Last.Stream == v.Stream && v.Last.Sequence == v.Through && v.Last.Creator.Node == v.Stream.Origin, true
	case Published:
		return v.Grant.Kind == NormalGrantKind && v.Result.Kind == NormalResultKind && cutBefore(&v.Selected, &v.Visible), true
	case ReadRequest:
		return validReadRequest(v), true
	case ReadReply:
		return v.Code == 0 || v.Object == nil && v.Attr == nil && len(v.Entries) == 0 && len(v.Data) == 0 && !v.EOF, true
	case SnapshotAsk:
		return validSnapshotAsk(v), true
	case SnapshotAnswer:
		return validSnapshotAnswer(v), true
	case FormationVote:
		return v.Formation.Valid() && v.Manifest != Hash{}, true
	case StageRequest:
		return validStageRequest(v), true
	case StageChunk:
		return validStageChunk(v), true
	}
	return validateTransactionControl(value)
}

// grantKinds reports whether every ref names a kind 3 or kind 40-53 grant:
// the Unresolved sets of recovery, close reports and session manifests.
func grantKinds(refs []NormalRef) bool {
	for _, ref := range refs {
		if !grantKind(ref.Kind) {
			return false
		}
	}
	return true
}

func refKinds(refs []NormalRef, kind uint16) bool {
	for _, ref := range refs {
		if ref.Kind != kind {
			return false
		}
	}
	return true
}

// validRequestReply: Code only for DENIED (and required there); Grant and
// Observation exactly for BOUND; Result only for a BOUND terminal observation.
func validRequestReply(v RequestReply) bool {
	bound := v.State == 3
	valid := (v.Code != 0) == (v.State == 2) && (v.Grant != nil) == bound && (v.Observation != nil) == bound
	if bound {
		valid = valid && v.Grant.Kind == NormalGrantKind && v.Observation.Grant == *v.Grant
	}
	return valid && (v.Result == nil || bound && v.Observation.State == 3)
}

// validReadRequest: LOOKUP uses Name, READDIR Cookie, READ Offset and a
// nonzero Length, ACCESS Mask; GETATTR and READLINK use none of them.
func validReadRequest(v ReadRequest) bool {
	name, offset, length, cookie, mask := v.Name != nil, v.Offset != 0, v.Length != 0, v.Cookie != 0, v.Mask != 0
	switch v.Kind {
	case 1:
		return name && !offset && !length && !cookie && !mask
	case 3:
		return !name && !offset && !length && !mask
	case 4:
		return !name && length && !cookie && !mask
	case 5:
		return !name && !offset && !length && !cookie
	}
	return !name && !offset && !length && !cookie && !mask
}

// CheckSessionReady verifies that ready names the exact local and peer
// manifest frames, that they belong to the same session in opposite
// directions, that the sender misses nothing and that the peer offered at
// least one complete grant cycle of credit. It does not install READY.
func CheckSessionReady(ready NormalControl, local, peer []byte) error {
	r, ok := ready.Payload.(SessionReady)
	if !ok || r.Local != sha256.Sum256(local) || r.Peer != sha256.Sum256(peer) {
		return failure("session ready manifest hashes")
	}
	l, err := DecodeControl(local)
	if err != nil {
		return err
	}
	p, err := DecodeControl(peer)
	if err != nil {
		return err
	}
	lm, lok := l.Payload.(SessionManifest)
	pm, pok := p.Payload.(SessionManifest)
	if !lok || !pok || l.Header != ready.Header || !reversedHeaders(l.Header, p.Header) {
		return failure("session ready manifest binding")
	}
	if len(lm.Missing) != 0 || pm.CreditMessages < 1 || pm.CreditOperations < 1 || pm.CreditBytes < MaxFrame {
		return failure("session ready missing dependencies or credit")
	}
	return nil
}

func reversedHeaders(a, b ControlHeader) bool {
	return a.Authority == b.Authority && a.Closure == b.Closure && a.Session == b.Session && a.Sender == b.Receiver && a.Receiver == b.Sender
}

// CheckReadReply verifies a reply against the exact request it answers: the
// read ID, reversed session headers, a cut no older than AtLeast, and the
// per-kind reply fields. It does not prove the cut was ever visible at A.
func CheckReadReply(request, reply NormalControl) error {
	q, qok := request.Payload.(ReadRequest)
	p, pok := reply.Payload.(ReadReply)
	if !qok || !pok || q.Read != p.Read || !reversedHeaders(request.Header, reply.Header) || !cutBefore(q.AtLeast, &p.Cut) {
		return failure("read reply binding")
	}
	if p.Code != 0 {
		return nil
	}
	object, attr, entries, data := p.Object != nil, p.Attr != nil, len(p.Entries) != 0, len(p.Data) != 0
	valid := false
	switch q.Kind {
	case 1:
		valid = object && attr && !entries && !data && !p.EOF
	case 2:
		valid = !object && attr && !entries && !data && !p.EOF
	case 3:
		if q.Cookie&DirectoryPageFlag != 0 {
			valid = !object && attr && validDirectoryPage(q.Cookie, p)
		} else {
			valid = !object && !attr && !data && (!entries || p.Entries[0].Cookie > q.Cookie)
		}
	case 4:
		valid = !object && !attr && !entries && len(p.Data) <= int(q.Length)
	case 5:
		valid = !object && !attr && !entries && !data && !p.EOF
	case 6:
		valid = !object && !attr && !entries && data && !p.EOF
	}
	if !valid {
		return failure("read reply fields for request kind")
	}
	return nil
}

// A page carries A's serving UUID followed by one kind byte per entry.
// The cookies must name consecutive positions, including across pages.
func validDirectoryPage(cookie uint64, p ReadReply) bool {
	if len(p.Entries) > 1024 || len(p.Data) != len(UUID{})+len(p.Entries) || !p.EOF && len(p.Entries) == 0 {
		return false
	}
	if !UUID(p.Data).Valid() {
		return false
	}
	for i, entry := range p.Entries {
		kind := p.Data[len(UUID{})+i]
		if kind < 1 || kind > 3 || cookie == math.MaxUint64 || entry.Cookie != cookie+1 {
			return false
		}
		cookie = entry.Cookie
	}
	return true
}

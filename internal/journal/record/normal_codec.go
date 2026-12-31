package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/workstats"
)

const normalHeaderBytes = 172

type normalHeader struct {
	Stream    OriginStream
	Sequence  uint64 `wire:"min=1"`
	Operation UUID
	Creator   Launch
	Observed  Time
}

// EncodeNormal returns complete, owned, canonical normal creator bytes: 3.0,
// 3.1 for the lifetime and transition kinds, 3.2 for the RC05
// release/policy kinds and the RC04 loss recovery kind 19, 3.3 for the
// EM20 placement kinds 28/29 and the SN21 transaction kinds 40-53, or 3.4 for
// the snapshot kinds 24-26, 3.6 for a lifetime report with a floor, or 3.7 for a
// close report with cut ends.
// It neither negotiates a capability nor establishes authority or commitment.
func EncodeNormal(r NormalRecord) ([]byte, error) {
	kind := normalKind(r.Payload)
	if kind == 0 {
		return nil, &Error{Unsupported, "normal payload type"}
	}
	if _, err := normalRecordContext(r); err != nil {
		return nil, err
	}
	header, err := marshal(normalHeader{r.Stream, r.Sequence, r.Operation, r.Creator, r.Observed})
	if err != nil {
		return nil, err
	}
	payload, err := marshal(r.Payload)
	if err != nil {
		return nil, err
	}
	body := append(header, payload...)
	if p, ok := r.Payload.(LifetimeReport); ok && p.Floor != nil {
		floor, err := marshal(*p.Floor)
		if err != nil {
			return nil, err
		}
		return envelope("HFSNREC\x00", kind, normalFloorMinor, append(body, floor...))
	}
	if p, ok := r.Payload.(OriginCloseReport); ok && len(p.Cuts) > 0 {
		cuts, err := marshal(closeCuts{p.Cuts})
		if err != nil {
			return nil, err
		}
		return envelope("HFSNREC\x00", kind, normalCutsMinor, append(body, cuts...))
	}
	return normalEnvelope("HFSNREC\x00", kind, body)
}

// DecodeNormal validates one exact normal 3.0 to 3.4, 3.6 or 3.7 frame and owns decoded slices.
// It rejects both legacy 1.0 and emergency 2.0 rather than reinterpreting them.
func DecodeNormal(data []byte) (NormalRecord, error) {
	r, _, err := decodeNormal(data)
	return r, err
}

// decodeNormal gives beside the record the grant that an OriginFragment encloses, which has to be decoded to check it.
func decodeNormal(data []byte) (r NormalRecord, grant *NormalRecord, err error) {
	workstats.FrameDecoded()
	kind, body, err := normalBody(data, "HFSNREC\x00")
	if err != nil {
		return r, nil, err
	}
	p := normalPayload(kind)
	if p == nil {
		return r, nil, &Error{Unsupported, "normal record kind"}
	}
	if len(body) < normalHeaderBytes {
		return r, nil, failure("normal creator header size")
	}
	var h normalHeader
	if err := unmarshal(body[:normalHeaderBytes], &h, false); err != nil {
		return r, nil, err
	}
	var payload any
	switch binary.BigEndian.Uint16(data[10:]) {
	case normalFloorMinor:
		payload, err = decodeFloored(body[normalHeaderBytes:])
	case normalCutsMinor:
		payload, err = decodeWithCuts(body[normalHeaderBytes:])
	default:
		v := reflect.New(reflect.TypeOf(p))
		err = unmarshal(body[normalHeaderBytes:], v.Interface(), false)
		payload = v.Elem().Interface()
	}
	if err != nil {
		return r, nil, err
	}
	r = NormalRecord{h.Stream, h.Sequence, h.Operation, h.Creator, h.Observed, payload}
	if grant, err = normalRecordContext(r); err != nil {
		return NormalRecord{}, nil, err
	}
	return r, grant, nil
}

// EncodeNormalAuthority serializes installed authority as a distinct 3.0 object.
// The slot authority hash is SHA-256 of its canonical payload, not this envelope.
func EncodeNormalAuthority(a NormalAuthority) ([]byte, error) {
	b, err := marshal(a)
	if err != nil {
		return nil, err
	}
	return normalEnvelope("HFSNOBJ\x00", 1, b)
}

// DecodeNormalAuthority rejects unsupported object/version tags before use.
func DecodeNormalAuthority(data []byte) (NormalAuthority, error) {
	var a NormalAuthority
	kind, body, err := normalBody(data, "HFSNOBJ\x00")
	if err != nil {
		return a, err
	}
	if kind != 1 {
		return a, &Error{Unsupported, "normal object kind"}
	}
	err = unmarshal(body, &a, false)
	return a, err
}

// NormalAuthorityHash returns the exact canonical authority payload identity.
func NormalAuthorityHash(a NormalAuthority) (Hash, error) {
	b, err := marshal(a)
	if err != nil {
		return Hash{}, err
	}
	return sha256.Sum256(b), nil
}

// InheritsFences reports whether next has every fence of old's lineage. A successor inherits
// them all (docs/spec/Transactions/03-sn20-schemas-sn23-phases.md, "A node's disk is gone
// behind a copy"): with one missing, recovery cannot see that a fenced node came back.
func InheritsFences(next, old NormalAuthority) bool {
	for _, fence := range old.FenceLineage {
		if !slices.Contains(next.FenceLineage, fence) {
			return false
		}
	}
	return true
}

// NormalReference derives identity exclusively from verified creator bytes.
func NormalReference(data []byte) (NormalRef, error) {
	r, err := DecodeNormal(data)
	if err != nil {
		return NormalRef{}, err
	}
	return refOf(r, data), nil
}

// NamedFrame is a whole frame, decoded once, with its reference. Grant is what an OriginFragment encloses, nil in any other one.
type NamedFrame struct {
	NormalRecord
	Ref   NormalRef
	Grant *NamedFrame
}

// DecodeNamed is DecodeNormal and NormalReference together, of the frame and of the grant in it, for a reader that needs both.
func DecodeNamed(data []byte) (out NamedFrame, err error) {
	r, grant, err := decodeNormal(data)
	if err != nil {
		return out, err
	}
	out = NamedFrame{NormalRecord: r, Ref: refOf(r, data)}
	if grant != nil {
		raw := r.Payload.(OriginFragment).GrantBytes
		out.Grant = &NamedFrame{NormalRecord: *grant, Ref: refOf(*grant, raw)}
	}
	return out, nil
}

func refOf(r NormalRecord, data []byte) NormalRef {
	return NormalRef{r.Stream, r.Sequence, r.Creator, normalKind(r.Payload), sha256.Sum256(data)}
}

// PlaceOf is NormalReference without the hash and without a look at the payload: the envelope with its checksum, and the header.
// It is only for bytes that this process decoded already since it read them, as those of a journal that a report is made of.
func PlaceOf(data []byte) (out NormalPlace, err error) {
	kind, body, err := normalBody(data, "HFSNREC\x00")
	if err != nil {
		return out, err
	}
	if normalPayload(kind) == nil {
		return out, &Error{Unsupported, "normal record kind"}
	}
	if len(body) < normalHeaderBytes {
		return out, failure("normal creator header size")
	}
	var h normalHeader
	if err := unmarshal(body[:normalHeaderBytes], &h, false); err != nil {
		return out, err
	}
	return NormalPlace{h.Stream, h.Sequence, h.Creator, kind}, nil
}

// NormalPlace is a NormalRef as far as the header says it. It is a type of its own, so that nobody takes it for a name of bytes.
type NormalPlace struct {
	Stream   OriginStream
	Sequence uint64
	Creator  Launch
	Kind     uint16
}

// Ref names the bytes that the place was taken from.
func (p NormalPlace) Ref(data []byte) NormalRef {
	return NormalRef{p.Stream, p.Sequence, p.Creator, p.Kind, sha256.Sum256(data)}
}

// VerifyNormalGraph checks actual complete bytes against every exact graph ref.
// It proves byte presence, not storage sync, authenticated assertions or retention.
// A graph holding a LifetimeSeal needs VerifyNormalGraphAuthorities.
func VerifyNormalGraph(recovery NormalRecovery, frames map[NormalRef][]byte) error {
	return verifyNormalGraph(recovery, frames, nil, nil)
}

func verifyNormalGraph(recovery NormalRecovery, frames map[NormalRef][]byte, installed map[Hash]NormalAuthority, base GraphBase) error {
	if _, err := marshal(recovery); err != nil {
		return err
	}
	if txnGraph(recovery) {
		return &Error{Unsupported, "normal graph holds transaction kinds; use VerifyTxnGraph"}
	}
	decoded, err := decodeNormalGraph(recovery, frames, base)
	if err != nil {
		return err
	}
	return verifyDecodedGraph(recovery, decoded, installed, base)
}

// decodeNormalGraph decodes every graph node from its exact creator bytes and
// requires each typed dependency to be declared.
func decodeNormalGraph(recovery NormalRecovery, frames map[NormalRef][]byte, base GraphBase) (map[NormalRef]NormalRecord, error) {
	decoded := make(map[NormalRef]NormalRecord, len(recovery.Graph))
	for _, node := range recovery.Graph {
		data, ok := frames[node.Frame]
		if !ok {
			return nil, failure("normal graph missing creator bytes")
		}
		ref, err := NormalReference(data)
		if err != nil {
			return nil, err
		}
		if ref != node.Frame {
			return nil, failure("normal graph creator bytes differ")
		}
		r, err := DecodeNormal(data)
		if err != nil {
			return nil, err
		}
		decoded[ref] = r
		for _, required := range normalDependencies(r.Payload) {
			found := false
			for _, dependency := range node.Dependencies {
				found = found || dependency == required
			}
			if _, held := frames[required]; !found && (held || !base.below(required)) {
				return nil, failure("normal graph omitted typed dependency")
			}
		}
	}
	return decoded, nil
}

// verifyDecodedGraph applies the shared typed-reference, link and uniqueness
// rules and the lifetime seals.
func verifyDecodedGraph(recovery NormalRecovery, decoded map[NormalRef]NormalRecord, installed map[Hash]NormalAuthority, base GraphBase) error {
	return verifyDecodedGraphBehind(recovery, decoded, installed, nil, base)
}

// verifyDecodedGraphBehind is verifyDecodedGraph for frames that lie behind a start. The start
// answers for what is below it; a base only leaves it out.
func verifyDecodedGraphBehind(recovery NormalRecovery, decoded map[NormalRef]NormalRecord, installed map[Hash]NormalAuthority, from *txnBelow, base GraphBase) error {
	if err := verifyNormalTypedReferences(recovery, decoded, from, nil); err != nil {
		return err
	}
	for ref, r := range decoded {
		if err := verifyNormalTypedReferences(r.Payload, decoded, from, base); err != nil {
			return err
		}
		if err := verifyNormalLinks(ref, r, decoded); err != nil {
			return err
		}
	}
	if err := verifyNormalUniqueness(decoded); err != nil {
		return err
	}
	return verifyLifetimeSeals(decoded, installed, base)
}

func normalEnvelope(magic string, kind uint16, body []byte) ([]byte, error) {
	return envelope(magic, kind, normalMinor(magic, kind), body)
}

func envelope(magic string, kind, minor uint16, body []byte) ([]byte, error) {
	if len(body) > MaxFrame-28 {
		return nil, failure("normal frame size")
	}
	b := make([]byte, 24, 28+len(body))
	copy(b, magic)
	binary.BigEndian.PutUint16(b[8:], NormalMajor)
	binary.BigEndian.PutUint16(b[10:], minor)
	binary.BigEndian.PutUint16(b[12:], kind)
	binary.BigEndian.PutUint32(b[16:], uint32(28+len(body)))
	binary.BigEndian.PutUint32(b[20:], uint32(len(body)))
	b = append(b, body...)
	return binary.BigEndian.AppendUint32(b, crc32.Checksum(b, crc32.MakeTable(crc32.Castagnoli))), nil
}

func normalBody(data []byte, magic string) (uint16, []byte, error) {
	if len(data) < 24 {
		return 0, nil, &Error{Torn, "normal incomplete envelope"}
	}
	if !bytes.Equal(data[:8], []byte(magic)) {
		return 0, nil, failure("normal magic")
	}
	if binary.BigEndian.Uint16(data[8:]) != NormalMajor || !knownMinor(magic, binary.BigEndian.Uint16(data[12:]), binary.BigEndian.Uint16(data[10:])) {
		return 0, nil, &Error{Unsupported, "normal version"}
	}
	if binary.BigEndian.Uint16(data[14:]) != 0 {
		return 0, nil, failure("normal reserved bits")
	}
	n, size := uint64(binary.BigEndian.Uint32(data[16:])), uint64(binary.BigEndian.Uint32(data[20:]))
	if n < 28 || n > MaxFrame || n != size+28 {
		return 0, nil, failure("normal bounded length")
	}
	if n > uint64(len(data)) {
		return 0, nil, &Error{Torn, "normal incomplete bounded frame"}
	}
	if n != uint64(len(data)) {
		return 0, nil, failure("normal trailing bytes")
	}
	if crc32.Checksum(data[:len(data)-4], crc32.MakeTable(crc32.Castagnoli)) != binary.BigEndian.Uint32(data[len(data)-4:]) {
		return 0, nil, failure("normal CRC32C")
	}
	return binary.BigEndian.Uint16(data[12:]), data[24 : len(data)-4], nil
}

func normalPayload(kind uint16) any {
	switch kind {
	case NormalOpen:
		return OriginOpen{}
	case NormalSeal:
		return OriginSeal{}
	case NormalGrantKind:
		return NormalGrant{}
	case NormalChoiceKind:
		return OriginChoice{}
	case NormalAcceptanceKind:
		return MemoryAcceptance{}
	case NormalSelectionKind:
		return SlotSelection{}
	case NormalResultKind:
		return NormalResult{}
	case NormalBarrierKind:
		return NormalBarrier{}
	case NormalFrontierKind:
		return NormalFrontier{}
	case NormalRecoveryKind:
		return NormalRecovery{}
	case NormalFragmentKind:
		return OriginFragment{}
	case NormalCloseKind:
		return OriginCloseReport{}
	case NormalPromiseKind:
		return TransitionPromise{}
	case NormalLifetimeReportKind:
		return LifetimeReport{}
	case NormalLifetimeSealKind:
		return LifetimeSeal{}
	case NormalLossRecoveryKind:
		return NormalLossRecovery{}
	case NormalSourceReleaseKind:
		return SourceRelease{}
	case NormalReplicaPolicyKind:
		return ReplicaPolicy{}
	case NormalForwardedReportKind:
		return ForwardedReport{}
	case NormalTransitionManifestKind:
		return TransitionManifest{}
	case NormalSnapshotBarrierKind:
		return SnapshotBarrier{}
	case NormalSnapshotHoldAckKind:
		return SnapshotHoldAck{}
	case NormalBackupReleaseKind:
		return BackupRelease{}
	case NormalPlacementTransitionKind:
		return PlacementTransition{}
	case NormalPlacementReadinessKind:
		return PlacementReadiness{}
	case NormalPartnerKeptKind:
		return PartnerKept{}
	case NormalSequencerJournalsKind:
		return SequencerJournals{}
	}
	return txnPayload(kind)
}

func normalKind(payload any) uint16 {
	for _, kind := range normalKinds() {
		if reflect.TypeOf(payload) == reflect.TypeOf(normalPayload(kind)) {
			return kind
		}
	}
	return 0
}

// normalRecordContext holds the payload against the header. It gives the grant that a fragment encloses, as it decodes that.
func normalRecordContext(r NormalRecord) (grant *NormalRecord, err error) {
	if r.Creator.Node != r.Stream.Origin {
		return nil, failure("normal creator is not stream origin")
	}
	if p, ok := r.Payload.(OriginFragment); ok {
		return originFragmentContext(r, p)
	}
	return nil, payloadContext(r)
}

func payloadContext(r NormalRecord) error {
	switch p := r.Payload.(type) {
	case NormalGrant:
		if r.Creator != p.Authority.Sequencer || r.Operation != p.Operation || !sameOriginHistory(r.Stream, p.Origin) {
			return failure("grant creator/operation differs from issuer")
		}
	case OriginChoice:
		if p.Prepared != nil && p.Prepared.Creator.Node == r.Creator.Node {
			return failure("self prepared acceptance")
		}
	case MemoryAcceptance:
		if r.Creator != p.Recipient {
			return failure("acceptance creator differs from recipient")
		}
	case SlotSelection:
		if r.Creator != p.Slot.Sequencer {
			return failure("selection creator differs from sequencer")
		}
	case OriginCloseReport:
		if r.Creator != p.Reporter {
			return failure("normal close report issuer binding")
		}
	case LifetimeReport, LifetimeSeal:
		return lifetimeContext(r)
	case SourceRelease, ReplicaPolicy:
		return retentionContext(r)
	case ForwardedReport, TransitionManifest:
		return transitionContext(r)
	case PartnerKept:
		return partnerKeptContext(r, p)
	case SequencerJournals:
		return sequencerJournalsContext(r, p)
	case PlacementTransition, PlacementReadiness:
		return placementContext(r)
	case SnapshotBarrier, SnapshotHoldAck, BackupRelease:
		return snapshotContext(r)
	case NormalLossRecovery:
		return lossContext(r, p)
	case txnPhase:
		return txnContext(r, p)
	case OriginOpen, OriginSeal:
		return segmentContext(r)
	}
	return nil
}

// segmentContext binds OPEN and SEAL to their position in the stream.
func segmentContext(r NormalRecord) error {
	switch p := r.Payload.(type) {
	case OriginOpen:
		if p.Previous == nil && r.Sequence != 1 {
			return failure("normal initial OPEN sequence")
		}
		if p.Previous != nil && (p.Previous.Stream != r.Stream || p.Previous.Sequence == ^uint64(0) || p.Previous.Sequence+1 != r.Sequence) {
			return failure("normal OPEN predecessor")
		}
	case OriginSeal:
		if p.Last == ^uint64(0) || p.Last+1 != r.Sequence {
			return failure("normal SEAL sequence")
		}
	}
	return nil
}

// originFragmentContext binds a fragment to the exact grant frame it encloses. A later
// launch of the node may enclose an ordinary grant too (Takeover part 2, stage-then-DECLINE).
// That alone gives it no right: who acts on such a fragment needs A's seal, from the graph
// (verifyFragmentOrigin) or as an Adoption.
func originFragmentContext(r NormalRecord, p OriginFragment) (*NormalRecord, error) {
	// Inspect the closed kind before recursive decoding. A fragment cannot
	// contain a fragment, even temporarily while validating hostile bytes. It
	// encloses a kind 3 grant or a kind 40-53 phase grant.
	if len(p.GrantBytes) < 24 || !bytes.Equal(p.GrantBytes[:8], []byte("HFSNREC\x00")) || !grantKind(binary.BigEndian.Uint16(p.GrantBytes[12:])) {
		return nil, failure("origin fragment requires a grant frame")
	}
	grant, err := DecodeNormal(p.GrantBytes)
	if err != nil {
		return nil, err
	}
	g, ok := grantOf(grant)
	_, ordinary := grant.Payload.(NormalGrant)
	if !ok || r.Stream != g.Origin || r.Creator != g.OriginLaunch && (!ordinary || r.Creator.Node != g.OriginLaunch.Node) || r.Operation != g.Operation {
		return nil, failure("origin fragment grant/creator binding")
	}
	return &grant, nil
}

const controlHeaderBytes = 128

// EncodeControl returns one canonical transport-only HFSNCTL 3.0 body. It
// checks representation only: no session, authority or READY state is proven.
func EncodeControl(c NormalControl) ([]byte, error) {
	kind := controlKind(c.Payload)
	if kind == 0 {
		return nil, &Error{Unsupported, "normal control payload type"}
	}
	header, err := marshal(c.Header)
	if err != nil {
		return nil, err
	}
	payload, opaque := c.Payload.(PlacementSummary)
	if opaque && (len(payload) == 0 || len(payload) > MaxPlacementSummary) {
		return nil, failure("placement summary size")
	}
	if !opaque {
		if payload, err = marshal(c.Payload); err != nil {
			return nil, err
		}
	}
	if limit, what := controlLimit(kind); limit > 0 && len(payload) > limit {
		return nil, failure(what)
	}
	if err := checkStepSize(kind, len(payload)); err != nil {
		return nil, err
	}
	if err := controlContext(c); err != nil {
		return nil, err
	}
	return normalEnvelope("HFSNCTL\x00", kind, append(header, payload...))
}

// DecodeControl validates one exact HFSNCTL 3.0 body and owns decoded slices.
// It rejects HFSNREC creator records, and DecodeNormal rejects control bodies.
func DecodeControl(data []byte) (NormalControl, error) {
	var c NormalControl
	kind, body, err := normalBody(data, "HFSNCTL\x00")
	if err != nil {
		return c, err
	}
	p := controlPayload(kind)
	if p == nil {
		return c, &Error{Unsupported, "normal control kind"}
	}
	if len(body) < controlHeaderBytes {
		return c, failure("normal control header size")
	}
	if limit, what := controlLimit(kind); limit > 0 && len(body)-controlHeaderBytes > limit {
		return c, failure(what) // before any field is allocated
	}
	if err := checkStepSize(kind, len(body)-controlHeaderBytes); err != nil {
		return c, err // likewise
	}
	if err := unmarshal(body[:controlHeaderBytes], &c.Header, false); err != nil {
		return NormalControl{}, err
	}
	if _, opaque := p.(PlacementSummary); opaque {
		if n := len(body) - controlHeaderBytes; n == 0 || n > MaxPlacementSummary {
			return NormalControl{}, failure("placement summary size")
		}
		c.Payload = PlacementSummary(bytes.Clone(body[controlHeaderBytes:]))
		return c, nil
	}
	v := reflect.New(reflect.TypeOf(p))
	if err := unmarshal(body[controlHeaderBytes:], v.Interface(), false); err != nil {
		return NormalControl{}, err
	}
	c.Payload = v.Elem().Interface()
	if err := controlContext(c); err != nil {
		return NormalControl{}, err
	}
	return c, nil
}

func controlPayload(kind uint16) any {
	switch kind {
	case ControlManifestKind:
		return SessionManifest{}
	case ControlReadyKind:
		return SessionReady{}
	case ControlRequestKind:
		return Request{}
	case ControlRequestReplyKind:
		return RequestReply{}
	case ControlCancelKind:
		return Cancel{}
	case ControlCancelReplyKind:
		return CancelReply{}
	case ControlDurableKind:
		return Durable{}
	case ControlPublishedKind:
		return Published{}
	case ControlReadRequestKind:
		return ReadRequest{}
	case ControlReadReplyKind:
		return ReadReply{}
	case ControlSnapshotAskKind:
		return SnapshotAsk{}
	case ControlSnapshotAnswerKind:
		return SnapshotAnswer{}
	case ControlEarlierCheckedKind:
		return EarlierDataChecked{}
	case ControlBarrierRequestKind:
		return BarrierRequest{}
	case ControlBarrierCutKind:
		return BarrierCut{}
	case ControlBarrierDoneKind:
		return BarrierDone{}
	case ControlStageRequestKind:
		return StageRequest{}
	case ControlStageChunkKind:
		return StageChunk{}
	case ControlFormationVoteKind:
		return FormationVote{}
	case ControlPlacementSummaryKind:
		return PlacementSummary(nil)
	case ControlPlacementAckKind:
		return PlacementAck{}
	}
	if p := orderPayload(kind); p != nil {
		return p
	}
	if p := stepPayload(kind); p != nil {
		return p
	}
	return transactionPayload(kind)
}

func controlKind(payload any) uint16 {
	for kind := ControlManifestKind; kind <= ControlBarrierDoneKind; kind++ {
		if reflect.TypeOf(payload) == reflect.TypeOf(controlPayload(kind)) {
			return kind
		}
	}
	for kind := ControlTransactionExecuteKind; kind <= ControlTransactionRefusalKind; kind++ {
		if reflect.TypeOf(payload) == reflect.TypeOf(transactionPayload(kind)) {
			return kind
		}
	}
	switch payload.(type) {
	case PlacementSummary:
		return ControlPlacementSummaryKind
	case PlacementAck:
		return ControlPlacementAckKind
	case StageRequest:
		return ControlStageRequestKind
	case StageChunk:
		return ControlStageChunkKind
	}
	if kind := stepControlKind(payload); kind != 0 {
		return kind
	}
	return orderControlKind(payload)
}

// controlContext checks the body against its own header: who may originate it.
func controlContext(c NormalControl) error {
	h := c.Header
	valid := true
	switch p := c.Payload.(type) {
	case Request:
		valid = p.Origin.Origin == h.Sender.Node
	case BarrierRequest:
		valid = p.Origin.Origin == h.Sender.Node
	case BarrierCut:
		valid = p.Body.Authority.Closure == h.Closure && p.Body.MatchesClientBarrier(h.Authority, h.Receiver, h.Sender)
	case BarrierDone:
		valid = p.Barrier == nil || p.Code == 0 && p.Barrier.Kind == NormalBarrierKind && p.Barrier.Creator == h.Receiver
	case Durable:
		valid = p.Stream.Origin == h.Sender.Node
	case Published:
		valid = p.Selected.Slot.Sequencer == h.Sender && p.Selected.Slot.Authority == h.Authority && p.Grant.Creator == h.Sender && p.Result.Stream.Origin == h.Receiver.Node
	case OrderKnown:
		valid = validOrderKnown(h, p)
	case OrderCertificates:
		valid = validOrderCertificates(h, p)
	}
	if !valid {
		return failure("normal control sender/body binding")
	}
	return stepContext(h, c.Payload)
}

// request walks a Request so its internal intent carries no selected
// metadata: A selects it. Every other Intent rule still applies.
func (w *wire) request(v reflect.Value) {
	for i, f := range planOf(v.Type()) {
		w.unselected = f.name == "Document"
		w.value(v.Field(i), f.tag)
	}
	w.unselected = false
	if w.err == nil {
		w.err = validate(v.Interface())
	}
}

// NormalKindName is the name of a record kind for a person.
func NormalKindName(kind uint16) string {
	if payload := normalPayload(kind); payload != nil {
		return reflect.TypeOf(payload).Name()
	}
	return fmt.Sprintf("unknown kind %d", kind)
}

// NormalPayloads returns an empty payload of every record kind, for a check that must
// know all of them.
func NormalPayloads() (out []any) {
	for _, kind := range normalKinds() {
		out = append(out, normalPayload(kind))
	}
	return out
}

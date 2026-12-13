package emergency

import (
	"bytes"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Shared exact types of the control objects (Emergency-format.md l.338-362)
// and their 2.1 normal3 forms (D4, D9). Decoding a type is not evidence:
// every ref is resolved and validated by the graph.

// History is the 2.0 per-volume history (l.339-340): v1 or E2 positions
// only. Predecessor positions sort by complete Position; the suffix is in
// stream-key order without gaps. Baseline, when present, has kind 10/11/12.
type History struct {
	Volume       UUID
	Predecessors []Position
	Selected     Position
	Suffix       []RecordRef
	Baseline     *ObjectRef
}

// Cut tags (D4): an E2 Position or a normal3 SelectedRef.
const (
	CutEmergency uint8 = 2
	CutNormal3   uint8 = 3
)

// Cut = tag:u8 || body. Tag 2 carries Position, tag 3 Selected.
type Cut struct {
	Tag      uint8
	Position Position
	Selected record.SelectedRef
}

// BaselineRef = tag:u8 || body (D4): tag 2 an ObjectRef of kind 10/11/12,
// tag 3 a NormalObjectRef of kind 2 (closure checkpoint).
type BaselineRef struct {
	Tag    uint8
	Object ObjectRef
	Normal NormalObjectRef
}

// History3 is the 2.1 all-origin history (D4).
type History3 struct {
	Volume       UUID
	Predecessors []Cut
	Selected     Cut
	Sources      []record.SourceCut
	Suffix       []RecordRef
	Baseline     *BaselineRef
}

// Exclusion = tag:u8 || body (D4): tag 2 every frame of an E2 stream after
// Position, tag 3 a normal3 LossSuffix (Stream, After).
type Exclusion struct {
	Tag      uint8
	Position Position
	Stream   record.OriginStream
	After    uint64
}

// Coordination = lineage:uuid || predecessors:array<uuid> ||
// configuration_sha256:bytes[32] || promises:array<RecordRef>.
type Coordination struct {
	Lineage             UUID
	Predecessors        []UUID
	ConfigurationSHA256 [32]byte
	Promises            []RecordRef
}

// ViewDomain = launch:NodeLaunch || serving_generations:array<uuid> ||
// views:array<uuid>. ViewDomain sets sort by launch node.
type ViewDomain struct {
	Launch             NodeLaunch
	ServingGenerations []UUID
	Views              []UUID
}

// Artifact kinds (Journal-format l.243-245).
const (
	ArtifactCatalog          uint16 = 1
	ArtifactFenceAttestation uint16 = 5
)

// ArtifactV1 is the exact shared Artifact = kind:u16 || artifact_id:uuid ||
// length:u64 || sha256:bytes[32]. A hash is not evidence of semantics.
type ArtifactV1 struct {
	Kind   uint16
	ID     UUID
	Length uint64
	SHA256 [32]byte
}

// PolicyObservation source and mode values (D9).
const (
	ObservationLinearizable uint8 = 1
	ObservationLocal        uint8 = 2
	PolicyModeNormal        uint8 = 1
	PolicyModeEmergency     uint8 = 2
)

// LossHold = closure:uuid || transition:uuid.
type LossHold struct{ Closure, Transition UUID }

// PolicyObservation records one read of the coordination Policy (D9).
type PolicyObservation struct {
	RegistryRevision     uint64
	ModificationRevision uint64
	PolicySHA256         [32]byte
	Source, Mode         uint8
	LossHolds            []LossHold
}

const (
	originStreamLen = 4*uuidLen + 8 + 2*uuidLen
	namespaceLen    = uuidLen + 8
	nodeLaunchLen   = 3 * uuidLen
)

func (h History) validate() error {
	if err := requireUUID("history volume", h.Volume); err != nil {
		return err
	}
	if err := checkPositionSet(h.Predecessors, MaxArray, false); err != nil {
		return err
	}
	for _, p := range h.Predecessors {
		if p.Volume != h.Volume {
			return fmt.Errorf("%w: predecessor position of another volume", ErrValue)
		}
	}
	if err := h.Selected.validate(true); err != nil {
		return err
	}
	if h.Selected.Volume != h.Volume {
		return fmt.Errorf("%w: selected position of another volume", ErrValue)
	}
	if err := checkSuffix(h.Suffix, h.Volume, Minor20); err != nil {
		return err
	}
	if h.Baseline != nil {
		return checkBaselineKind(*h.Baseline)
	}
	return nil
}

func checkBaselineKind(r ObjectRef) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.Kind != KindCheckpoint && r.Kind != KindArchive && r.Kind != KindSnapshot {
		return fmt.Errorf("%w: baseline kind %d", ErrKindMismatch, r.Kind)
	}
	return nil
}

// checkPositionSet enforces positions sorted uniquely by complete Position.
// perStream also requires one position per stream (volume, generation,
// configuration, epoch), as for exclusions.
func checkPositionSet(set []Position, max int, perStream bool) error {
	if len(set) > max {
		return fmt.Errorf("%w: %d positions", ErrBound, len(set))
	}
	keys, full := make([][]byte, len(set)), make([][]byte, len(set))
	for i, p := range set {
		if err := p.validate(true); err != nil {
			return err
		}
		w := &writer{}
		w.position(p)
		full[i], keys[i] = w.b, w.b
		if perStream {
			keys[i] = w.b[:positionLen-8]
		}
	}
	return checkSet(keys, full)
}

// checkSuffix validates a history suffix: RecordRef set order, frames of
// the history's volume, and no gap within one stream.
func checkSuffix(suffix []RecordRef, volume UUID, minor uint16) error {
	if err := CheckRecordRefSet(suffix, minor); err != nil {
		return err
	}
	for i, r := range suffix {
		v, stream, seq := recordStream(r)
		if v != volume {
			return fmt.Errorf("%w: suffix frame %d of another volume", ErrValue, i)
		}
		if i > 0 {
			_, prev, prevSeq := recordStream(suffix[i-1])
			if bytes.Equal(prev, stream) && seq != prevSeq+1 {
				return fmt.Errorf("%w: suffix gap at frame %d", ErrValue, i)
			}
		}
	}
	return nil
}

// recordStream returns a validated ref's volume, its stream key without the
// sequence, and the sequence.
func recordStream(r RecordRef) (UUID, []byte, uint64) {
	if r.Encoding == EncodingNormal3 {
		w := &writer{}
		w.originStream(r.Normal.Stream)
		return UUID(r.Normal.Stream.Volume), append([]byte{r.Encoding}, w.b...), r.Normal.Sequence
	}
	w := &writer{}
	w.u8(r.Encoding)
	w.frameRef(r.Frame)
	key := w.b[:len(w.b)-32-8]
	return r.Frame.Position.Volume, key, r.Frame.Position.Sequence
}

func validOriginStream(s record.OriginStream) error {
	for _, id := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration, s.Origin, s.Journal} {
		if UUID(id).IsZero() {
			return fmt.Errorf("%w: origin stream identity", ErrZeroUUID)
		}
	}
	if s.Epoch == 0 {
		return fmt.Errorf("%w: origin stream epoch 0", ErrValue)
	}
	return nil
}

func validSelectedRef(s record.SelectedRef) error {
	if UUID(s.Slot.Sequencer.Node).IsZero() || UUID(s.Slot.Sequencer.Incarnation).IsZero() {
		return fmt.Errorf("%w: slot sequencer", ErrZeroUUID)
	}
	if s.Slot.Serial == 0 {
		return fmt.Errorf("%w: slot serial 0", ErrValue)
	}
	if s.Certificate.Kind != record.NormalSelectionKind {
		return fmt.Errorf("%w: selected certificate kind %d", ErrValue, s.Certificate.Kind)
	}
	_, err := normalRefBytes(s.Certificate)
	return err
}

// validate checks the cut shape and that it belongs to volume.
func (c Cut) validate(volume UUID) error {
	switch c.Tag {
	case CutEmergency:
		if err := c.Position.validate(true); err != nil {
			return err
		}
		if !volume.IsZero() && c.Position.Volume != volume {
			return fmt.Errorf("%w: emergency cut of another volume", ErrValue)
		}
	case CutNormal3:
		if err := validSelectedRef(c.Selected); err != nil {
			return err
		}
		if !volume.IsZero() && UUID(c.Selected.Certificate.Stream.Volume) != volume {
			return fmt.Errorf("%w: normal3 cut of another volume", ErrValue)
		}
	default:
		return fmt.Errorf("%w: cut tag %d", ErrUnsupportedTag, c.Tag)
	}
	return nil
}

// Encode validates c and returns its canonical bytes.
func (c Cut) Encode() ([]byte, error) {
	if err := c.validate(UUID{}); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.cut(c)
	return w.b, w.err
}

// DecodeCut decodes and validates exactly one Cut.
func DecodeCut(b []byte) (Cut, error) {
	r := &reader{b: b}
	c := r.cut()
	if err := r.finish(); err != nil {
		return Cut{}, err
	}
	return c, c.validate(UUID{})
}

// checkCutSet enforces cuts of volume (any volume when zero) sorted by tag
// and then bytes, without duplicates.
func checkCutSet(set []Cut, volume UUID) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d cuts", ErrBound, len(set))
	}
	keys := make([][]byte, len(set))
	for i, c := range set {
		if err := c.validate(volume); err != nil {
			return err
		}
		w := &cwriter{}
		if w.cut(c); w.err != nil {
			return w.err
		}
		keys[i] = w.b
	}
	return checkSet(keys, keys)
}

func validSourceCut(s record.SourceCut, volume UUID) error {
	if err := validOriginStream(s.Stream); err != nil {
		return err
	}
	if UUID(s.Stream.Volume) != volume {
		return fmt.Errorf("%w: source cut of another volume", ErrValue)
	}
	if s.Anchor == 0 || s.Anchor > s.Through+1 || (s.Last != nil) != (s.Through > 0) {
		return fmt.Errorf("%w: source cut anchor/through/last", ErrValue)
	}
	if s.Last == nil {
		return nil
	}
	if s.Last.Stream != s.Stream || s.Last.Sequence != s.Through {
		return fmt.Errorf("%w: source cut last does not end the stream at through", ErrValue)
	}
	_, err := normalRefBytes(*s.Last)
	return err
}

func (b BaselineRef) validate() error {
	switch b.Tag {
	case CutEmergency:
		return checkBaselineKind(b.Object)
	case CutNormal3:
		return b.Normal.Expect(NormalObjectClosureCheckpoint)
	}
	return fmt.Errorf("%w: baseline tag %d", ErrUnsupportedTag, b.Tag)
}

func (h History3) validate() error {
	if err := requireUUID("history volume", h.Volume); err != nil {
		return err
	}
	if err := checkCutSet(h.Predecessors, h.Volume); err != nil {
		return err
	}
	if err := h.Selected.validate(h.Volume); err != nil {
		return err
	}
	if err := h.checkSources(); err != nil {
		return err
	}
	if err := checkSuffix(h.Suffix, h.Volume, Minor21); err != nil {
		return err
	}
	if h.Baseline != nil {
		return h.Baseline.validate()
	}
	return nil
}

// checkSources: all-origin sources sorted uniquely by stream beside a tag-3
// cut, none beside a tag-2 cut. Completeness against S is a graph check.
func (h History3) checkSources() error {
	if h.Selected.Tag == CutEmergency && len(h.Sources) != 0 {
		return fmt.Errorf("%w: sources beside a tag-2 cut", ErrValue)
	}
	if len(h.Sources) > MaxArray {
		return fmt.Errorf("%w: %d source cuts", ErrBound, len(h.Sources))
	}
	keys := make([][]byte, len(h.Sources))
	for i, s := range h.Sources {
		if err := validSourceCut(s, h.Volume); err != nil {
			return err
		}
		w := &writer{}
		w.originStream(s.Stream)
		keys[i] = w.b
	}
	return checkSet(keys, keys)
}

// Encode validates h and returns its canonical bytes.
func (h History3) Encode() ([]byte, error) {
	if err := h.validate(); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.history3(h)
	return w.b, w.err
}

// DecodeHistory3 decodes and validates exactly one History3.
func DecodeHistory3(b []byte) (History3, error) {
	r := &reader{b: b}
	h := r.history3()
	if err := r.finish(); err != nil {
		return History3{}, err
	}
	return h, h.validate()
}

func (e Exclusion) validate() error {
	switch e.Tag {
	case CutEmergency:
		return e.Position.validate(true)
	case CutNormal3:
		return validOriginStream(e.Stream)
	}
	return fmt.Errorf("%w: exclusion tag %d", ErrUnsupportedTag, e.Tag)
}

// checkExclusionSet enforces one exclusion per stream, sorted by tag and
// stream.
func checkExclusionSet(set []Exclusion) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d exclusions", ErrBound, len(set))
	}
	keys, full := make([][]byte, len(set)), make([][]byte, len(set))
	for i, e := range set {
		if err := e.validate(); err != nil {
			return err
		}
		w := &writer{}
		w.exclusion(e)
		full[i], keys[i] = w.b, w.b[:len(w.b)-8]
	}
	return checkSet(keys, full)
}

func (c Coordination) validate(minor uint16) error {
	if err := requireUUID("coordination lineage", c.Lineage); err != nil {
		return err
	}
	if err := checkUUIDSet("coordination predecessor", c.Predecessors, MaxArray); err != nil {
		return err
	}
	return CheckRecordRefSet(c.Promises, minor)
}

func checkViewDomains(set []ViewDomain) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d view domains", ErrBound, len(set))
	}
	for i, d := range set {
		if err := d.Launch.Validate(); err != nil {
			return err
		}
		if err := checkUUIDSet("serving generation", d.ServingGenerations, MaxArray); err != nil {
			return err
		}
		if err := checkUUIDSet("view", d.Views, MaxArray); err != nil {
			return err
		}
		if i > 0 && bytes.Compare(set[i-1].Launch.Node[:], d.Launch.Node[:]) >= 0 {
			return fmt.Errorf("%w: view domains not sorted uniquely by launch node", ErrUnsorted)
		}
	}
	return nil
}

// checkLaunchSet enforces NodeLaunch entries sorted uniquely by node.
func checkLaunchSet(field string, set []NodeLaunch, max int) error {
	if len(set) > max {
		return fmt.Errorf("%w: %s has %d launches", ErrBound, field, len(set))
	}
	for i, l := range set {
		if err := l.Validate(); err != nil {
			return err
		}
		if i > 0 && bytes.Compare(set[i-1].Node[:], l.Node[:]) >= 0 {
			return fmt.Errorf("%w: %s not sorted uniquely by node", ErrUnsorted, field)
		}
	}
	return nil
}

func (a ArtifactV1) validate(kind uint16) error {
	if a.Kind != kind {
		return fmt.Errorf("%w: artifact kind %d, want %d", ErrValue, a.Kind, kind)
	}
	return requireUUID("artifact id", a.ID)
}

func (o PolicyObservation) validate() error {
	if o.Source != ObservationLinearizable && o.Source != ObservationLocal {
		return fmt.Errorf("%w: observation source %d", ErrValue, o.Source)
	}
	if o.Mode != PolicyModeNormal && o.Mode != PolicyModeEmergency {
		return fmt.Errorf("%w: observation mode %d", ErrValue, o.Mode)
	}
	if len(o.LossHolds) > MaxArray {
		return fmt.Errorf("%w: %d loss holds", ErrBound, len(o.LossHolds))
	}
	keys := make([][]byte, len(o.LossHolds))
	for i, h := range o.LossHolds {
		if err := requireUUIDs(namedUUID{"hold closure", h.Closure}, namedUUID{"hold transition", h.Transition}); err != nil {
			return err
		}
		keys[i] = append(append([]byte(nil), h.Closure[:]...), h.Transition[:]...)
	}
	return checkSet(keys, keys)
}

// DecodePolicyObservation decodes and validates exactly one observation.
func DecodePolicyObservation(b []byte) (PolicyObservation, error) {
	r := &reader{b: b}
	o := r.observation()
	if err := r.finish(); err != nil {
		return PolicyObservation{}, err
	}
	return o, o.validate()
}

// checkBars requires the complete bar set {(registry,1) .. (registry,
// serial-1)} in order, at most 64 entries, as each loss bars every earlier
// serial (l.531-541; EM03 decision 4). serial > 1 requires deny_v1, since
// only a loss allocates after serial 1; deny_v1 needs an allocated serial.
func checkBars(registry UUID, serial uint64, bars []Namespace, denyV1 uint8) error {
	if denyV1 > 1 {
		return fmt.Errorf("%w: deny_v1 %d", ErrValue, denyV1)
	}
	want := uint64(0)
	if serial > 0 {
		want = serial - 1
	}
	if want > MaxNamespaceBars || uint64(len(bars)) != want {
		return fmt.Errorf("%w: %d bars below serial %d", ErrValue, len(bars), serial)
	}
	for i, bar := range bars {
		if bar != (Namespace{Registry: registry, Serial: uint64(i) + 1}) {
			return fmt.Errorf("%w: bar %d is not serial %d of the registry", ErrValue, i, i+1)
		}
	}
	if (serial > 1 && denyV1 != 1) || (serial == 0 && denyV1 != 0) {
		return fmt.Errorf("%w: deny_v1 %d at serial %d", ErrValue, denyV1, serial)
	}
	return nil
}

// checkTypedRefSet validates an ObjectRef set whose entries all have kind.
func checkTypedRefSet(refs []ObjectRef, kind Kind) error {
	if err := CheckObjectRefSet(refs); err != nil {
		return err
	}
	for _, r := range refs {
		if r.Kind != kind {
			return fmt.Errorf("%w: ref kind %d, want %d", ErrKindMismatch, r.Kind, kind)
		}
	}
	return nil
}

func expectOptional(r *ObjectRef, kind Kind) error {
	if r == nil {
		return nil
	}
	return r.Expect(kind)
}

func expectRefs(fields ...typedRef) error {
	for _, f := range fields {
		if err := f.ref.Expect(f.kind); err != nil {
			return err
		}
	}
	return nil
}

type typedRef struct {
	ref  ObjectRef
	kind Kind
}

package emergency

import (
	"bytes"
	"fmt"
)

// Shared encodings of the checkpoint, coverage, archive, exit and migration
// objects (Emergency-format.md "Checkpoint, coverage, archive, final exit and
// migration objects", 2.1 changes in D4, D7, D8). Decoding a value is not
// evidence: every ref is resolved and validated by the graph.

// ObjectID = home:uuid || allocation:uuid (Journal-format l.167).
type ObjectID struct{ Home, Allocation UUID }

// AffinityRef = closure:uuid || manifest_version:u64 ||
// manifest_sha256:bytes[32] (Journal-format l.236).
type AffinityRef struct {
	Closure         UUID
	ManifestVersion uint64
	ManifestSHA256  [32]byte
}

// Visibility = affinity:AffinityRef || generation:u64. Versions and
// generations start at 1.
type Visibility struct {
	Affinity   AffinityRef
	Generation uint64
}

const visibilityLen = uuidLen + 8 + 32 + 8

func (v Visibility) validate() error {
	if err := requireUUID("visibility closure", v.Affinity.Closure); err != nil {
		return err
	}
	if v.Affinity.ManifestVersion == 0 || v.Generation == 0 {
		return fmt.Errorf("%w: visibility version %d generation %d", ErrValue, v.Affinity.ManifestVersion, v.Generation)
	}
	return nil
}

// checkVector enforces a Vector (Journal-format l.163): positions sorted
// uniquely by volume, one per volume. A non-nil want fixes the exact volume
// set. Positions are prefixes (sequence 0 allowed) and, in 2.1, name
// emergency streams only (D4).
func checkVector(field string, set []Position, want []UUID) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %s has %d positions", ErrBound, field, len(set))
	}
	if want != nil && len(set) != len(want) {
		return fmt.Errorf("%w: %s has %d positions for %d volumes", ErrValue, field, len(set), len(want))
	}
	for i, p := range set {
		if err := p.validate(true); err != nil {
			return err
		}
		if i > 0 && bytes.Compare(set[i-1].Volume[:], p.Volume[:]) >= 0 {
			return fmt.Errorf("%w: %s not sorted uniquely by volume", ErrUnsorted, field)
		}
		if want != nil && p.Volume != want[i] {
			return fmt.Errorf("%w: %s position %d is not volume %x", ErrValue, field, i, want[i])
		}
	}
	return nil
}

// CheckpointAcceptance tags (l.627-628; D8 point 4 keeps tag 2 only in 2.1).
const (
	AcceptanceNormal    uint8 = 1
	AcceptanceEmergency uint8 = 2
)

// CheckpointAcceptance is the closed sum `tag:u8 || volume:uuid ||
// checkpoint:uuid || manifest:ObjectRef(10) || body`. Tag 1 carries
// Acceptance (a NORMAL kind-64 frame), tag 2 Acceptance (an EMERGENCY
// kind-132 frame) and Protection (its kind-130 E_PROTECT).
type CheckpointAcceptance struct {
	Tag        uint8
	Volume     UUID
	Checkpoint UUID
	Manifest   ObjectRef // kind 10
	Acceptance RecordRef
	Protection RecordRef // tag 2 only
}

// Validate enforces the sum's tag for the minor and the tags its refs must
// carry: tag 1 accepts with an exact v2 NORMAL frame (2,1), never a v1
// frame, which never accepts a kind-10 object; tag 2 with an E2 EMERGENCY
// frame (2,2) and an E2 EMERGENCY protection (2,2). Kinds, targets and
// identities need the resolved frames (CheckAcceptance).
func (a CheckpointAcceptance) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := checkAcceptanceTag(a.Tag, minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"acceptance volume", a.Volume}, namedUUID{"acceptance checkpoint", a.Checkpoint}); err != nil {
		return err
	}
	if err := a.Manifest.Expect(KindCheckpoint); err != nil {
		return err
	}
	if err := requireTags("acceptance", a.Acceptance, minor, EncodingV2, a.Tag); err != nil {
		return err
	}
	if a.Tag == AcceptanceEmergency {
		return requireTags("acceptance protection", a.Protection, minor, EncodingV2, ProtectionEmergency)
	}
	return nil
}

func checkAcceptanceTag(tag uint8, minor uint16) error {
	if tag == AcceptanceEmergency || minor == Minor20 && tag == AcceptanceNormal {
		return nil
	}
	return fmt.Errorf("%w: checkpoint acceptance tag %d in 2.%d", ErrUnsupportedTag, tag, minor)
}

// requireTags validates r for the minor and requires its exact encoding and
// protection.
func requireTags(field string, r RecordRef, minor uint16, encoding, protection uint8) error {
	if err := r.Validate(minor); err != nil {
		return err
	}
	if r.Encoding != encoding || r.Protection != protection {
		return fmt.Errorf("%w: %s ref (%d,%d), want (%d,%d)", ErrModeConfusion, field, r.Encoding, r.Protection, encoding, protection)
	}
	return nil
}

// Encode validates a for the minor and returns its canonical bytes.
func (a CheckpointAcceptance) Encode(minor uint16) ([]byte, error) {
	if err := a.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.acceptance(a, minor)
	return w.b, w.err
}

// DecodeCheckpointAcceptance decodes and validates exactly one acceptance.
func DecodeCheckpointAcceptance(b []byte, minor uint16) (CheckpointAcceptance, error) {
	if err := checkMinor(minor); err != nil {
		return CheckpointAcceptance{}, err
	}
	r := &reader{b: b}
	a := r.acceptance(minor)
	return finishDecode(r, a, CheckpointAcceptance.Validate, minor)
}

// acceptanceKey is the set key `(volume, checkpoint, manifest.sha256)`
// (l.730). Equal keys with unequal bytes are corruption.
func acceptanceKey(a CheckpointAcceptance) []byte {
	k := append(append([]byte(nil), a.Volume[:]...), a.Checkpoint[:]...)
	return append(k, a.Manifest.SHA256[:]...)
}

// checkAcceptanceSet validates each acceptance and enforces the set order.
func checkAcceptanceSet(set []CheckpointAcceptance, minor uint16) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d acceptances", ErrBound, len(set))
	}
	keys, full := make([][]byte, len(set)), make([][]byte, len(set))
	for i, a := range set {
		b, err := a.Encode(minor)
		if err != nil {
			return err
		}
		keys[i], full[i] = acceptanceKey(a), b
	}
	return checkSet(keys, full)
}

// PairReceipt = node:NodeLaunch || durable:Vector || records:array<RecordRef>
// || objects:array<ObjectRef> || files:array<File> || checkpoint:ObjectRef(10).
// It asserts actual complete durable storage at node; it is verified again
// at use and is not a signature that replaces sync.
type PairReceipt struct {
	Node       NodeLaunch
	Durable    []Position
	Records    []RecordRef
	Objects    []ObjectRef
	Files      []File
	Checkpoint ObjectRef // kind 10
}

func (p PairReceipt) validate(minor uint16) error {
	if err := p.Node.Validate(); err != nil {
		return err
	}
	if err := checkVector("receipt durable", p.Durable, nil); err != nil {
		return err
	}
	if err := CheckRecordRefSet(p.Records, minor); err != nil {
		return err
	}
	if err := CheckObjectRefSet(p.Objects); err != nil {
		return err
	}
	if err := CheckFileSet(p.Files); err != nil {
		return err
	}
	return p.Checkpoint.Expect(KindCheckpoint)
}

// checkPairReceipts enforces exactly one owner and one peer receipt
// (l.639): receipts of exactly two distinct nodes, sorted by (node,
// checkpoint), and every named checkpoint named by both nodes. One closure
// is therefore exactly two receipts naming the same kind-10 object (D7);
// wantCheckpoints, when nonzero, is the number of distinct checkpoints.
// Which node is the owner is fixed by the exit Plan, not here (EM06
// decision 2).
func checkPairReceipts(set []PairReceipt, wantCheckpoints int, minor uint16) error {
	if len(set) < 2 || len(set) > 2*MaxClosures {
		return fmt.Errorf("%w: %d pair receipts", ErrValue, len(set))
	}
	nodes := make(map[UUID]map[[32]byte]bool)
	keys := make([][]byte, len(set))
	for i, p := range set {
		if err := p.validate(minor); err != nil {
			return err
		}
		keys[i] = append(append([]byte(nil), p.Node.Node[:]...), p.Checkpoint.SHA256[:]...)
		if nodes[p.Node.Node] == nil {
			nodes[p.Node.Node] = make(map[[32]byte]bool)
		}
		nodes[p.Node.Node][p.Checkpoint.SHA256] = true
	}
	if err := checkSet(keys, keys); err != nil {
		return err
	}
	return checkPairNodes(nodes, wantCheckpoints)
}

func checkPairNodes(nodes map[UUID]map[[32]byte]bool, wantCheckpoints int) error {
	if len(nodes) != 2 {
		return fmt.Errorf("%w: pair receipts of %d nodes, want an owner and a peer", ErrValue, len(nodes))
	}
	var sets []map[[32]byte]bool
	for _, s := range nodes {
		sets = append(sets, s)
	}
	if len(sets[0]) != len(sets[1]) {
		return fmt.Errorf("%w: the two nodes received different checkpoints", ErrValue)
	}
	for c := range sets[0] {
		if !sets[1][c] {
			return fmt.Errorf("%w: the two nodes received different checkpoints", ErrValue)
		}
	}
	if wantCheckpoints > 0 && len(sets[0]) != wantCheckpoints {
		return fmt.Errorf("%w: receipts name %d checkpoints, want %d", ErrValue, len(sets[0]), wantCheckpoints)
	}
	return nil
}

// Coverage methods (l.642-643). A replica memory receipt is not a method.
const (
	CoverageCheckpoint uint8 = 1 // local complete checkpoint + suffix, source kind 10
	CoverageArchive    uint8 = 2 // archive, source kind 11
	CoverageSnapshot   uint8 = 3 // snapshot baseline + suffix, source kind 12
)

// coverageSource is the source kind each method requires.
func coverageSource(method uint8) (Kind, bool) {
	switch method {
	case CoverageCheckpoint:
		return KindCheckpoint, true
	case CoverageArchive:
		return KindArchive, true
	case CoverageSnapshot:
		return KindSnapshot, true
	}
	return 0, false
}

// Coverage2 = replica:uuid || incarnation:optional<uuid> || method:u8 ||
// through:Vector || source:ObjectRef || suffix:array<RecordRef> ||
// pins:array<RecordRef>. Incarnation is the zero UUID when absent (only
// for a barred or offline replica, a graph fact).
type Coverage2 struct {
	Replica     UUID
	Incarnation UUID
	Method      uint8
	Through     []Position
	Source      ObjectRef
	Suffix      []RecordRef
	Pins        []RecordRef
}

func (c Coverage2) validate(minor uint16) error {
	if err := requireUUID("coverage replica", c.Replica); err != nil {
		return err
	}
	kind, ok := coverageSource(c.Method)
	if !ok {
		return fmt.Errorf("%w: coverage method %d", ErrValue, c.Method)
	}
	if err := c.Source.Expect(kind); err != nil {
		return err
	}
	if err := checkVector("coverage through", c.Through, nil); err != nil {
		return err
	}
	if err := CheckRecordRefSet(c.Suffix, minor); err != nil {
		return err
	}
	return CheckRecordRefSet(c.Pins, minor)
}

// Obligation = replica:uuid || histories:array<History> || literal:u8 ||
// coverage:array<Coverage2> || pins:array<RecordRef>. Histories are History
// in 2.0 and History3 in 2.1 (D4).
type Obligation struct {
	Replica    UUID
	Histories  []History  // 2.0
	Histories3 []History3 // 2.1
	Literal    uint8
	Coverage   []Coverage2
	Pins       []RecordRef
}

// Validate enforces the Obligation rules that need no other object:
// histories of the minor sorted uniquely by volume, coverage of this
// replica only whose vectors name history volumes, literal 0/1, and
// literal=1 coverage by exact original frames only, which a kind-10
// checkpoint or a snapshot baseline (both checkpoint-based) is not (EM06
// decision 4). Empty coverage is allowed: missing coverage preserves local
// history and stops writes.
func (o Obligation) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("obligation replica", o.Replica); err != nil {
		return err
	}
	vols, err := checkHistoryVolumes(o.Histories, o.Histories3, minor)
	if err != nil {
		return err
	}
	if o.Literal > 1 {
		return fmt.Errorf("%w: literal %d", ErrValue, o.Literal)
	}
	if err := o.checkCoverage(vols, minor); err != nil {
		return err
	}
	return CheckRecordRefSet(o.Pins, minor)
}

func (o Obligation) checkCoverage(vols map[UUID]bool, minor uint16) error {
	if len(o.Coverage) > MaxArray {
		return fmt.Errorf("%w: %d coverage entries", ErrBound, len(o.Coverage))
	}
	keys, full := make([][]byte, len(o.Coverage)), make([][]byte, len(o.Coverage))
	for i, c := range o.Coverage {
		if err := c.validate(minor); err != nil {
			return err
		}
		if c.Replica != o.Replica {
			return fmt.Errorf("%w: coverage of replica %x in the obligation of %x", ErrValue, c.Replica, o.Replica)
		}
		if o.Literal == 1 && c.Method != CoverageArchive {
			return fmt.Errorf("%w: literal obligation covered by method %d", ErrValue, c.Method)
		}
		for _, p := range c.Through {
			if !vols[p.Volume] {
				return fmt.Errorf("%w: coverage of volume %x outside the histories", ErrValue, p.Volume)
			}
		}
		w := &cwriter{}
		w.coverage(c, minor)
		full[i] = w.b
		keys[i] = coverageKey(c)
	}
	return checkSet(keys, full)
}

// coverageKey is the coverage set key `(method, source kind, source
// sha256)`, the ObjectRef set convention under the method (EM06 decision 5).
func coverageKey(c Coverage2) []byte {
	src := c.Source.Encode()
	return append(append([]byte{c.Method}, src[:2]...), c.Source.SHA256[:]...)
}

// checkHistoryVolumes validates the histories of the minor (the other
// minor's slice must be nil), sorted uniquely by volume, and returns their
// volumes.
func checkHistoryVolumes(h20 []History, h21 []History3, minor uint16) (map[UUID]bool, error) {
	if minor == Minor20 && h21 != nil || minor == Minor21 && h20 != nil {
		return nil, fmt.Errorf("%w: history type of the other minor", ErrValue)
	}
	vols := make([]UUID, 0, len(h20)+len(h21))
	for _, h := range h20 {
		if err := h.validate(); err != nil {
			return nil, err
		}
		vols = append(vols, h.Volume)
	}
	for _, h := range h21 {
		if err := h.validate(); err != nil {
			return nil, err
		}
		vols = append(vols, h.Volume)
	}
	if err := checkUUIDSet("history volume", vols, MaxClosureVolumes*MaxClosures); err != nil {
		return nil, err
	}
	out := make(map[UUID]bool, len(vols))
	for _, v := range vols {
		out[v] = true
	}
	return out, nil
}

// checkObligationSet validates each obligation and enforces one per
// replica, sorted by replica UUID.
func checkObligationSet(set []Obligation, minor uint16) error {
	if len(set) > MaxArray {
		return fmt.Errorf("%w: %d obligations", ErrBound, len(set))
	}
	for i, o := range set {
		if err := o.Validate(minor); err != nil {
			return err
		}
		if i > 0 && bytes.Compare(set[i-1].Replica[:], o.Replica[:]) >= 0 {
			return fmt.Errorf("%w: obligations not sorted uniquely by replica", ErrUnsorted)
		}
	}
	return nil
}

// checkNamespaceSet enforces namespaces sorted uniquely by (registry,
// serial), nonzero registry and serial, at most 64.
func checkNamespaceSet(set []Namespace) error {
	if len(set) > MaxNamespaceBars {
		return fmt.Errorf("%w: %d namespaces", ErrBound, len(set))
	}
	keys := make([][]byte, len(set))
	for i, n := range set {
		if err := requireUUID("namespace registry", n.Registry); err != nil {
			return err
		}
		if n.Serial == 0 {
			return fmt.Errorf("%w: namespace serial 0", ErrValue)
		}
		w := &writer{}
		w.namespaces([]Namespace{n})
		keys[i] = w.b[4:]
	}
	return checkSet(keys, keys)
}

// checkFileRole requires every file of a validated set to have role.
func checkFileRole(field string, files []File, role uint8) error {
	if err := CheckFileSet(files); err != nil {
		return err
	}
	for _, f := range files {
		if f.Role != role {
			return fmt.Errorf("%w: %s file role %d, want %d", ErrValue, field, f.Role, role)
		}
	}
	return nil
}

// checkAuthorityVector enforces one authority per volume of want, sorted by
// volume, each valid for the minor and, when tag is nonzero, of that tag.
func checkAuthorityVector(field string, set []AuthorityRef, want []UUID, tag uint8, minor uint16) error {
	if len(set) != len(want) {
		return fmt.Errorf("%w: %s has %d authorities for %d volumes", ErrValue, field, len(set), len(want))
	}
	for i, a := range set {
		if err := a.Validate(minor); err != nil {
			return err
		}
		if tag != 0 && a.Tag != tag {
			return fmt.Errorf("%w: %s authority tag %d, want %d", ErrUnsupportedTag, field, a.Tag, tag)
		}
		if a.Volume() != want[i] {
			return fmt.Errorf("%w: %s authority %d is not volume %x", ErrValue, field, i, want[i])
		}
	}
	return nil
}

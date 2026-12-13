package emergency

import (
	"crypto/sha256"
	"fmt"
)

// Publication is object kind 19 (l.662): durable evidence of one actual
// CURRENT pointer pair, not permission from an orphan candidate. Its
// acceptance is tag 2 only in 2.1 (D8).
type Publication struct {
	Publication, Cluster  UUID
	Closure               ClosureKey
	Volume                UUID
	Checkpoint            ObjectRef // kind 10
	Acceptance            CheckpointAcceptance
	DataRoot, JournalRoot UUID
	DataGUID, JournalGUID uint64
	Manifest              ObjectRef // kind 10
	Applied               Position
	Visibility            Visibility
}

// Validate enforces the Publication rules that need no other object: the
// volume belongs to the closure; checkpoint, manifest and the acceptance
// manifest name the same kind-10 object (manifest.hfs is that exact object,
// l.874); the acceptance names the volume; applied is a position of the
// volume; the visibility is of the closure; private roots and dataset GUIDs
// are nonzero and the two roots distinct.
func (p Publication) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"publication", p.Publication}, namedUUID{"cluster", p.Cluster},
		namedUUID{"volume", p.Volume}, namedUUID{"data root", p.DataRoot}, namedUUID{"journal root", p.JournalRoot}); err != nil {
		return err
	}
	if p.DataRoot == p.JournalRoot || p.DataGUID == 0 || p.JournalGUID == 0 || p.DataGUID == p.JournalGUID {
		return fmt.Errorf("%w: publication roots or dataset GUIDs", ErrValue)
	}
	if err := p.Closure.Validate(); err != nil {
		return err
	}
	if !containsUUID(p.Closure.Volumes, p.Volume) {
		return fmt.Errorf("%w: volume %x not in the closure", ErrValue, p.Volume)
	}
	if err := expectRefs(typedRef{p.Checkpoint, KindCheckpoint}, typedRef{p.Manifest, KindCheckpoint}); err != nil {
		return err
	}
	if err := p.Acceptance.Validate(minor); err != nil {
		return err
	}
	if p.Manifest != p.Checkpoint || p.Acceptance.Manifest != p.Checkpoint || p.Acceptance.Volume != p.Volume {
		return fmt.Errorf("%w: acceptance does not match the published volume and checkpoint", ErrValue)
	}
	if err := p.Applied.validate(true); err != nil {
		return err
	}
	if p.Applied.Volume != p.Volume {
		return fmt.Errorf("%w: applied position of another volume", ErrValue)
	}
	if err := p.Visibility.validate(); err != nil {
		return err
	}
	if p.Visibility.Affinity.Closure != p.Closure.Closure {
		return fmt.Errorf("%w: visibility of another closure", ErrValue)
	}
	return nil
}

// CheckPublicationCheckpoint binds a Publication to its resolved kind-10
// checkpoint (l.723-725): same closure, the acceptance's checkpoint UUID,
// the volume's applied position and the checkpoint's visibility.
func CheckPublicationCheckpoint(p Publication, c Checkpoint, minor uint16) error {
	if err := p.Validate(minor); err != nil {
		return err
	}
	if err := c.Validate(minor); err != nil {
		return err
	}
	if c.Closure.Closure != p.Closure.Closure || c.Closure.Version != p.Closure.Version || c.Checkpoint != p.Acceptance.Checkpoint {
		return fmt.Errorf("%w: publication of another checkpoint", ErrValue)
	}
	for i, v := range c.Closure.Volumes {
		if v == p.Volume && c.Applied[i] == p.Applied && c.Visibility == p.Visibility {
			return nil
		}
	}
	return fmt.Errorf("%w: publication applied position or visibility differs from the checkpoint", ErrValue)
}

// EncodePublication validates p for the minor and returns its payload.
func EncodePublication(p Publication, minor uint16) ([]byte, error) {
	if err := p.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(p.Publication)
	w.uuid(p.Cluster)
	w.closureKey(p.Closure)
	w.uuid(p.Volume)
	w.objectRef(p.Checkpoint)
	w.acceptance(p.Acceptance, minor)
	w.uuid(p.DataRoot)
	w.uuid(p.JournalRoot)
	w.u64(p.DataGUID)
	w.u64(p.JournalGUID)
	w.objectRef(p.Manifest)
	w.position(p.Applied)
	w.visibility(p.Visibility)
	return w.b, w.err
}

// DecodePublication decodes and validates exactly one Publication payload.
func DecodePublication(payload []byte, minor uint16) (Publication, error) {
	if err := checkMinor(minor); err != nil {
		return Publication{}, err
	}
	r := &reader{b: payload}
	p := Publication{Publication: r.uuid(), Cluster: r.uuid(), Closure: r.closureKey(), Volume: r.uuid()}
	p.Checkpoint = r.objectRef()
	p.Acceptance = r.acceptance(minor)
	p.DataRoot, p.JournalRoot = r.uuid(), r.uuid()
	p.DataGUID, p.JournalGUID = r.u64(), r.u64()
	p.Manifest = r.objectRef()
	p.Applied = r.position()
	p.Visibility = r.visibility()
	return finishDecode(r, p, Publication.Validate, minor)
}

// EncodePublicationObject returns the complete kind-19 object of the minor.
func EncodePublicationObject(p Publication, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindPublication, p, minor, EncodePublication)
}

// DecodePublicationObject decodes a complete kind-19 object of the minor.
func DecodePublicationObject(b []byte, minor uint16) (Publication, error) {
	return decodeTypedObject(b, KindPublication, minor, DecodePublication)
}

// Replacement is object kind 18 (l.661): exact original complete frames in
// stream-key order (at most 4 MiB each), one source ref per frame. It holds
// no recursively embedded Evidence and never replaces a semantic graph with
// hashes.
type Replacement struct {
	Replacement  UUID
	Closure      ClosureKey
	Records      [][]byte
	Source       []RecordRef
	Dependencies []RecordRef
	Namespaces   []Namespace
	DenyV1       uint8
}

// Frame magics a replacement record may hold, by RecordRef encoding.
const (
	frameMagicE2      = "HFSJREC\x00"
	frameMagicNormal3 = "HFSNREC\x00"
	maxEmbeddedFrame  = 4 << 20
)

// Validate enforces the Replacement rules that need no other object: one
// source ref per record, in RecordRef set order, each naming exactly its
// record's bytes (frame magic of its encoding and the SHA-256 of the
// complete frame) and a volume of the closure (EM06 decision 10).
func (p Replacement) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("replacement", p.Replacement); err != nil {
		return err
	}
	if err := p.Closure.Validate(); err != nil {
		return err
	}
	if len(p.Records) == 0 || len(p.Records) != len(p.Source) {
		return fmt.Errorf("%w: %d records for %d source refs", ErrValue, len(p.Records), len(p.Source))
	}
	if err := CheckRecordRefSet(p.Source, minor); err != nil {
		return err
	}
	for i, rec := range p.Records {
		if err := checkReplacementRecord(rec, p.Source[i], p.Closure.Volumes); err != nil {
			return fmt.Errorf("record %d: %w", i, err)
		}
	}
	if err := CheckRecordRefSet(p.Dependencies, minor); err != nil {
		return err
	}
	if err := checkNamespaceSet(p.Namespaces); err != nil {
		return err
	}
	if p.DenyV1 > 1 {
		return fmt.Errorf("%w: deny_v1 %d", ErrValue, p.DenyV1)
	}
	return nil
}

func checkReplacementRecord(rec []byte, src RecordRef, volumes []UUID) error {
	if len(rec) < 8 || len(rec) > maxEmbeddedFrame {
		return fmt.Errorf("%w: embedded frame of %d bytes", ErrBound, len(rec))
	}
	magic, hash := frameMagicE2, src.Frame.SHA256
	vol, _, _ := recordStream(src)
	if src.Encoding == EncodingNormal3 {
		magic, hash = frameMagicNormal3, [32]byte(src.Normal.SHA256)
	}
	if string(rec[:8]) != magic {
		return fmt.Errorf("%w: embedded frame magic for encoding %d", ErrMagic, src.Encoding)
	}
	if sha256.Sum256(rec) != hash {
		return ErrRefMismatch
	}
	if !containsUUID(volumes, vol) {
		return fmt.Errorf("%w: embedded frame of volume %x outside the closure", ErrValue, vol)
	}
	return nil
}

// EncodeReplacement validates p for the minor and returns its payload.
func EncodeReplacement(p Replacement, minor uint16) ([]byte, error) {
	if err := p.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(p.Replacement)
	w.closureKey(p.Closure)
	w.blobs(p.Records)
	w.recordRefs(p.Source, minor)
	w.recordRefs(p.Dependencies, minor)
	w.namespaces(p.Namespaces)
	w.u8(p.DenyV1)
	return w.b, w.err
}

// DecodeReplacement decodes and validates exactly one Replacement payload.
func DecodeReplacement(payload []byte, minor uint16) (Replacement, error) {
	if err := checkMinor(minor); err != nil {
		return Replacement{}, err
	}
	r := &reader{b: payload}
	p := Replacement{Replacement: r.uuid(), Closure: r.closureKey()}
	p.Records = r.blobs(MaxArray, maxEmbeddedFrame)
	p.Source, p.Dependencies = r.recordRefs(minor), r.recordRefs(minor)
	p.Namespaces = r.namespaces()
	p.DenyV1 = r.u8()
	return finishDecode(r, p, Replacement.Validate, minor)
}

// EncodeReplacementObject returns the complete kind-18 object of the minor.
func EncodeReplacementObject(p Replacement, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindReplacement, p, minor, EncodeReplacement)
}

// DecodeReplacementObject decodes a complete kind-18 object of the minor.
func DecodeReplacementObject(b []byte, minor uint16) (Replacement, error) {
	return decodeTypedObject(b, KindReplacement, minor, DecodeReplacement)
}

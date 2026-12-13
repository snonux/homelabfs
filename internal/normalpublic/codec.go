package normalpublic

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Negotiate accepts the supported representations 1.0 and 1.1. A peer or
// ledger still uses exactly one of them; it enables no serving profile.
func Negotiate(major, minor uint16) error {
	if major != Major || minor != Minor && minor != MinorCross {
		return fmt.Errorf("unsupported public binding version %d.%d", major, minor)
	}
	return nil
}

// Encode returns owned canonical 1.0 public source bytes, distinct from normal3.
func Encode(f Frame) ([]byte, error) { return EncodeMinor(f, Minor) }

// EncodeMinor returns owned canonical public source bytes of exactly one minor.
func EncodeMinor(f Frame, minor uint16) ([]byte, error) {
	if err := Negotiate(Major, minor); err != nil {
		return nil, err
	}
	if err := validateFrame(f, minor); err != nil {
		return nil, err
	}
	return envelope("HFSPUB01", minor, wireFrame(f, minor))
}

// Decode is the 1.0 reader. It rejects other versions, unknown or duplicate
// fields and noncanonical bytes.
func Decode(data []byte) (Frame, error) { return DecodeMinor(data, Minor) }

// DecodeMinor reads frames of exactly one minor and rejects every other version.
func DecodeMinor(data []byte, minor uint16) (Frame, error) {
	if minor == MinorCross {
		var w frame11
		if err := decodeEnvelope(data, "HFSPUB01", minor, &w, func() any { return &w }); err != nil {
			return Frame{}, err
		}
		f := w.frame()
		return f, validateFrame(f, minor)
	}
	var f Frame
	if err := decodeEnvelope(data, "HFSPUB01", minor, &f, func() any { return f }); err != nil {
		return f, err
	}
	return f, validateFrame(f, minor)
}

// Reference derives a complete 1.0 source identity from validated actual bytes.
func Reference(data []byte) (Ref, error) { return ReferenceMinor(data, Minor) }

// ReferenceMinor derives a source identity from validated bytes of one minor.
func ReferenceMinor(data []byte, minor uint16) (Ref, error) {
	f, err := DecodeMinor(data, minor)
	if err != nil {
		return Ref{}, err
	}
	return Ref{f.Stream, f.Sequence, f.Creator, f.Kind, sha256.Sum256(data)}, nil
}

// bindingFields drops Binding's omitempty Cross in favour of binding11's
// always-present trailing field; JSON promotes its fields in declaration order.
type bindingFields Binding

type binding11 struct {
	bindingFields
	Cross *CrossVolume
}

// frame11 is Frame with the 1.1 binding representation. Keep fields in Frame order.
type frame11 struct {
	Stream    record.OriginStream
	Sequence  uint64
	Creator   record.Launch
	Operation record.UUID
	Kind      Kind
	Binding   *binding11
	Choice    *Choice
	Selection *Selection
	Result    *Result
}

func wireFrame(f Frame, minor uint16) any {
	if minor != MinorCross {
		return f
	}
	w := frame11{f.Stream, f.Sequence, f.Creator, f.Operation, f.Kind, nil, f.Choice, f.Selection, f.Result}
	if f.Binding != nil {
		w.Binding = &binding11{bindingFields(*f.Binding), f.Binding.Cross}
	}
	return w
}

func (w frame11) frame() Frame {
	f := Frame{w.Stream, w.Sequence, w.Creator, w.Operation, w.Kind, nil, w.Choice, w.Selection, w.Result}
	if w.Binding != nil {
		b := Binding(w.Binding.bindingFields)
		b.Cross = w.Binding.Cross
		f.Binding = &b
	}
	return f
}

func envelope(magic string, minor uint16, value any) ([]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxFrame-48 {
		return nil, fmt.Errorf("public frame exceeds bound")
	}
	data := make([]byte, 16, len(body)+48)
	copy(data, magic)
	binary.BigEndian.PutUint16(data[8:], Major)
	binary.BigEndian.PutUint16(data[10:], minor)
	binary.BigEndian.PutUint32(data[12:], uint32(len(body)))
	data = append(data, body...)
	hash := sha256.Sum256(data)
	return append(data, hash[:]...), nil
}

// decodeEnvelope requires exactly minor, decodes into value and compares the
// canonical re-encoding of canonical() byte for byte.
func decodeEnvelope(data []byte, magic string, minor uint16, value any, canonical func() any) error {
	if len(data) < 48 || len(data) > MaxFrame || string(data[:8]) != magic {
		return fmt.Errorf("invalid public envelope")
	}
	if err := Negotiate(binary.BigEndian.Uint16(data[8:]), binary.BigEndian.Uint16(data[10:])); err != nil {
		return err
	}
	if got := binary.BigEndian.Uint16(data[10:]); got != minor {
		return fmt.Errorf("public minor %d, want exactly %d", got, minor)
	}
	if uint64(binary.BigEndian.Uint32(data[12:]))+48 != uint64(len(data)) {
		return fmt.Errorf("public envelope length")
	}
	hash := sha256.Sum256(data[:len(data)-32])
	if !bytes.Equal(hash[:], data[len(data)-32:]) {
		return fmt.Errorf("public envelope digest")
	}
	d := json.NewDecoder(bytes.NewReader(data[16 : len(data)-32]))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return fmt.Errorf("public decode: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("public trailing value")
	}
	encoded, err := envelope(magic, minor, canonical())
	if err != nil {
		return err
	}
	if !bytes.Equal(encoded, data) {
		return fmt.Errorf("noncanonical public encoding")
	}
	return nil
}

func validateFrame(f Frame, minor uint16) error {
	if !validStream(f.Stream) || f.Sequence == 0 || !f.Operation.Valid() || !f.Creator.Incarnation.Valid() || f.Creator.Node != f.Stream.Origin {
		return fmt.Errorf("public source identity")
	}
	n := 0
	for _, present := range []bool{f.Binding != nil, f.Choice != nil, f.Selection != nil, f.Result != nil} {
		if present {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("public closed payload union")
	}
	switch f.Kind {
	case BindingKind:
		if f.Binding == nil {
			return fmt.Errorf("public binding payload")
		}
		if err := validateBinding(*f.Binding, minor); err != nil {
			return err
		}
		if f.Stream != f.Binding.Origin || f.Creator != f.Binding.OriginLaunch || f.Operation != f.Binding.Operation {
			return fmt.Errorf("public original creator mismatch")
		}
	case ChoiceKind:
		if f.Choice == nil || !validRef(f.Choice.Binding, BindingKind) || f.Choice.Outcome < 1 || f.Choice.Outcome > 2 {
			return fmt.Errorf("public choice union")
		}
	case SelectionKind:
		if f.Selection == nil || !validRef(f.Selection.Choice, ChoiceKind) || f.Selection.Slot.Serial == 0 || f.Creator != f.Selection.Slot.Sequencer {
			return fmt.Errorf("public selection issuer")
		}
		p := f.Selection
		if (p.Slot.Serial == 1) != (p.Predecessor == nil) || (p.Predecessor != nil && !validRef(*p.Predecessor, SelectionKind)) || p.Predecessor == nil && p.Baseline == (record.Hash{}) || p.Predecessor != nil && p.Baseline != (record.Hash{}) {
			return fmt.Errorf("public selection predecessor")
		}
	case ResultKind:
		if f.Result == nil || !validRef(f.Result.Selection, SelectionKind) || len(f.Result.Bytes) == 0 || len(f.Result.Bytes) > 1<<20 {
			return fmt.Errorf("public result payload")
		}
	default:
		return fmt.Errorf("unsupported public source kind")
	}
	return nil
}

func validateBinding(b Binding, minor uint16) error {
	if err := validateAnchor(b.Claim.Anchor); err != nil {
		return err
	}
	if b.Claim.Number == 0 || len(b.Intent) == 0 || len(b.Intent) > 1<<20 || sha256.Sum256(b.Intent) != b.Claim.Original || !b.Operation.Valid() {
		return fmt.Errorf("public original intent/operation")
	}
	if !validStream(b.Origin) || b.OriginLaunch.Node != b.Origin.Origin || !b.OriginLaunch.Incarnation.Valid() {
		return fmt.Errorf("public original origin")
	}
	for _, id := range []record.UUID{b.Scope.Export, b.Scope.ExporterIncarnation, b.Scope.FuseSession, b.Scope.GuestBoot, b.Scope.GuestMount, b.Scope.Session, b.Scope.VM, b.Credentials.Process, b.Credentials.UserNamespace} {
		if !id.Valid() {
			return fmt.Errorf("public incomplete scope/provenance identity")
		}
	}
	if b.Credentials.Revision == 0 || len(b.Credentials.Provenance) == 0 || len(b.Credentials.Provenance) > 65536 || len(b.Credentials.Groups) > 1024 {
		return fmt.Errorf("public credential/provenance bound")
	}
	for i := 1; i < len(b.Credentials.Groups); i++ {
		if b.Credentials.Groups[i-1] >= b.Credentials.Groups[i] {
			return fmt.Errorf("public groups must be sorted unique")
		}
	}
	if err := validateAuthority(b); err != nil {
		return err
	}
	if b.Cross != nil {
		if minor != MinorCross {
			return fmt.Errorf("public cross-volume binding requires 1.1")
		}
		if err := validateCross(b); err != nil {
			return err
		}
	}
	return validateBindingRefs(b)
}

func validateAuthority(b Binding) error {
	hash, err := record.NormalAuthorityHash(b.Authority)
	if err != nil {
		return fmt.Errorf("public authority: %w", err)
	}
	if hash != b.Scope.Authority || b.Origin.Cluster != b.Authority.Cluster {
		return fmt.Errorf("public authority scope")
	}
	admitted := false
	for _, node := range b.Authority.Admitted {
		admitted = admitted || node == b.Origin.Origin
	}
	member := false
	for _, volume := range b.Authority.Volumes {
		if volume.Volume == b.Origin.Volume {
			member = volume.Generation == b.Origin.Generation && volume.Configuration == b.Origin.Configuration && volume.Epoch == b.Origin.Epoch
		}
	}
	if !admitted || !member || len(b.Dependencies) > 4096 || len(b.Sources) > 4096 {
		return fmt.Errorf("public authority membership/dependency bound")
	}
	return nil
}

// validateBindingRefs keeps the 1.0 single-volume rule unless Cross widens
// public dependencies to its participants and admits its TxnClaim/TxnBind.
func validateBindingRefs(b Binding) error {
	for i, ref := range b.Dependencies {
		if !validRef(ref, ResultKind) || !dependencyVolume(b, ref.Stream.Volume) || i > 0 && bytes.Compare(b.Dependencies[i-1].Hash[:], ref.Hash[:]) >= 0 {
			return fmt.Errorf("public dependency identity/order")
		}
	}
	for i, ref := range b.Sources {
		kind := ref.Kind >= record.NormalOpen && ref.Kind <= record.NormalPromiseKind || b.Cross != nil && txnSourceKind(ref.Kind)
		if !validStream(ref.Stream) || ref.Stream.Volume != b.Origin.Volume || ref.Sequence == 0 || ref.Creator.Node != ref.Stream.Origin || !ref.Creator.Incarnation.Valid() || !kind || i > 0 && bytes.Compare(b.Sources[i-1].SHA256[:], ref.SHA256[:]) >= 0 {
			return fmt.Errorf("public normal source identity/order")
		}
	}
	return nil
}

func validateAnchor(a Anchor) error {
	if !a.Realm.Valid() || !a.Anchor.Valid() || !a.Nonce.Valid() || len(a.Subject) == 0 || len(a.Subject) > 1024 {
		return fmt.Errorf("public anchor identity")
	}
	return nil
}

func validStream(s record.OriginStream) bool {
	return s.Cluster.Valid() && s.Volume.Valid() && s.Generation.Valid() && s.Configuration.Valid() && s.Epoch > 0 && s.Origin.Valid() && s.Journal.Valid()
}

func validRef(r Ref, kind Kind) bool {
	return r.Kind == kind && validStream(r.Stream) && r.Sequence > 0 && r.Creator.Node == r.Stream.Origin && r.Creator.Incarnation.Valid()
}

func equal(a, b any) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && bytes.Equal(x, y)
}

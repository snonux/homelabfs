package emergency

import "fmt"

// FrontierDomain prefixes the RegistryFrontier signing input (l.669).
const FrontierDomain = "HFS-FRONTIER-2\x00"

const signatureLen = 64

// RegistryFrontier is object kind 21 (l.664-680): the independent external
// audit checkpoint of the singleton registry. The codec checks shape only;
// the signature, key, audit storage binding and continuity are verified by
// the registry, never by decoding.
type RegistryFrontier struct {
	Registry, Cluster, Run UUID
	Ordinal                uint64
	Previous               *ObjectRef // kind 21
	Control                ObjectRef  // kind 4
	Revision               uint64
	NamespaceSerial        uint64
	NamespaceBars          []Namespace
	DenyV1                 uint8
	GuardRevision          uint64
	GuardSHA256            [32]byte
	HostBoot, KeyID        UUID
	Signature              [signatureLen]byte
}

// Validate enforces the shape: ordinal 1 exactly when there is no previous
// frontier, a nonzero control revision and guard revision, and the complete
// namespace bars of the control state it publishes.
func (f RegistryFrontier) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"registry", f.Registry}, namedUUID{"cluster", f.Cluster},
		namedUUID{"run", f.Run}, namedUUID{"host_boot", f.HostBoot}, namedUUID{"key_id", f.KeyID}); err != nil {
		return err
	}
	if f.Ordinal == 0 || (f.Ordinal == 1) != (f.Previous == nil) {
		return fmt.Errorf("%w: frontier ordinal %d with previous %v", ErrValue, f.Ordinal, f.Previous != nil)
	}
	if err := expectOptional(f.Previous, KindRegistryFrontier); err != nil {
		return err
	}
	if err := f.Control.Expect(KindControl); err != nil {
		return err
	}
	if f.Revision == 0 || f.GuardRevision == 0 {
		return fmt.Errorf("%w: frontier revision %d guard revision %d", ErrValue, f.Revision, f.GuardRevision)
	}
	return checkBars(f.Registry, f.NamespaceSerial, f.NamespaceBars, f.DenyV1)
}

// CheckFrontierControl requires that f publishes exactly the control state
// c whose complete object has ref: same registry, cluster and run, control
// ref, revision, namespace frontier, bars and deny_v1 (l.666-669).
func CheckFrontierControl(f RegistryFrontier, c Control, ref ObjectRef, minor uint16) error {
	if err := f.Validate(minor); err != nil {
		return err
	}
	if err := c.Validate(minor); err != nil {
		return err
	}
	if f.Registry != c.Registry || f.Cluster != c.Cluster || f.Run != c.Run || f.Control != ref {
		return fmt.Errorf("%w: frontier names another control", ErrRefMismatch)
	}
	if f.Revision != c.Revision || f.NamespaceSerial != c.NamespaceSerial || f.DenyV1 != c.DenyV1 ||
		len(f.NamespaceBars) != len(c.NamespaceBars) {
		return fmt.Errorf("%w: frontier state differs from control", ErrValue)
	}
	return nil
}

// EncodeRegistryFrontier validates f for the minor and returns its payload.
func EncodeRegistryFrontier(f RegistryFrontier, minor uint16) ([]byte, error) {
	if err := f.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(f.Registry)
	w.uuid(f.Cluster)
	w.uuid(f.Run)
	w.u64(f.Ordinal)
	w.optionalObjectRef(f.Previous)
	w.objectRef(f.Control)
	w.u64(f.Revision)
	w.u64(f.NamespaceSerial)
	w.namespaces(f.NamespaceBars)
	w.u8(f.DenyV1)
	w.u64(f.GuardRevision)
	w.raw(f.GuardSHA256[:])
	w.uuid(f.HostBoot)
	w.uuid(f.KeyID)
	w.raw(f.Signature[:])
	return w.b, w.err
}

// DecodeRegistryFrontier decodes and validates exactly one payload.
func DecodeRegistryFrontier(payload []byte, minor uint16) (RegistryFrontier, error) {
	if err := checkMinor(minor); err != nil {
		return RegistryFrontier{}, err
	}
	r := &reader{b: payload}
	f := RegistryFrontier{Registry: r.uuid(), Cluster: r.uuid(), Run: r.uuid(), Ordinal: r.u64()}
	f.Previous = r.optionalObjectRef()
	f.Control = r.objectRef()
	f.Revision, f.NamespaceSerial = r.u64(), r.u64()
	f.NamespaceBars = r.namespaces()
	f.DenyV1 = r.u8()
	f.GuardRevision, f.GuardSHA256 = r.u64(), r.hash()
	f.HostBoot, f.KeyID = r.uuid(), r.uuid()
	copy(f.Signature[:], r.take(signatureLen))
	return finishDecode(r, f, RegistryFrontier.Validate, minor)
}

// FrontierSigningInput returns ASCII HFS-FRONTIER-2, NUL, the object's
// 20-byte prefix and the payload through key_id (signature excluded).
func FrontierSigningInput(f RegistryFrontier, minor uint16) ([]byte, error) {
	payload, err := EncodeRegistryFrontier(f, minor)
	if err != nil {
		return nil, err
	}
	out := append([]byte(FrontierDomain), objectPrefix(KindRegistryFrontier, minor, len(payload))...)
	return append(out, payload[:len(payload)-signatureLen]...), nil
}

// EncodeRegistryFrontierObject returns the complete kind-21 object.
func EncodeRegistryFrontierObject(f RegistryFrontier, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindRegistryFrontier, f, minor, EncodeRegistryFrontier)
}

// DecodeRegistryFrontierObject decodes a complete kind-21 object.
func DecodeRegistryFrontierObject(b []byte, minor uint16) (RegistryFrontier, error) {
	return decodeTypedObject(b, KindRegistryFrontier, minor, DecodeRegistryFrontier)
}

package emergency

import (
	"bytes"
	"fmt"
)

// Reader components (l.688-691).
const (
	ReaderDaemon       uint8 = 1  // daemon/segment reader
	ReaderTransport    uint8 = 2  // receiver/transport
	ReaderStore        uint8 = 3  // store/catalog/manifest
	ReaderArchive      uint8 = 4  // archive/retrieval
	ReaderSnapshot     uint8 = 5  // snapshot/restore
	ReaderControl      uint8 = 6  // control/broker/launcher
	ReaderAdmin        uint8 = 7  // admin/recovery tool
	ReaderPublication  uint8 = 8  // FUSE/publication adapter
	ReaderCoordination uint8 = 9  // dedicated coordination bootstrap
	ReaderClientBridge uint8 = 10 // fsapi client bridge
)

// Features fixes `emergency-2` (bit 0) in 2.0 and adds
// `normal3-composition` (bit 1) in 2.1 (D1): the value of every fixed
// features field of the minor.
func Features(minor uint16) uint64 {
	if minor == Minor21 {
		return 3
	}
	return 1
}

// Reader = component:u8 || identity:uuid || incarnation:uuid || major:u16
// || minor:u16 || features:u64 || implementation_sha256:bytes[32]. A
// capability claim is validated against the installed enrolled binary; a
// self-reported version does not upgrade a reader.
type Reader struct {
	Component            uint8
	Identity             UUID
	Incarnation          UUID
	Major, Minor         uint16
	Features             uint64
	ImplementationSHA256 [32]byte
}

const readerLen = 1 + 2*uuidLen + 2 + 2 + 8 + 32

func (d Reader) validate(minor uint16) error {
	if d.Component < ReaderDaemon || d.Component > ReaderClientBridge {
		return fmt.Errorf("%w: reader component %d", ErrValue, d.Component)
	}
	if err := requireUUIDs(namedUUID{"reader identity", d.Identity}, namedUUID{"reader incarnation", d.Incarnation}); err != nil {
		return err
	}
	if d.Major != ObjectMajor || d.Minor != minor || d.Features != Features(minor) {
		return fmt.Errorf("%w: reader %d.%d features %d in 2.%d", ErrVersion, d.Major, d.Minor, d.Features, minor)
	}
	return nil
}

func (w *writer) reader(d Reader) {
	w.u8(d.Component)
	w.uuid(d.Identity)
	w.uuid(d.Incarnation)
	w.u16(d.Major)
	w.u16(d.Minor)
	w.u64(d.Features)
	w.raw(d.ImplementationSHA256[:])
}

// Migration is object kind 20 (l.663; minor 1 and features 3 in 2.1). It is
// an explicit whole-recovery-unit operation behind closed gates; the object
// opens no gate by itself.
type Migration struct {
	Migration, Cluster, Run UUID
	Predecessor             []File
	Scope                   Scope
	TargetMajor             uint16
	TargetMinor             uint16
	RequiredFeatures        uint64
	Readers                 []Reader
	Control                 ObjectRef // kind 4
	Checkpoint              ObjectRef // kind 10
	OldPins                 []RecordRef
	Complete                uint8
}

// Validate enforces the Migration rules that need no other object: the
// target is this minor (2.0 or 2.1) with its fixed features, complete is 1,
// at least one preserved predecessor file, a nonempty scope, and readers
// sorted uniquely by (component, identity), each of this minor.
func (m Migration) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"migration", m.Migration}, namedUUID{"cluster", m.Cluster}, namedUUID{"run", m.Run}); err != nil {
		return err
	}
	if m.TargetMajor != ObjectMajor || m.TargetMinor != minor || m.RequiredFeatures != Features(minor) {
		return fmt.Errorf("%w: migration target %d.%d features %d in 2.%d", ErrVersion, m.TargetMajor, m.TargetMinor, m.RequiredFeatures, minor)
	}
	if m.Complete != 1 {
		return fmt.Errorf("%w: migration complete %d", ErrValue, m.Complete)
	}
	if len(m.Predecessor) == 0 {
		return fmt.Errorf("%w: migration preserves no predecessor file", ErrValue)
	}
	if err := CheckFileSet(m.Predecessor); err != nil {
		return err
	}
	if err := m.Scope.Validate(); err != nil {
		return err
	}
	if len(m.Scope.Closures) == 0 {
		return fmt.Errorf("%w: migration of an empty scope", ErrValue)
	}
	if err := checkReaders(m.Readers, minor); err != nil {
		return err
	}
	if err := expectRefs(typedRef{m.Control, KindControl}, typedRef{m.Checkpoint, KindCheckpoint}); err != nil {
		return err
	}
	return CheckRecordRefSet(m.OldPins, minor)
}

func checkReaders(set []Reader, minor uint16) error {
	if len(set) == 0 || len(set) > MaxArray {
		return fmt.Errorf("%w: %d readers", ErrBound, len(set))
	}
	keys, full := make([][]byte, len(set)), make([][]byte, len(set))
	for i, d := range set {
		if err := d.validate(minor); err != nil {
			return err
		}
		w := &writer{}
		w.reader(d)
		full[i], keys[i] = w.b, w.b[:1+uuidLen]
	}
	return checkSet(keys, full)
}

// EncodeMigration validates m for the minor and returns its payload.
func EncodeMigration(m Migration, minor uint16) ([]byte, error) {
	if err := m.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(m.Migration)
	w.uuid(m.Cluster)
	w.uuid(m.Run)
	w.files(m.Predecessor)
	w.scope(m.Scope)
	w.u16(m.TargetMajor)
	w.u16(m.TargetMinor)
	w.u64(m.RequiredFeatures)
	w.u32(uint32(len(m.Readers)))
	for _, d := range m.Readers {
		w.reader(d)
	}
	w.objectRef(m.Control)
	w.objectRef(m.Checkpoint)
	w.recordRefs(m.OldPins, minor)
	w.u8(m.Complete)
	return w.b, w.err
}

// DecodeMigration decodes and validates exactly one Migration payload.
func DecodeMigration(payload []byte, minor uint16) (Migration, error) {
	if err := checkMinor(minor); err != nil {
		return Migration{}, err
	}
	r := &reader{b: payload}
	m := Migration{Migration: r.uuid(), Cluster: r.uuid(), Run: r.uuid()}
	m.Predecessor = r.files()
	m.Scope = r.scope()
	m.TargetMajor, m.TargetMinor, m.RequiredFeatures = r.u16(), r.u16(), r.u64()
	if n := r.count(MaxArray, readerLen); n > 0 {
		m.Readers = make([]Reader, n)
		for i := range m.Readers {
			d := Reader{Component: r.u8(), Identity: r.uuid(), Incarnation: r.uuid()}
			d.Major, d.Minor, d.Features = r.u16(), r.u16(), r.u64()
			d.ImplementationSHA256 = r.hash()
			m.Readers[i] = d
		}
	}
	m.Control, m.Checkpoint = r.objectRef(), r.objectRef()
	m.OldPins = r.recordRefs(minor)
	m.Complete = r.u8()
	return finishDecode(r, m, Migration.Validate, minor)
}

// EncodeMigrationObject returns the complete kind-20 object of the minor.
func EncodeMigrationObject(m Migration, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindMigration, m, minor, EncodeMigration)
}

// DecodeMigrationObject decodes a complete kind-20 object of the minor.
func DecodeMigrationObject(b []byte, minor uint16) (Migration, error) {
	return decodeTypedObject(b, KindMigration, minor, DecodeMigration)
}

// CheckMigrationReaders requires that every actor named in required (a
// discovered inventory of (component, identity) pairs) appears among the
// migration's attested readers. An actor not attested stays barred.
func CheckMigrationReaders(m Migration, required []Reader) error {
	for _, want := range required {
		found := false
		for _, d := range m.Readers {
			if d.Component == want.Component && bytes.Equal(d.Identity[:], want.Identity[:]) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: reader component %d identity %x not attested", ErrValue, want.Component, want.Identity)
		}
	}
	return nil
}

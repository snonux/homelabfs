package emergency

import (
	"crypto/sha256"
	"fmt"
)

// Archive is object kind 11 (l.654). Source histories are History in 2.0
// and History3 in 2.1 (D4). A same-disk archive adds no disk-loss
// redundancy; unknown codec, missing key, hold, coverage or retrieval
// keeps local data and stops writes.
type Archive struct {
	Archive            UUID
	Plan               ObjectRef  // kind 2
	Checkpoint         *ObjectRef // kind 10
	ExactFrames        []File
	Payloads           []File
	Dependencies       []RecordRef
	Replacements       []ObjectRef // kind 18
	SourceHistories    []History   // 2.0
	SourceHistories3   []History3  // 2.1
	Destination        UUID
	DestinationBinding [32]byte
	Holds, KeyIDs      []UUID
	Verified           ObjectRef // kind 13
	Obligations        []UUID
	RetainedBytes      uint64
}

// Validate enforces the Archive rules that need no other object. Without a
// checkpoint the archive must hold exact complete history (l.768-769): at
// least one exact frame segment and no semantic replacement (EM06 decision
// 7). Holds are nonempty: an archive without a hold cannot back retention.
func (a Archive) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"archive", a.Archive}, namedUUID{"destination", a.Destination}); err != nil {
		return err
	}
	if err := expectRefs(typedRef{a.Plan, KindPlan}, typedRef{a.Verified, KindRetrieval}); err != nil {
		return err
	}
	if err := expectOptional(a.Checkpoint, KindCheckpoint); err != nil {
		return err
	}
	if err := checkFileRole("exact frame", a.ExactFrames, FileSegment); err != nil {
		return err
	}
	if err := checkFileRole("archive payload", a.Payloads, FilePayloadBase); err != nil {
		return err
	}
	if a.Checkpoint == nil && (len(a.ExactFrames) == 0 || len(a.Replacements) != 0) {
		return fmt.Errorf("%w: archive without a checkpoint must hold exact frames only", ErrValue)
	}
	if err := CheckRecordRefSet(a.Dependencies, minor); err != nil {
		return err
	}
	if err := checkTypedRefSet(a.Replacements, KindReplacement); err != nil {
		return err
	}
	if _, err := checkHistoryVolumes(a.SourceHistories, a.SourceHistories3, minor); err != nil {
		return err
	}
	return checkHoldsKeys(a.Holds, a.KeyIDs, a.Obligations)
}

func checkHoldsKeys(holds, keys, obligations []UUID) error {
	if len(holds) == 0 {
		return fmt.Errorf("%w: no external hold", ErrValue)
	}
	if err := checkUUIDSet("hold", holds, MaxArray); err != nil {
		return err
	}
	if err := checkUUIDSet("key id", keys, MaxArray); err != nil {
		return err
	}
	return checkUUIDSet("obligation", obligations, MaxArray)
}

// EncodeArchive validates a for the minor and returns its payload.
func EncodeArchive(a Archive, minor uint16) ([]byte, error) {
	if err := a.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(a.Archive)
	w.objectRef(a.Plan)
	w.optionalObjectRef(a.Checkpoint)
	w.files(a.ExactFrames)
	w.files(a.Payloads)
	w.recordRefs(a.Dependencies, minor)
	w.objectRefs(a.Replacements)
	w.historiesOf(a.SourceHistories, a.SourceHistories3, minor)
	w.uuid(a.Destination)
	w.raw(a.DestinationBinding[:])
	w.uuids(a.Holds)
	w.uuids(a.KeyIDs)
	w.objectRef(a.Verified)
	w.uuids(a.Obligations)
	w.u64(a.RetainedBytes)
	return w.b, w.err
}

// DecodeArchive decodes and validates exactly one Archive payload.
func DecodeArchive(payload []byte, minor uint16) (Archive, error) {
	if err := checkMinor(minor); err != nil {
		return Archive{}, err
	}
	r := &reader{b: payload}
	a := Archive{Archive: r.uuid(), Plan: r.objectRef(), Checkpoint: r.optionalObjectRef()}
	a.ExactFrames, a.Payloads = r.files(), r.files()
	a.Dependencies = r.recordRefs(minor)
	a.Replacements = r.objectRefs()
	a.SourceHistories, a.SourceHistories3 = r.historiesOf(minor)
	a.Destination, a.DestinationBinding = r.uuid(), r.hash()
	a.Holds, a.KeyIDs = r.uuids(MaxArray), r.uuids(MaxArray)
	a.Verified = r.objectRef()
	a.Obligations = r.uuids(MaxArray)
	a.RetainedBytes = r.u64()
	return finishDecode(r, a, Archive.Validate, minor)
}

// EncodeArchiveObject returns the complete kind-11 object of the minor.
func EncodeArchiveObject(a Archive, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindArchive, a, minor, EncodeArchive)
}

// DecodeArchiveObject decodes a complete kind-11 object of the minor.
func DecodeArchiveObject(b []byte, minor uint16) (Archive, error) {
	return decodeTypedObject(b, KindArchive, minor, DecodeArchive)
}

// SnapshotDataset roles (l.682-683).
const (
	DatasetData         uint8 = 1
	DatasetJournal      uint8 = 2
	DatasetControl      uint8 = 3
	DatasetCoordination uint8 = 4
)

// SnapshotDataset = volume:uuid || role:u8 || dataset_guid:u64 ||
// snapshot_guid:u64 || hold:uuid; sorted by (volume, role, dataset_guid).
type SnapshotDataset struct {
	Volume       UUID
	Role         uint8
	DatasetGUID  uint64
	SnapshotGUID uint64
	Hold         UUID
}

const snapshotDatasetLen = uuidLen + 1 + 8 + 8 + uuidLen

// Snapshot is object kind 12 (l.655). Actual run-owned datasets must match
// the admitted mapping; timestamps or common snapshot names are not
// evidence.
type Snapshot struct {
	Snapshot     UUID
	Plan         ObjectRef // kind 2
	Checkpoint   ObjectRef // kind 10
	Datasets     []SnapshotDataset
	Control      ObjectRef // kind 4
	Coordination Coordination
	Dependencies []RecordRef
	Holds        []UUID
}

// Validate enforces the Snapshot rules that need no other object: datasets
// sorted uniquely with known roles and nonzero GUIDs and holds, and every
// dataset hold listed in holds (EM06 decision 8).
func (s Snapshot) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUID("snapshot", s.Snapshot); err != nil {
		return err
	}
	if err := expectRefs(typedRef{s.Plan, KindPlan}, typedRef{s.Checkpoint, KindCheckpoint},
		typedRef{s.Control, KindControl}); err != nil {
		return err
	}
	if err := s.Coordination.validate(minor); err != nil {
		return err
	}
	if err := CheckRecordRefSet(s.Dependencies, minor); err != nil {
		return err
	}
	if len(s.Holds) == 0 {
		return fmt.Errorf("%w: snapshot without a hold", ErrValue)
	}
	if err := checkUUIDSet("hold", s.Holds, MaxArray); err != nil {
		return err
	}
	return checkDatasets(s.Datasets, s.Holds)
}

func checkDatasets(set []SnapshotDataset, holds []UUID) error {
	if len(set) == 0 || len(set) > MaxArray {
		return fmt.Errorf("%w: %d snapshot datasets", ErrBound, len(set))
	}
	keys, full := make([][]byte, len(set)), make([][]byte, len(set))
	for i, d := range set {
		if err := requireUUIDs(namedUUID{"dataset volume", d.Volume}, namedUUID{"dataset hold", d.Hold}); err != nil {
			return err
		}
		if d.Role < DatasetData || d.Role > DatasetCoordination || d.DatasetGUID == 0 || d.SnapshotGUID == 0 {
			return fmt.Errorf("%w: dataset role %d or zero GUID", ErrValue, d.Role)
		}
		if !containsUUID(holds, d.Hold) {
			return fmt.Errorf("%w: dataset hold %x not in holds", ErrValue, d.Hold)
		}
		w := &writer{}
		w.dataset(d)
		full[i], keys[i] = w.b, w.b[:uuidLen+1+8]
	}
	return checkSet(keys, full)
}

func (w *writer) dataset(d SnapshotDataset) {
	w.uuid(d.Volume)
	w.u8(d.Role)
	w.u64(d.DatasetGUID)
	w.u64(d.SnapshotGUID)
	w.uuid(d.Hold)
}

// EncodeSnapshot validates s for the minor and returns its payload.
func EncodeSnapshot(s Snapshot, minor uint16) ([]byte, error) {
	if err := s.Validate(minor); err != nil {
		return nil, err
	}
	w := &cwriter{}
	w.uuid(s.Snapshot)
	w.objectRef(s.Plan)
	w.objectRef(s.Checkpoint)
	w.u32(uint32(len(s.Datasets)))
	for _, d := range s.Datasets {
		w.dataset(d)
	}
	w.objectRef(s.Control)
	w.coordination(s.Coordination, minor)
	w.recordRefs(s.Dependencies, minor)
	w.uuids(s.Holds)
	return w.b, w.err
}

// DecodeSnapshot decodes and validates exactly one Snapshot payload.
func DecodeSnapshot(payload []byte, minor uint16) (Snapshot, error) {
	if err := checkMinor(minor); err != nil {
		return Snapshot{}, err
	}
	r := &reader{b: payload}
	s := Snapshot{Snapshot: r.uuid(), Plan: r.objectRef(), Checkpoint: r.objectRef()}
	if n := r.count(MaxArray, snapshotDatasetLen); n > 0 {
		s.Datasets = make([]SnapshotDataset, n)
		for i := range s.Datasets {
			s.Datasets[i] = SnapshotDataset{Volume: r.uuid(), Role: r.u8(), DatasetGUID: r.u64(),
				SnapshotGUID: r.u64(), Hold: r.uuid()}
		}
	}
	s.Control = r.objectRef()
	s.Coordination = r.coordination(minor)
	s.Dependencies = r.recordRefs(minor)
	s.Holds = r.uuids(MaxArray)
	return finishDecode(r, s, Snapshot.Validate, minor)
}

// EncodeSnapshotObject returns the complete kind-12 object of the minor.
func EncodeSnapshotObject(s Snapshot, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindSnapshot, s, minor, EncodeSnapshot)
}

// DecodeSnapshotObject decodes a complete kind-12 object of the minor.
func DecodeSnapshotObject(b []byte, minor uint16) (Snapshot, error) {
	return decodeTypedObject(b, KindSnapshot, minor, DecodeSnapshot)
}

// Retrieval is object kind 13 (l.656). It references the files and
// destination, not Archive's hash, so it can precede Archive without a
// cycle (l.770-771).
type Retrieval struct {
	Verification       UUID
	Plan               ObjectRef // kind 2
	Destination        UUID
	DestinationBinding [32]byte
	Files              []File
	Holds, KeyIDs      []UUID
	RetrievedBytes     uint64
	Verifier           NodeLaunch
	Completed          Time
}

// Validate enforces the Retrieval rules that need no other object: at
// least one file, a hold, and retrieved_bytes equal to the checked sum of
// the file lengths (EM06 decision 9).
func (v Retrieval) Validate(minor uint16) error {
	if err := checkMinor(minor); err != nil {
		return err
	}
	if err := requireUUIDs(namedUUID{"verification", v.Verification}, namedUUID{"destination", v.Destination}); err != nil {
		return err
	}
	if err := v.Plan.Expect(KindPlan); err != nil {
		return err
	}
	if len(v.Files) == 0 {
		return fmt.Errorf("%w: retrieval of no files", ErrValue)
	}
	if err := CheckFileSet(v.Files); err != nil {
		return err
	}
	var sum uint64
	for _, f := range v.Files {
		var err error
		if sum, err = checkedAdd(sum, f.Length); err != nil {
			return err
		}
	}
	if sum != v.RetrievedBytes {
		return fmt.Errorf("%w: retrieved_bytes %d, files hold %d", ErrValue, v.RetrievedBytes, sum)
	}
	if err := checkHoldsKeys(v.Holds, v.KeyIDs, nil); err != nil {
		return err
	}
	if err := v.Verifier.Validate(); err != nil {
		return err
	}
	return v.Completed.Validate()
}

// EncodeRetrieval validates v for the minor and returns its payload.
func EncodeRetrieval(v Retrieval, minor uint16) ([]byte, error) {
	if err := v.Validate(minor); err != nil {
		return nil, err
	}
	w := &writer{}
	w.uuid(v.Verification)
	w.objectRef(v.Plan)
	w.uuid(v.Destination)
	w.raw(v.DestinationBinding[:])
	w.files(v.Files)
	w.uuids(v.Holds)
	w.uuids(v.KeyIDs)
	w.u64(v.RetrievedBytes)
	w.nodeLaunch(v.Verifier)
	w.time(v.Completed)
	return w.b, nil
}

// DecodeRetrieval decodes and validates exactly one Retrieval payload.
func DecodeRetrieval(payload []byte, minor uint16) (Retrieval, error) {
	if err := checkMinor(minor); err != nil {
		return Retrieval{}, err
	}
	r := &reader{b: payload}
	v := Retrieval{Verification: r.uuid(), Plan: r.objectRef(), Destination: r.uuid(), DestinationBinding: r.hash()}
	v.Files = r.files()
	v.Holds, v.KeyIDs = r.uuids(MaxArray), r.uuids(MaxArray)
	v.RetrievedBytes = r.u64()
	v.Verifier = r.nodeLaunch()
	v.Completed = r.time()
	return finishDecode(r, v, Retrieval.Validate, minor)
}

// EncodeRetrievalObject returns the complete kind-13 object of the minor.
func EncodeRetrievalObject(v Retrieval, minor uint16) ([]byte, error) {
	return encodeTypedObject(KindRetrieval, v, minor, EncodeRetrieval)
}

// DecodeRetrievalObject decodes a complete kind-13 object of the minor.
func DecodeRetrievalObject(b []byte, minor uint16) (Retrieval, error) {
	return decodeTypedObject(b, KindRetrieval, minor, DecodeRetrieval)
}

// CheckLiteralSource checks the resolved source of a literal=1 coverage
// entry (l.647-648): an archive (method 2) without a checkpoint or semantic
// replacement, whose exact frames are therefore the original frames.
func CheckLiteralSource(c Coverage2, archive []byte, minor uint16) error {
	if c.Method != CoverageArchive {
		return fmt.Errorf("%w: literal coverage by method %d", ErrValue, c.Method)
	}
	if err := c.Source.MatchesMinor(archive, minor); err != nil {
		return err
	}
	a, err := DecodeArchiveObject(archive, minor)
	if err != nil {
		return err
	}
	if a.Checkpoint != nil || len(a.Replacements) != 0 || len(a.ExactFrames) == 0 {
		return fmt.Errorf("%w: literal coverage by a semantic archive", ErrValue)
	}
	return nil
}

// MatchesMinor requires that r names exactly the complete object bytes of
// the minor: kind, length and SHA-256 of the whole envelope.
func (r ObjectRef) MatchesMinor(object []byte, minor uint16) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if _, err := decodeObjectMinor(object, r.Kind, minor); err != nil {
		return err
	}
	if uint64(r.Length) != uint64(len(object)) || r.SHA256 != sha256.Sum256(object) {
		return ErrRefMismatch
	}
	return nil
}

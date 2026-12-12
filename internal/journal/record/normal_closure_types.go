package record

// Closure checkpoint object (RC22; docs/spec/Checkpoints.md E6 and
// Normal-format.md "Closure checkpoint object"). Declaration order is byte
// order. The object is an HFSNOBJ 3.0 object of kind ClosureCheckpointObject;
// its digest D is SHA-256 of the exact payload, like the authority hash.
//
// Set rules that the generic walker cannot express for these new element
// types (sort keys, uniqueness) are checked by validateClosureCheckpoint on
// encode and decode, so shared sort-key code stays untouched.

// ClosureCheckpointObject is the HFSNOBJ object kind of a closure checkpoint
// (kind 1 is the installed NormalAuthority).
const ClosureCheckpointObject uint16 = 2

// ClosureChunkSize is the only admitted ArtifactRef chunk size (4 MiB).
const ClosureChunkSize uint32 = 4_194_304

// Retention pin categories (Checkpoints.md E4).
const (
	CategoryOrigin uint16 = iota + 1
	CategoryReplica
	CategoryCatchup
	CategoryHome
	CategoryTransaction
	CategoryResult
	CategorySnapshot
	CategoryBackup
	CategoryRecovery
	CategoryCheckpoint
	CategoryMembership
)

// VolumeCut is one member volume's exact selected cut at capture.
type VolumeCut struct {
	Volume, Generation UUID
	Cut                SelectedRef
}

// SourceCut is one original origin stream's contiguous archived source cut.
// It is not a selected cut: the stream may hold staged, unselected and
// structural frames up to Through. Anchor is the first sequence this
// checkpoint and its predecessor chain archive (1 from genesis). Last is
// absent iff Through is 0.
type SourceCut struct {
	Stream  OriginStream
	Anchor  uint64 `wire:"min=1"`
	Through uint64
	Last    *NormalRef
}

// SlotMapping maps one selected slot after the predecessor's K to its exact
// selection certificate, grant, origin fragment, origin choice and result.
type SlotMapping struct {
	Serial                             uint64 `wire:"min=1"`
	Selection, Grant, Fragment, Choice NormalRef
	Result                             *NormalRef
}

// ArtifactRef names one immutable baseline or archive artifact and the hash
// table of its ChunkSize chunks.
type ArtifactRef struct {
	Name      string `wire:"min=1,max=64"`
	Length    uint64
	SHA256    Hash
	ChunkSize uint32
	ChunkRoot Hash
}

// ArchiveRef is one (stream, contiguous instance range) the archive holds,
// with First..Last its frame sequences.
type ArchiveRef struct {
	Stream                OriginStream
	FirstIndex, LastIndex uint64
	First, Last           uint64 `wire:"min=1"`
	Artifact              ArtifactRef
}

// RetentionPin is one protected obligation kept outside the baseline.
type RetentionPin struct {
	Category  uint16 `wire:"enum=1:11"`
	Stream    OriginStream
	From      uint64 `wire:"min=1"`
	Holder    *Launch
	Reference Hash
}

// ClosureCheckpoint is the ordered all-origin closure checkpoint manifest.
// Encoding never proves the referenced bytes, durability, authority or
// coverage; the RC22 verifier (internal/checkpoint/closure) checks the
// cross-field rules against the installed authority.
type ClosureCheckpoint struct {
	Checkpoint                UUID
	Cluster, Closure          UUID
	Authority                 Hash
	Promise                   *NormalRef
	Predecessor               *Hash
	Cut                       SelectedRef
	Volumes                   []VolumeCut         `wire:"min=1,max=64"`
	Sources                   []SourceCut         `wire:"min=1,max=4096"`
	Slots                     []SlotMapping       `wire:"max=4096"`
	IssuedThrough             uint64              `wire:"min=1"`
	Unresolved                []NormalRef         `wire:"max=4096,sort"`
	Results                   []ResultObservation `wire:"max=4096,sort"`
	Graph                     []RecoveryNode      `wire:"max=4096,sort"`
	Decisions                 []NormalRef         `wire:"max=4096,sort"`
	Baseline                  ArtifactRef
	Catalog, Payload, Ledgers Hash
	Archive                   []ArchiveRef   `wire:"max=4096"`
	Pins                      []RetentionPin `wire:"max=4096"`
	Policies                  []NormalRef    `wire:"max=4096,sort"`
	Evidence                  []byte         `wire:"max=65536"`
}

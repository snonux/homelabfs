package record

// Staging control bodies (HFSNCTL kinds 32 and 33;
// docs/spec/Normal-format.md "Staging control bodies"). They travel on a bulk
// connection. A chunk is 4 MiB and does not fit a message of 1 MiB, so it travels
// in pieces, each a StageChunk. The receiver knows whole chunks only.

const (
	ControlStageRequestKind uint16 = 32
	ControlStageChunkKind   uint16 = 33
)

// StageRequest asks a holder of Checkpoint for Count consecutive 4 MiB chunks
// of one part, starting at Index. Artifact is empty for the manifest.
type StageRequest struct {
	Checkpoint Hash
	Part       uint8  `wire:"enum=1:3"`
	Artifact   string `wire:"max=64"`
	Index      uint64
	Count      uint32 `wire:"min=1,max=16"`
}

// StageChunk is one piece of chunk Index in an idempotent reply: Data is what the
// chunk has from Offset on. The pieces of a chunk follow each other without a
// gap, and so do the chunks. Length is the whole part's length. Unless Code is
// OK, one StageChunk without Data and Offset answers for the chunk.
type StageChunk struct {
	Checkpoint Hash
	Part       uint8  `wire:"enum=1:3"`
	Artifact   string `wire:"max=64"`
	Index      uint64
	Offset     uint32
	Length     uint64
	Code       uint16 `wire:"enum=0:2"`
	Data       []byte `wire:"max=4194304"`
}

func validStageRequest(v StageRequest) bool {
	if v.Part == 1 {
		return v.Artifact == ""
	}
	return v.Artifact != ""
}

func validStageChunk(v StageChunk) bool {
	if v.Part == 1 && v.Artifact != "" {
		return false
	}
	if v.Part != 1 && v.Artifact == "" {
		return false
	}
	if v.Code != 0 {
		return v.Offset == 0 && len(v.Data) == 0
	}
	if v.Offset != 0 && len(v.Data) == 0 {
		return false
	}
	return uint64(v.Offset)+uint64(len(v.Data)) <= uint64(ClosureChunkSize)
}

// StageControl reports whether payload is a staging control body.
func StageControl(payload any) bool {
	switch payload.(type) {
	case StageRequest, StageChunk:
		return true
	}
	return false
}

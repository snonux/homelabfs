package record

// Staging control bodies (HFSNCTL kinds 32 and 33;
// docs/spec/Normal-format.md "Staging control bodies"). They travel on a bulk
// connection: a chunk is 4 MiB and does not fit the 1 MiB control or live
// limit. The receiver keeps the same fields as Go values.

const (
	ControlStageRequestKind uint16 = 32
	ControlStageChunkKind   uint16 = 33
)

// StageRequest asks a holder of Checkpoint for Count consecutive 4 MiB pieces
// of one part, starting at Index. Artifact is empty for the manifest.
type StageRequest struct {
	Checkpoint Hash
	Part       uint8  `wire:"enum=1:3"`
	Artifact   string `wire:"max=64"`
	Index      uint64
	Count      uint32 `wire:"min=1,max=16"`
}

// StageChunk is one idempotent reply piece. Length is the whole part's length
// and Data is empty unless Code is OK.
type StageChunk struct {
	Checkpoint Hash
	Part       uint8  `wire:"enum=1:3"`
	Artifact   string `wire:"max=64"`
	Index      uint64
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
	return v.Code == 0 || len(v.Data) == 0
}

// StageControl reports whether payload is a staging control body.
func StageControl(payload any) bool {
	switch payload.(type) {
	case StageRequest, StageChunk:
		return true
	}
	return false
}

package receiver

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// ErrCheckpoint marks a top-level NormalFrontier that breaks the receiver
// checkpoint shape rules. It still counts for the owed-tail and budget rules
// but is never coverage evidence.
var ErrCheckpoint = errors.New("receiver: invalid checkpoint")

// ValidateCheckpoint checks the R12 shape of one top-level NormalFrontier
// frame in a receiver's own stream: the foreign stream belongs to the same
// volume history, Visible and Acceptances are empty, absent Selected implies
// absent Installed and Checkpoint, and Sources is empty for Durable=0 or else
// exactly one dependency-free SourceCoverage held by the frame's creator
// through Durable. The receiver adds the semantic checks that need state:
// authority membership, Last against the copy bytes, and per-launch monotony.
func ValidateCheckpoint(r record.NormalRecord) (record.NormalFrontier, error) {
	f, ok := r.Payload.(record.NormalFrontier)
	if !ok {
		return f, ErrCheckpoint
	}
	s := f.Stream
	sameVolume := s.Cluster == r.Stream.Cluster && s.Volume == r.Stream.Volume && s.Generation == r.Stream.Generation && s.Configuration == r.Stream.Configuration && s.Epoch == r.Stream.Epoch
	valid := sameVolume && s.Origin != r.Creator.Node && f.Received >= f.Durable && f.Visible == nil && len(f.Acceptances) == 0
	valid = valid && (f.Selected != nil || (f.Installed == nil && f.Checkpoint == nil))
	if f.Durable == 0 {
		valid = valid && len(f.Sources) == 0
	} else {
		valid = valid && len(f.Sources) == 1
		if valid {
			c := f.Sources[0]
			valid = c.Stream == s && c.Holder == r.Creator && c.Through == f.Durable && c.Last.Stream == s && c.Last.Sequence == f.Durable && len(c.Dependencies) == 0
		}
	}
	if !valid {
		return f, ErrCheckpoint
	}
	return f, nil
}

// normalizeCuts applies the R12 rule for cuts in different histories:
// Selected wins, and Installed and Checkpoint are written absent until they
// reach Selected's authority and sequencer.
func normalizeCuts(selected, installed, checkpoint *record.SelectedRef) (*record.SelectedRef, *record.SelectedRef, *record.SelectedRef) {
	if selected == nil || !cutBefore(installed, selected) {
		installed = nil
	}
	if installed == nil || !cutBefore(checkpoint, installed) {
		checkpoint = nil
	}
	return selected, installed, checkpoint
}

// cutBefore mirrors the codec's ordering rule for two present cuts.
func cutBefore(left, right *record.SelectedRef) bool {
	if left == nil || right == nil {
		return false
	}
	return left.Slot.Authority == right.Slot.Authority && left.Slot.Sequencer == right.Slot.Sequencer && left.Slot.Serial <= right.Slot.Serial && (left.Slot.Serial != right.Slot.Serial || *left == *right)
}

// checkpointBudget returns the per-instance checkpoint ceiling: one eighth of
// the own stream's instance limit, rounded down, at least one frame (and one
// byte).
func checkpointBudget(l segment.OriginLimits) (int, int64) {
	segments, bytes := l.Instance.Segments, l.Instance.Bytes
	if segments == 0 {
		segments = 4096
	}
	if bytes == 0 {
		bytes = 64 << 20
	}
	return max(1, segments/8), max(1, bytes/8)
}

// operationID derives a stable, nonzero operation identity for a frame the
// receiver writes at (stream, sequence) of its own stream.
func operationID(s record.OriginStream, sequence uint64) record.UUID {
	h := sha256.New()
	h.Write([]byte("HFSRCVCK"))
	for _, u := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration, s.Origin, s.Journal} {
		h.Write(u[:])
	}
	h.Write(binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, s.Epoch), sequence))
	var id record.UUID
	copy(id[:], h.Sum(nil))
	return id
}

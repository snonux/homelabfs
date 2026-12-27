package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Reconstruct independent journal inputs before reading the lineages. This does
// not change a witness, stand for a missing disk or permit a trimmed end.
// The existing checkpoint proof still checks the full list of artifacts,
// ledger, source cuts, mappings and results against the replayed history.
func (in RecoverInput) replayArchive() ([]Journal, error) {
	if in.Checkpoint == nil || in.Archives == nil || len(in.ArchiveThrough) == 0 || len(in.ArchiveThrough) > 32 {
		return nil, fmt.Errorf("%w: archive replay needs 1 to 32 prefixes and a mixed checkpoint", ErrContradiction)
	}
	targets := make(map[record.UUID]record.OriginStream)
	remaining := uint64(4096)
	for stream, through := range in.ArchiveThrough {
		if _, duplicate := targets[stream.Origin]; duplicate || through == 0 || through > remaining {
			return nil, fmt.Errorf("%w: duplicate origin or invalid total archive replay length", ErrContradiction)
		}
		remaining -= through
		targets[stream.Origin] = stream
	}
	out := slices.Clone(in.Journals)
	room := 64 << 20
	seen := make(map[record.UUID]bool)
	for i, j := range out {
		stream, requested := targets[j.Node]
		if !requested {
			continue
		}
		if seen[j.Node] {
			return nil, fmt.Errorf("%w: duplicate origin journal during archive replay", ErrContradiction)
		}
		seen[j.Node] = true
		through := in.ArchiveThrough[stream]
		end, err := in.replayEnd(stream, through)
		if err != nil {
			return nil, err
		}
		prefix, err := in.replayPrefix(end, through, &room)
		if err != nil {
			return nil, err
		}
		out[i].Frames, err = joinArchive(end, prefix, j.Frames)
		if err != nil {
			return nil, err
		}
	}
	if len(seen) != len(targets) {
		return nil, fmt.Errorf("%w: archive replay without the origin journal", ErrContradiction)
	}
	return out, nil
}

// Require the original sealed own-disk inventory, independent of both
// byte sources. Only one stream per origin may be reconstructed. Neither a copy
// nor a later authority can supply a missing or ambiguous end.
func (in RecoverInput) replayEnd(stream record.OriginStream, through uint64) (selection.End, error) {
	var end selection.End
	seen := false
	for _, w := range in.Witnesses {
		if w.Authority != in.Checkpoint.Manifest.Authority || w.Disk.Node != stream.Origin {
			continue
		}
		if seen || w.Disk.Unread != "" || w.Disk.Mark != "" {
			return end, fmt.Errorf("%w: ambiguous or incomplete archive witness", ErrContradiction)
		}
		seen = true
		for _, e := range w.Disk.Ends {
			if e.Stream != stream {
				continue
			}
			if end.First != 0 || e.First != 1 || uint64(len(e.Frames)) != e.Through || through == 0 || through >= e.Through || through > 4096 {
				return end, fmt.Errorf("%w: archive replay needs a complete end and retained suffix", ErrContradiction)
			}
			end = e
		}
	}
	if end.First == 0 {
		return end, fmt.Errorf("%w: missing archive replay witness", ErrContradiction)
	}
	return end, nil
}

func (in RecoverInput) replayPrefix(end selection.End, through uint64, room *int) ([][]byte, error) {
	list := in.Checkpoint.Manifest.Archive
	if err := (sealedEnds{end.Stream: end}).checkArchiveThrough(list, map[record.OriginStream]uint64{end.Stream: through}); err != nil {
		return nil, err
	}
	var prefix [][]byte
	for _, a := range list {
		if a.Stream != end.Stream || a.First > through {
			continue
		}
		raw, ok := in.Archives[a.Artifact]
		if !ok || len(raw) > *room || closurestore.Reference(raw) != a.Artifact {
			return nil, fmt.Errorf("%w: missing, changed or oversized archive prefix", ErrContradiction)
		}
		*room -= len(raw)
		stream, part, err := closurestore.ArchiveFrames(raw, func(ref record.NormalRef, frame []byte) error {
			if ref.Sequence != uint64(len(prefix))+1 || ref.Sequence > through || ref != end.Frames[ref.Sequence] {
				return fmt.Errorf("%w: archive prefix differs from sealed journal", ErrContradiction)
			}
			prefix = append(prefix, slices.Clone(frame))
			return nil
		})
		if err != nil || stream != a.Stream || uint64(part.Index) != a.FirstIndex || a.FirstIndex != a.LastIndex || part.First != a.First || part.Last != a.Last {
			return nil, fmt.Errorf("%w: archive replay instance %q differs", ErrContradiction, a.Artifact.Name)
		}
	}
	if uint64(len(prefix)) != through {
		return nil, fmt.Errorf("%w: incomplete archive replay prefix", ErrContradiction)
	}
	return prefix, nil
}

// Insert before the first surviving frame of this stream. Every frame of
// the suffix must be present in sequence, even if a copy also supplies it.
func joinArchive(end selection.End, prefix, frames [][]byte) ([][]byte, error) {
	at, through := -1, uint64(len(prefix))
	for i, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: unreadable journal frame during archive replay", ErrContradiction)
		}
		if ref.Stream != end.Stream {
			continue
		}
		if at == -1 {
			at = i
		}
		through++
		if ref.Sequence != through || ref != end.Frames[through] {
			return nil, fmt.Errorf("%w: suffix disagrees with archive replay witness at %d", ErrContradiction, through)
		}
	}
	if at < 0 || through != end.Through {
		return nil, fmt.Errorf("%w: incomplete archive replay suffix", ErrContradiction)
	}
	return slices.Concat(frames[:at], prefix, frames[at:]), nil
}
